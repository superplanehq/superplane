package runner

import (
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// ErrRunnerScopeDenied indicates a missing, inactive, or mismatched association.
var ErrRunnerScopeDenied = errors.New("runner scope denied")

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
	for _, tool := range runnerTools {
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
	err := validateRunnerScope(db, scope, []string{models.CanvasNodeExecutionStateStarted})
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound),
		errors.Is(err, models.ErrRunnerTaskNotFound),
		errors.Is(err, models.ErrFactoryPlanningSessionNotFound),
		errors.Is(err, ErrArtifactRunScopeNotFound),
		errors.Is(err, models.ErrFactoryNotFound),
		errors.Is(err, models.ErrFactoryPullRequestNotFound),
		errors.Is(err, models.ErrFactoryPullRequestLookupIncomplete):
		return fmt.Errorf("%w: %w", ErrRunnerScopeDenied, err)
	default:
		return err
	}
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
		return fmt.Errorf("%w: runner execution is inactive", ErrRunnerScopeDenied)
	}
	if scope.RunnerTaskID != uuid.Nil {
		task, err := models.FindRunnerTask(db, scope.RunnerTaskID)
		if err != nil {
			return fmt.Errorf("find runner task: %w", err)
		}
		if task.OrganizationID != scope.OrganizationID || task.State != models.RunnerTaskStateRunning || task.CancelRequestedAt != nil {
			return fmt.Errorf("%w: runner task is inactive", ErrRunnerScopeDenied)
		}
		linked, err := task.FindExecution(db)
		if err != nil {
			return fmt.Errorf("find runner task execution: %w", err)
		}
		if linked.ID != scope.NodeExecutionID {
			return fmt.Errorf("%w: runner task does not match execution", ErrRunnerScopeDenied)
		}
	}
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(db, scope.CanvasID)
	if err != nil {
		return fmt.Errorf("find runner canvas: %w", err)
	}
	if canvas.OrganizationID != scope.OrganizationID {
		return fmt.Errorf("%w: runner canvas does not match", ErrRunnerScopeDenied)
	}

	switch scope.Flow {
	case RunnerFlowPlanning:
		return validatePlanningRunnerScope(db, scope)
	case RunnerFlowMergeConfidence, RunnerFlowSchedule:
		if canvas.FactoryID == nil || *canvas.FactoryID != scope.FactoryID {
			return fmt.Errorf("%w: runner canvas does not match", ErrRunnerScopeDenied)
		}
		return nil
	case RunnerFlowTask:
		if canvas.FactoryID == nil || *canvas.FactoryID != scope.FactoryID {
			return fmt.Errorf("%w: runner canvas does not match", ErrRunnerScopeDenied)
		}
		linked, err := ResolveArtifactRunContext(db, scope.CanvasRunID)
		if err != nil {
			return fmt.Errorf("find runner task association: %w", err)
		}
		if linked.OrganizationID != scope.OrganizationID || linked.FactoryID != scope.FactoryID ||
			linked.WorkOrderID != scope.WorkOrderID || linked.CanvasID != scope.CanvasID {
			return fmt.Errorf("%w: runner task association does not match", ErrRunnerScopeDenied)
		}
		return nil
	default:
		return fmt.Errorf("%w: invalid runner flow %q", ErrRunnerScopeDenied, scope.Flow)
	}
}

func validateRunnerExecution(db *gorm.DB, scope *RunnerScope) (*models.CanvasNodeExecution, error) {
	execution, err := models.FindNodeExecutionInTransaction(db, scope.CanvasID, scope.NodeExecutionID)
	if err != nil {
		return nil, fmt.Errorf("find runner execution: %w", err)
	}
	if execution.RunID != scope.CanvasRunID || execution.NodeID != scope.NodeID {
		return nil, fmt.Errorf("%w: runner execution does not match", ErrRunnerScopeDenied)
	}
	run, err := models.FindUnscopedCanvasRun(db, scope.CanvasRunID)
	if err != nil {
		return nil, fmt.Errorf("find runner run: %w", err)
	}
	if run.WorkflowID != scope.CanvasID {
		return nil, fmt.Errorf("%w: runner run does not match", ErrRunnerScopeDenied)
	}
	if run.State == models.CanvasRunStateCancelling || run.State == models.CanvasRunStateFinished {
		return nil, fmt.Errorf("%w: runner run is inactive", ErrRunnerScopeDenied)
	}
	return execution, nil
}

func validatePlanningRunnerScope(db *gorm.DB, scope *RunnerScope) error {
	session, err := models.FindPlanningSession(db, scope.OrganizationID, scope.FactoryID, scope.PlanningSessionID)
	if err != nil {
		return fmt.Errorf("find runner planning session: %w", err)
	}
	if session.CanvasRunID == nil || *session.CanvasRunID != scope.CanvasRunID || !session.IsAnalysisSession() || session.State == models.PlanningSessionStateEnded {
		return fmt.Errorf("%w: runner planning session does not match", ErrRunnerScopeDenied)
	}
	return nil
}
