package runner

import (
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// publishedGitHubPullRequestScopes uses the authored source of the live canvas.
// A source that no longer matches the published revision cannot grant access.
func publishedGitHubPullRequestScopes(db *gorm.DB, scope *RunnerScope) []RunnerToolScope {
	if scope.Flow != RunnerFlowTask {
		return nil
	}
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(db, scope.CanvasID)
	if err != nil || canvas.OrganizationID != scope.OrganizationID || canvas.FactoryID == nil || *canvas.FactoryID != scope.FactoryID || canvas.LiveVersionID == nil {
		return nil
	}
	source, err := models.FindAutomationSourceByArtifact(db, scope.OrganizationID, scope.CanvasID.String())
	if err != nil || source.FactoryID != scope.FactoryID || source.ArtifactRevision != canvas.LiveVersionID.String() {
		return nil
	}
	document, err := automationspec.Parse(source.Source)
	if err != nil {
		return nil
	}
	var grants []RunnerToolScope
	if document.Agent != nil && document.Agent.EnableReviewer {
		grants = append(grants, ScopeCodeReview)
	}
	for _, tool := range runnerTools {
		if tool.Scope == ScopeCodeReview {
			continue
		}
		if IsGitHubPullRequestScope(tool.Scope) && slices.Contains(document.GitHubPullRequestTools, tool.Name) {
			grants = append(grants, tool.Scope)
		}
	}
	return grants
}

// ActiveGitHubPullRequestScopes intersects issued scopes with live grants.
func ActiveGitHubPullRequestScopes(db *gorm.DB, scope *RunnerScope) []RunnerToolScope {
	if !slices.ContainsFunc(scope.Scopes, IsGitHubPullRequestScope) {
		return nil
	}
	execution, err := validateRunnerExecution(db, scope)
	if err != nil || execution.State != models.CanvasNodeExecutionStateStarted {
		return nil
	}
	run, err := models.FindCanvasRunInTransaction(db, scope.CanvasID, scope.CanvasRunID)
	if err != nil || run.State == models.CanvasRunStateCancelling || run.State == models.CanvasRunStateFinished {
		return nil
	}
	grants := publishedGitHubPullRequestScopes(db, scope)
	return slices.DeleteFunc(grants, func(grant RunnerToolScope) bool { return !scope.HasScope(grant) })
}

// ValidateRunnerScope rechecks the signed run associations on every request.
// A token outlives its run, so the backend must not trust the claims alone.
func ValidateRunnerScope(db *gorm.DB, scope *RunnerScope) error {
	return validateRunnerScope(db, scope, []string{models.CanvasNodeExecutionStateStarted})
}

// validateRunnerTokenScope permits startup before NodeExecutor commits the
// started state. Requests require a committed, started execution.
func validateRunnerTokenScope(db *gorm.DB, scope *RunnerScope) error {
	return validateRunnerScope(db, scope, []string{models.CanvasNodeExecutionStatePending, models.CanvasNodeExecutionStateStarted})
}

func validateRunnerScope(db *gorm.DB, scope *RunnerScope, executionStates []string) error {
	execution, err := validateRunnerExecution(db, scope)
	if err != nil {
		return err
	}
	if !slices.Contains(executionStates, execution.State) {
		return fmt.Errorf("runner execution is inactive")
	}
	if scope.RunnerTaskID != uuid.Nil {
		task, err := models.FindRunnerTask(db, scope.RunnerTaskID)
		if err != nil || task.OrganizationID != scope.OrganizationID || task.State != models.RunnerTaskStateRunning || task.CancelRequestedAt != nil {
			return fmt.Errorf("runner task is inactive")
		}
		linked, err := task.FindExecution(db)
		if err != nil || linked.ID != scope.NodeExecutionID {
			return fmt.Errorf("runner task does not match execution")
		}
	}
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(db, scope.CanvasID)
	if err != nil || canvas.OrganizationID != scope.OrganizationID {
		return fmt.Errorf("runner canvas does not match")
	}

	switch scope.Flow {
	case RunnerFlowPlanning:
		return validatePlanningRunnerScope(db, scope)
	case RunnerFlowMergeConfidence:
		if canvas.FactoryID == nil || *canvas.FactoryID != scope.FactoryID {
			return fmt.Errorf("runner canvas does not match")
		}
		return nil
	case RunnerFlowSchedule:
		if canvas.FactoryID == nil || *canvas.FactoryID != scope.FactoryID {
			return fmt.Errorf("runner canvas does not match")
		}
		return nil
	case RunnerFlowAssistant:
		if canvas.FactoryID == nil || *canvas.FactoryID != scope.FactoryID {
			return fmt.Errorf("runner canvas does not match")
		}
		chat, err := models.FindTaskChatByRun(db, scope.CanvasRunID)
		if err != nil || chat.OrganizationID != scope.OrganizationID || chat.FactoryID != scope.FactoryID || chat.WorkOrderID != scope.WorkOrderID {
			return fmt.Errorf("runner task chat does not match")
		}
		if chat.State != models.TaskChatStateRunning {
			return fmt.Errorf("runner task chat is inactive")
		}
		run, err := models.FindUnscopedCanvasRun(db, scope.CanvasRunID)
		if err != nil || run.State != models.CanvasRunStateStarted {
			return fmt.Errorf("runner task chat is inactive")
		}
		var order models.FactoryWorkOrder
		if err := db.First(&order, "id = ?", chat.WorkOrderID).Error; err != nil || order.IsArchived() {
			return fmt.Errorf("runner task chat is inactive")
		}
		return nil
	case RunnerFlowTask:
		if canvas.FactoryID == nil || *canvas.FactoryID != scope.FactoryID {
			return fmt.Errorf("runner canvas does not match")
		}
		linked, err := ResolveArtifactRunContext(db, scope.CanvasRunID)
		if err != nil || linked.OrganizationID != scope.OrganizationID || linked.FactoryID != scope.FactoryID ||
			linked.WorkOrderID != scope.WorkOrderID || linked.CanvasID != scope.CanvasID {
			return fmt.Errorf("runner task association does not match")
		}
		return nil
	default:
		return fmt.Errorf("invalid runner flow %q", scope.Flow)
	}
}

func validateRunnerExecution(db *gorm.DB, scope *RunnerScope) (*models.CanvasNodeExecution, error) {
	execution, err := models.FindNodeExecutionInTransaction(db, scope.CanvasID, scope.NodeExecutionID)
	if err != nil || execution.RunID != scope.CanvasRunID || execution.NodeID != scope.NodeID {
		return nil, fmt.Errorf("runner execution does not match")
	}
	run, err := models.FindUnscopedCanvasRun(db, scope.CanvasRunID)
	if err != nil || run.WorkflowID != scope.CanvasID {
		return nil, fmt.Errorf("runner run does not match")
	}
	if run.State == models.CanvasRunStateCancelling || run.State == models.CanvasRunStateFinished {
		return nil, fmt.Errorf("runner run is inactive")
	}
	return execution, nil
}

func validatePlanningRunnerScope(db *gorm.DB, scope *RunnerScope) error {
	session, err := models.FindPlanningSession(db, scope.OrganizationID, scope.FactoryID, scope.PlanningSessionID)
	if err != nil || session.CanvasRunID == nil || *session.CanvasRunID != scope.CanvasRunID || !session.IsAnalysisSession() || session.State == models.PlanningSessionStateEnded {
		return fmt.Errorf("runner planning session does not match")
	}
	return nil
}
