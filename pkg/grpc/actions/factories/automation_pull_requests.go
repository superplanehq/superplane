package factories

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// AutomationPullRequest is a server-resolved GitHub target and its verified run ancestry.
type AutomationPullRequest struct {
	PullRequest *models.FactoryPullRequest
	Client      *common.Client
	runIDs      []uuid.UUID
}

type AutomationPullRequestConflict struct{ Message string }

func (e *AutomationPullRequestConflict) Error() string { return e.Message }

func ResolveAutomationPullRequest(db *gorm.DB, deps IntakeDependencies, factory *models.Factory, order *models.FactoryWorkOrder, runID, requestedID uuid.UUID) (*AutomationPullRequest, error) {
	if runID == uuid.Nil {
		return nil, errors.New("run is required")
	}
	var runIDs []uuid.UUID
	var boundID uuid.UUID
	for runID != uuid.Nil {
		if len(runIDs) >= 32 || slices.Contains(runIDs, runID) {
			return nil, errors.New("cannot resolve run ancestry")
		}
		runIDs = append(runIDs, runID)
		run, err := models.FindUnscopedCanvasRun(db, runID)
		if err != nil {
			return nil, err
		}
		id, err := automationRunPullRequestID(db, factory, run)
		if err != nil {
			return nil, err
		}
		if id != uuid.Nil {
			if boundID != uuid.Nil && boundID != id {
				return nil, invalidTaskPullRequest("The run has conflicting pull request targets.")
			}
			boundID = id
		}
		if run.ParentRunID == nil {
			break
		}
		runID = *run.ParentRunID
	}
	if boundID != uuid.Nil {
		if requestedID != uuid.Nil && requestedID != boundID {
			return nil, invalidTaskPullRequest("Select the pull request for this run.")
		}
		requestedID = boundID
	}
	linked, err := ListTaskPullRequests(db, order)
	if err != nil {
		return nil, err
	}
	pr, err := selectAutomationPullRequest(linked, requestedID)
	if err != nil {
		return nil, err
	}
	allowed, err := factory.IsWorkspaceRepository(db, pr.Repository)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, models.ErrFactoryPullRequestRepositoryNotInWorkspace
	}
	if factory.OnboardingConfigValue().EffectiveVCSProvider() != models.ProviderGitHub {
		return nil, ErrTaskPullRequestGitHubNotConnected
	}
	client, err := githubIntegrationClient(db, deps, factory)
	if err != nil {
		return nil, ErrTaskPullRequestGitHubNotConnected
	}
	page, err := url.Parse(pr.URL)
	if err != nil || !client.Host().IsWebHostname(page.Hostname()) {
		return nil, invalidTaskPullRequest("The pull request does not match the workspace GitHub host.")
	}
	return &AutomationPullRequest{PullRequest: pr, Client: client, runIDs: runIDs}, nil
}

func automationRunPullRequestID(db *gorm.DB, factory *models.Factory, run *models.CanvasRun) (uuid.UUID, error) {
	activity, err := models.FindPullRequestActivityByRunID(db, run.ID)
	if err == nil {
		return activity.PullRequestID, nil
	}
	if !errors.Is(err, models.ErrFactoryPullRequestActivityNotFound) {
		return uuid.Nil, err
	}
	event, err := models.FindRootEventForRun(db, run.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, nil
	}
	if err != nil {
		return uuid.Nil, err
	}
	payload, _ := models.RootEventSourcePayload(event.Data.Data()).(map[string]any)
	bound, _ := payload["pullRequest"].(map[string]any)
	if raw, exists := bound["id"]; exists {
		id, _ := raw.(string)
		return uuid.Parse(id)
	}
	envelope, _ := event.Data.Data().(map[string]any)
	if envelope["type"] != "github.pullRequest" {
		return uuid.Nil, nil
	}
	repository, _ := payload["repository"].(map[string]any)
	name, _ := repository["full_name"].(string)
	pull, _ := payload["pull_request"].(map[string]any)
	number, err := strconv.ParseInt(fmt.Sprint(pull["number"]), 10, 64)
	if err != nil {
		return uuid.Nil, invalidTaskPullRequest("The run has no valid GitHub pull request number.")
	}
	pr, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{Provider: models.ProviderGitHub, Repository: name, Number: number})
	if err != nil {
		return uuid.Nil, err
	}
	return pr.ID, nil
}

func selectAutomationPullRequest(linked []models.FactoryPullRequest, id uuid.UUID) (*models.FactoryPullRequest, error) {
	var selected *models.FactoryPullRequest
	for i := range linked {
		pr := &linked[i]
		if pr.Provider != models.ProviderGitHub || (id != uuid.Nil && pr.ID != id) {
			continue
		}
		if selected != nil {
			return nil, invalidTaskPullRequest("This task has several GitHub pull requests. Pass a linked pull_request_id.")
		}
		selected = pr
	}
	if selected == nil {
		return nil, invalidTaskPullRequest("Select a GitHub pull request linked to this task.")
	}
	return selected, nil
}

func (target *AutomationPullRequest) Close(ctx context.Context) (bool, error) {
	pr := target.PullRequest
	current, _, err := target.Client.GetPullRequest(ctx, pr.Repository, int(pr.Number))
	if err != nil {
		return false, err
	}
	if current.GetMerged() || pr.State == models.FactoryPullRequestStateMerged {
		return false, &AutomationPullRequestConflict{"The pull request is already merged."}
	}
	switch current.GetState() {
	case "closed":
		return false, nil
	case "open":
		closed, _, err := target.Client.EditPullRequest(ctx, pr.Repository, int(pr.Number), &github.PullRequest{State: github.Ptr("closed")})
		if err != nil {
			return false, err
		}
		if closed.GetMerged() || closed.GetState() != "closed" {
			return false, &AutomationPullRequestConflict{"GitHub did not confirm that the pull request closed without a merge."}
		}
		return true, nil
	default:
		return false, errFactoryPullRequestMissing
	}
}

func (target *AutomationPullRequest) Merge(ctx context.Context, factory *models.Factory, order *models.FactoryWorkOrder, method, expectedHead string) (string, error) {
	pr := target.PullRequest
	if err := target.checkMergeOwnership(database.DB(ctx), order, pr); err != nil {
		return "", err
	}
	current, _, err := target.Client.GetPullRequest(ctx, pr.Repository, int(pr.Number))
	if err != nil {
		return "", err
	}
	if current.GetState() != "open" || current.GetMerged() {
		return "", &AutomationPullRequestConflict{"The pull request is not open."}
	}
	if current.GetHead().GetSHA() != expectedHead {
		return "", &AutomationPullRequestConflict{"The pull request head changed."}
	}
	result, err := evaluateLiveGitHubMergeability(ctx, target.Client, &factoryPullRequestMergeability{HeadSHA: expectedHead, PullRequest: pr}, current)
	if err != nil {
		return "", err
	}
	if !result.CanMerge {
		return "", &AutomationPullRequestConflict{result.Message}
	}
	if !githubRepositoryAllowsMergeMethod(result.githubRepository, method) {
		return "", &AutomationPullRequestConflict{"The repository does not allow this merge method."}
	}
	var sha string
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Follow line admission's lock order: dispatch, task, then pull request.
		dispatch, err := order.FindActiveLineDispatch(tx)
		if err == nil {
			if _, err := models.LockWorkOrderLineDispatch(tx, dispatch.ID); err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := order.LockForUpdate(tx); err != nil {
			return err
		}
		if !order.IsOpen() {
			return &AutomationPullRequestConflict{"The task is no longer open."}
		}
		if active, err := order.FindActiveLineDispatch(tx); err == nil {
			if dispatch == nil || active.ID != dispatch.ID {
				return &AutomationPullRequestConflict{mergeBlockedActiveRun}
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		lockedPR := *pr
		if err := lockedPR.LockForUpdate(tx); err != nil {
			return err
		}
		if lockedPR.WorkOrderID != order.ID || lockedPR.FactoryID != factory.ID || lockedPR.OrganizationID != factory.OrganizationID ||
			lockedPR.Provider != pr.Provider || lockedPR.Repository != pr.Repository || lockedPR.Number != pr.Number {
			return &AutomationPullRequestConflict{"The task pull request changed."}
		}
		if err := target.checkMergeOwnership(tx, order, &lockedPR); err != nil {
			return err
		}
		merged, _, err := target.Client.MergePullRequest(ctx, pr.Repository, int(pr.Number), "", &github.PullRequestOptions{MergeMethod: method, SHA: expectedHead})
		if err != nil {
			return err
		}
		if !merged.GetMerged() || merged.GetSHA() == "" {
			return &AutomationPullRequestConflict{"GitHub did not confirm the merge. Check the repository rules."}
		}
		sha = merged.GetSHA()
		return nil
	})
	return sha, err
}

func githubRepositoryAllowsMergeMethod(repository *github.Repository, method string) bool {
	switch method {
	case "merge":
		return repository.GetAllowMergeCommit()
	case "squash":
		return repository.GetAllowSquashMerge()
	case "rebase":
		return repository.GetAllowRebaseMerge()
	default:
		return false
	}
}

func (target *AutomationPullRequest) checkMergeOwnership(tx *gorm.DB, order *models.FactoryWorkOrder, pr *models.FactoryPullRequest) error {
	blocked := &AutomationPullRequestConflict{mergeBlockedActiveRun}
	if active := pr.ActiveMutationRunID; active != nil {
		if !slices.Contains(target.runIDs, *active) {
			return blocked
		}
		activity, err := models.FindPullRequestActivityByRunID(tx, *active)
		if err != nil || activity.PullRequestID != pr.ID || activity.State != models.FactoryPullRequestActivityStateActive || activity.Access != models.FactoryPullRequestAccessExclusive {
			return blocked
		}
	}
	dispatch, err := order.FindActiveLineDispatch(tx)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	owner, err := models.FindWorkOrderExecutionForRun(tx, target.runIDs[0])
	if err != nil || owner.LineDispatchID != dispatch.ID || owner.WorkOrderID != order.ID || owner.FactoryID != order.FactoryID || owner.OrganizationID != order.OrganizationID ||
		owner.Status != models.FactoryWorkOrderExecutionStatusRunning || owner.RunID == nil || !slices.Contains(target.runIDs, *owner.RunID) {
		return blocked
	}
	records, err := models.ListFactoryWorkOrderExecutionsByLineDispatchIDs(tx, []uuid.UUID{dispatch.ID})
	if err != nil {
		return err
	}
	for _, record := range records[dispatch.ID] {
		if record.ID != owner.ID && (record.Status == models.FactoryWorkOrderExecutionStatusPending || record.Status == models.FactoryWorkOrderExecutionStatusRunning) {
			return blocked
		}
	}
	return nil
}
