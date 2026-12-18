package models

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type FactoryPullRequestActivityParams struct {
	RunID             uuid.UUID
	Title             string
	Description       string
	RevisionSHA       string
	Access            string
	FeedbackHandlerID *uuid.UUID
}

type FactoryPullRequestActivityOutcome string

const githubVerificationSection = "\n\nGitHub review verification: "

const (
	FactoryPullRequestActivityOutcomeReady        FactoryPullRequestActivityOutcome = "ready"
	FactoryPullRequestActivityOutcomeWaiting      FactoryPullRequestActivityOutcome = "waiting"
	FactoryPullRequestActivityOutcomeLimitReached FactoryPullRequestActivityOutcome = "limit_reached"
)

type FactoryPullRequestActivityResult struct {
	Activity        *FactoryPullRequestRun
	Revision        *FactoryPullRequestRevision
	CurrentRevision *FactoryPullRequestRevision
	Outcome         FactoryPullRequestActivityOutcome
}

type FactoryPullRequestAccessResult struct {
	Activity        *FactoryPullRequestRun
	CurrentRevision *FactoryPullRequestRevision
	Outcome         FactoryPullRequestActivityOutcome
}

func (p *FactoryPullRequest) CreateActivity(tx *gorm.DB, params FactoryPullRequestActivityParams) (*FactoryPullRequestActivityResult, error) {
	if params.RunID == uuid.Nil {
		return nil, fmt.Errorf("%w: run id is required", ErrFactoryPullRequestInvalid)
	}

	access, err := normalizeActivityAccess(params.Access)
	if err != nil {
		return nil, err
	}

	order, err := p.lockActivityWorkOrder(tx)
	if err != nil {
		return nil, err
	}
	if err := order.RequireExecutionOwner(tx, true); err != nil {
		return nil, err
	}
	if err := p.LockForUpdate(tx); err != nil {
		return nil, err
	}

	existing, err := FindPullRequestActivityByRunID(tx, params.RunID)
	if err == nil {
		if existing.PullRequestID != p.ID {
			return nil, ErrFactoryPullRequestRunAlreadyLinked
		}
		return p.existingActivityResult(tx, existing, access)
	}
	if !errors.Is(err, ErrFactoryPullRequestActivityNotFound) {
		return nil, err
	}

	result := &FactoryPullRequestActivityResult{}
	var revision *FactoryPullRequestRevision
	if sha := strings.TrimSpace(params.RevisionSHA); sha != "" {
		observed, observeErr := p.ObserveRevision(tx, sha)
		if observeErr != nil {
			return nil, observeErr
		}
		revision = observed.Revision
		result.Revision = revision
	}

	if revision != nil && params.FeedbackHandlerID != nil {
		existingActivity, existingErr := findActiveHandlerRevisionActivity(tx, p.ID, revision.ID, *params.FeedbackHandlerID)
		if existingErr != nil {
			return nil, existingErr
		}
		if existingActivity != nil && existingActivity.RunID != params.RunID {
			return nil, ErrFactoryPullRequestActivityDuplicate
		}
	}

	activity, err := p.insertActivity(tx, params, revision, FactoryPullRequestActivityStateActive, access)
	if err != nil {
		return nil, err
	}
	run, err := FindUnscopedCanvasRun(tx, activity.RunID)
	if err != nil {
		return nil, err
	}
	if err := RecordTaskChatRunEvent(tx, order, run, "started", "", ""); err != nil {
		return nil, err
	}

	result.Activity = activity
	result.Revision = revision
	result.CurrentRevision = currentRevisionOf(tx, p)

	if access != FactoryPullRequestAccessExclusive {
		result.Outcome = FactoryPullRequestActivityOutcomeReady
		return result, nil
	}

	accessResult, err := p.grantOrQueueExclusiveAccess(tx, activity)
	if err != nil {
		return nil, err
	}
	result.Activity = accessResult.Activity
	result.Outcome = accessResult.Outcome
	result.CurrentRevision = accessResult.CurrentRevision
	return result, nil
}

func (p *FactoryPullRequest) RequestExclusiveAccess(tx *gorm.DB, activity *FactoryPullRequestRun) (*FactoryPullRequestAccessResult, error) {
	if activity == nil {
		return nil, fmt.Errorf("%w: activity is required", ErrFactoryPullRequestInvalid)
	}
	if _, err := p.lockActivityWorkOrder(tx); err != nil {
		return nil, err
	}
	if err := p.LockForUpdate(tx); err != nil {
		return nil, err
	}
	return p.grantOrQueueExclusiveAccess(tx, activity)
}

func (a *FactoryPullRequestRun) RequestExclusiveAccess(tx *gorm.DB) (*FactoryPullRequestAccessResult, error) {
	var pullRequest FactoryPullRequest
	if err := tx.Where("id = ?", a.PullRequestID).First(&pullRequest).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryPullRequestNotFound
		}
		return nil, err
	}
	return pullRequest.RequestExclusiveAccess(tx, a)
}

func (a *FactoryPullRequestRun) UpdateContent(tx *gorm.DB, title, description *string) error {
	return a.updateContent(tx, title, description, false)
}

func (a *FactoryPullRequestRun) updateContent(tx *gorm.DB, title, description *string, replaceVerification bool) error {
	now := time.Now()
	updates := map[string]any{"updated_at": now}
	if title != nil {
		a.Title = strings.TrimSpace(*title)
		updates["title"] = a.Title
	}
	if description != nil {
		a.Description = strings.TrimSpace(*description)
		updates["description"] = a.Description
		if !replaceVerification {
			// The selection step and the background check can finish in either order.
			updates["description"] = gorm.Expr(`trim(leading E'\n' FROM ? || COALESCE(
				substring(E'\n\n' || description FROM NULLIF(strpos(E'\n\n' || description, ?), 0)), ''))`, a.Description, githubVerificationSection)
		}
	}
	a.UpdatedAt = now
	return tx.Model(a).
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "description"}}}).
		Where("pull_request_id = ? AND run_id = ?", a.PullRequestID, a.RunID).
		Updates(updates).Error
}

func SyncPublicationPullRequestActivity(tx *gorm.DB, organizationID, integrationID uuid.UUID, key string, revision int64, verification core.PullRequestVerification) (*FactoryPullRequest, error) {
	var changed *FactoryPullRequest
	err := tx.Transaction(func(tx *gorm.DB) error {
		if err := lockOrderedPublication(tx, integrationID, key); err != nil {
			return err
		}
		record, err := FindOrderedPublication(tx, integrationID, key)
		if err != nil || record == nil || record.Revision != revision {
			return err
		}
		var root CanvasEvent
		err = tx.Joins("JOIN workflows ON workflows.id = workflow_events.workflow_id").
			Where("workflow_events.id = ? AND workflow_events.workflow_id = ? AND workflow_events.execution_id IS NULL AND workflows.organization_id = ?",
				record.Order.AttemptRootEventID, record.OwnerCanvasID, organizationID).First(&root).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		activity, err := FindPullRequestActivityByRunID(tx.Clauses(clause.Locking{Strength: "UPDATE"}), root.RunID)
		if errors.Is(err, ErrFactoryPullRequestActivityNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var pr FactoryPullRequest
		err = tx.Where("id = ? AND organization_id = ? AND provider = ? AND lower(repository) = lower(?) AND number = ?",
			activity.PullRequestID, organizationID, FactoryPullRequestProviderGitHub, verification.Repository, verification.Number).First(&pr).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		selection, _, _ := strings.Cut("\n\n"+activity.Description, githubVerificationSection)
		description := strings.TrimSpace(selection + githubVerificationSection + verification.Result + " — " + verification.Reason)
		if activity.Description == description {
			return nil
		}
		if err := activity.updateContent(tx, nil, &description, true); err != nil {
			return err
		}
		changed = &pr
		return nil
	})
	return changed, err
}

func (a *FactoryPullRequestRun) Finalize(tx *gorm.DB, run *CanvasRun) error {
	if run == nil {
		return fmt.Errorf("%w: run is required", ErrFactoryPullRequestInvalid)
	}

	var pullRequest FactoryPullRequest
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", a.PullRequestID).
		First(&pullRequest).Error; err != nil {
		return err
	}

	now := time.Now()
	nextState := a.State
	if a.State == FactoryPullRequestActivityStateActive {
		nextState = FactoryPullRequestActivityStateFinished
	}

	nextAccess := a.Access
	if a.Access == FactoryPullRequestAccessExclusive || a.Access == FactoryPullRequestAccessWaiting {
		nextAccess = FactoryPullRequestAccessReleased
	}

	a.State = nextState
	a.Access = nextAccess
	a.UpdatedAt = now
	if err := tx.Model(a).
		Where("pull_request_id = ? AND run_id = ?", a.PullRequestID, a.RunID).
		Updates(map[string]any{
			"state":      nextState,
			"access":     nextAccess,
			"updated_at": now,
		}).Error; err != nil {
		return err
	}

	if pullRequest.ActiveMutationRunID != nil && *pullRequest.ActiveMutationRunID == a.RunID {
		if err := tx.Model(&pullRequest).Update("active_mutation_run_id", nil).Error; err != nil {
			return err
		}
		pullRequest.ActiveMutationRunID = nil
	}

	return nil
}

// ContinueFixes resumes automatic fixes after the attempt limit paused them.
// Attempts that exist before this call stop counting toward the limit. It
// fails when the activity is not paused or a person already continued it.
func (a *FactoryPullRequestRun) ContinueFixes(tx *gorm.DB) error {
	now := time.Now()
	result := tx.Model(&FactoryPullRequestRun{}).
		Where("pull_request_id = ? AND run_id = ?", a.PullRequestID, a.RunID).
		Where("state = ?", FactoryPullRequestActivityStateLimitReached).
		Where("fixes_continued_at IS NULL").
		Updates(map[string]any{
			"fixes_continued_at": now,
			"updated_at":         now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrFactoryPullRequestFixesNotPaused
	}

	a.FixesContinuedAt = &now
	a.UpdatedAt = now
	return nil
}

func FindPullRequestActivityByRunID(tx *gorm.DB, runID uuid.UUID) (*FactoryPullRequestRun, error) {
	var activity FactoryPullRequestRun
	err := tx.Where("run_id = ?", runID).First(&activity).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryPullRequestActivityNotFound
		}
		return nil, err
	}
	return &activity, nil
}

func (p *FactoryPullRequest) lockActivityWorkOrder(tx *gorm.DB) (*FactoryWorkOrder, error) {
	// Do not wait behind deletion while the worker holds an execution lock.
	var order FactoryWorkOrder
	err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Where("id = ?", p.WorkOrderID).First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, &CodexConnectionBusyError{}
	}
	if err != nil {
		return nil, err
	}
	if order.IsArchived() {
		return nil, fmt.Errorf("%w: task is archived", ErrFactoryWorkOrderInvalidState)
	}
	return &order, nil
}

func (p *FactoryPullRequest) insertActivity(
	tx *gorm.DB,
	params FactoryPullRequestActivityParams,
	revision *FactoryPullRequestRevision,
	state, access string,
) (*FactoryPullRequestRun, error) {
	now := time.Now()
	activity := &FactoryPullRequestRun{
		PullRequestID:     p.ID,
		RunID:             params.RunID,
		FeedbackHandlerID: params.FeedbackHandlerID,
		Access:            access,
		State:             state,
		Title:             strings.TrimSpace(params.Title),
		Description:       strings.TrimSpace(params.Description),
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if revision != nil {
		activity.RevisionID = &revision.ID
	}

	if err := tx.Create(activity).Error; err != nil {
		return nil, mapFactoryPullRequestRunConstraintError(err)
	}
	return activity, nil
}

func (p *FactoryPullRequest) existingActivityResult(
	tx *gorm.DB,
	activity *FactoryPullRequestRun,
	requestedAccess string,
) (*FactoryPullRequestActivityResult, error) {
	result := &FactoryPullRequestActivityResult{
		Activity:        activity,
		CurrentRevision: currentRevisionOf(tx, p),
		Outcome:         outcomeForActivity(activity),
	}
	if activity.RevisionID != nil {
		revision, err := FindPullRequestRevision(tx, *activity.RevisionID)
		if err != nil {
			return nil, err
		}
		result.Revision = revision
	}
	if requestedAccess != FactoryPullRequestAccessExclusive {
		return result, nil
	}
	if activity.State != FactoryPullRequestActivityStateActive {
		return result, nil
	}

	accessResult, err := p.grantOrQueueExclusiveAccess(tx, activity)
	if err != nil {
		return nil, err
	}
	result.Activity = accessResult.Activity
	result.Outcome = accessResult.Outcome
	result.CurrentRevision = accessResult.CurrentRevision
	return result, nil
}

func (p *FactoryPullRequest) grantOrQueueExclusiveAccess(tx *gorm.DB, activity *FactoryPullRequestRun) (*FactoryPullRequestAccessResult, error) {
	if err := reloadActivity(tx, activity); err != nil {
		return nil, err
	}

	result := &FactoryPullRequestAccessResult{
		Activity:        activity,
		CurrentRevision: currentRevisionOf(tx, p),
	}

	if activity.State == FactoryPullRequestActivityStateLimitReached {
		result.Outcome = FactoryPullRequestActivityOutcomeLimitReached
		return result, nil
	}
	if activity.State != FactoryPullRequestActivityStateActive {
		result.Outcome = FactoryPullRequestActivityOutcomeReady
		return result, nil
	}

	if p.ActiveMutationRunID != nil && *p.ActiveMutationRunID == activity.RunID {
		result.Outcome = FactoryPullRequestActivityOutcomeReady
		return result, nil
	}

	now := time.Now()
	if activity.AccessRequestedAt == nil {
		activity.AccessRequestedAt = &now
	}
	activity.Access = FactoryPullRequestAccessWaiting
	activity.UpdatedAt = now
	if err := tx.Model(activity).
		Where("pull_request_id = ? AND run_id = ?", activity.PullRequestID, activity.RunID).
		Updates(map[string]any{
			"access":              FactoryPullRequestAccessWaiting,
			"access_requested_at": activity.AccessRequestedAt,
			"updated_at":          now,
		}).Error; err != nil {
		return nil, err
	}

	if p.ActiveMutationRunID != nil && *p.ActiveMutationRunID != activity.RunID {
		result.Outcome = FactoryPullRequestActivityOutcomeWaiting
		return result, nil
	}

	oldest, err := oldestWaitingActivity(tx, p.ID)
	if err != nil {
		return nil, err
	}
	if oldest == nil || oldest.RunID != activity.RunID {
		result.Outcome = FactoryPullRequestActivityOutcomeWaiting
		return result, nil
	}

	return p.grantExclusiveAccess(tx, activity)
}

func (p *FactoryPullRequest) grantExclusiveAccess(tx *gorm.DB, activity *FactoryPullRequestRun) (*FactoryPullRequestAccessResult, error) {
	result := &FactoryPullRequestAccessResult{
		Activity:        activity,
		CurrentRevision: currentRevisionOf(tx, p),
	}

	if activity.FeedbackHandlerID != nil {
		handler, err := FindPRFeedbackHandlerByID(tx, *activity.FeedbackHandlerID)
		if err != nil && !errors.Is(err, ErrFactoryPRFeedbackHandlerNotFound) {
			return nil, err
		}
		if handler != nil && handler.MaximumAttempts != nil {
			reserved, limitErr := p.reserveAttempt(tx, activity, *handler.MaximumAttempts)
			if limitErr != nil {
				return nil, limitErr
			}
			if !reserved {
				result.Outcome = FactoryPullRequestActivityOutcomeLimitReached
				return result, nil
			}
		}
	}

	now := time.Now()
	activity.Access = FactoryPullRequestAccessExclusive
	activity.AccessGrantedAt = &now
	activity.UpdatedAt = now
	if err := tx.Model(activity).
		Where("pull_request_id = ? AND run_id = ?", activity.PullRequestID, activity.RunID).
		Updates(map[string]any{
			"access":            FactoryPullRequestAccessExclusive,
			"access_granted_at": now,
			"updated_at":        now,
		}).Error; err != nil {
		return nil, err
	}

	p.ActiveMutationRunID = &activity.RunID
	if err := tx.Model(p).Update("active_mutation_run_id", activity.RunID).Error; err != nil {
		return nil, err
	}

	result.Outcome = FactoryPullRequestActivityOutcomeReady
	return result, nil
}

func (p *FactoryPullRequest) reserveAttempt(tx *gorm.DB, activity *FactoryPullRequestRun, maximumAttempts int) (bool, error) {
	if activity.Attempt != nil {
		return true, nil
	}

	count, err := p.countAttemptsSinceReset(tx, *activity.FeedbackHandlerID)
	if err != nil {
		return false, err
	}
	if count >= maximumAttempts {
		now := time.Now()
		activity.State = FactoryPullRequestActivityStateLimitReached
		activity.Access = FactoryPullRequestAccessReleased
		activity.AttemptLimit = &maximumAttempts
		activity.UpdatedAt = now
		if err := tx.Model(activity).
			Where("pull_request_id = ? AND run_id = ?", activity.PullRequestID, activity.RunID).
			Updates(map[string]any{
				"state":         FactoryPullRequestActivityStateLimitReached,
				"access":        FactoryPullRequestAccessReleased,
				"attempt_limit": maximumAttempts,
				"updated_at":    now,
			}).Error; err != nil {
			return false, err
		}
		return false, nil
	}

	attempt := count + 1
	activity.Attempt = &attempt
	activity.AttemptLimit = &maximumAttempts
	if err := tx.Model(activity).
		Where("pull_request_id = ? AND run_id = ?", activity.PullRequestID, activity.RunID).
		Updates(map[string]any{
			"attempt":       attempt,
			"attempt_limit": maximumAttempts,
			"updated_at":    time.Now(),
		}).Error; err != nil {
		return false, err
	}
	return true, nil
}

func (p *FactoryPullRequest) countAttemptsSinceReset(tx *gorm.DB, handlerID uuid.UUID) (int, error) {
	passedAt, err := p.latestPassedEvaluationAt(tx, handlerID)
	if err != nil {
		return 0, err
	}
	continuedAt, err := p.latestFixesContinuedAt(tx, handlerID)
	if err != nil {
		return 0, err
	}

	query := tx.Model(&FactoryPullRequestRun{}).
		Where("feedback_handler_id = ?", handlerID).
		Where("pull_request_id = ?", p.ID).
		Where("attempt IS NOT NULL")

	if boundary := latestTime(passedAt, continuedAt); boundary != nil {
		query = query.Where("access_granted_at > ?", *boundary)
	}

	var count int64
	if err := query.Count(&count).Error; err != nil {
		return 0, err
	}
	return int(count), nil
}

func (p *FactoryPullRequest) latestPassedEvaluationAt(tx *gorm.DB, handlerID uuid.UUID) (*time.Time, error) {
	var times []time.Time
	err := tx.Table("factory_pull_request_runs AS activities").
		Joins("JOIN workflow_runs ON workflow_runs.id = activities.run_id").
		Where("activities.feedback_handler_id = ?", handlerID).
		Where("activities.pull_request_id = ?", p.ID).
		Where("activities.attempt IS NULL").
		Where("activities.access_granted_at IS NULL").
		Where("activities.state = ?", FactoryPullRequestActivityStateFinished).
		Where("workflow_runs.result = ?", CanvasRunResultPassed).
		Order("activities.updated_at DESC").
		Limit(1).
		Pluck("activities.updated_at", &times).
		Error
	if err != nil || len(times) == 0 {
		return nil, err
	}
	return &times[0], nil
}

func (p *FactoryPullRequest) latestFixesContinuedAt(tx *gorm.DB, handlerID uuid.UUID) (*time.Time, error) {
	var times []time.Time
	err := tx.Model(&FactoryPullRequestRun{}).
		Where("feedback_handler_id = ?", handlerID).
		Where("pull_request_id = ?", p.ID).
		Where("fixes_continued_at IS NOT NULL").
		Order("fixes_continued_at DESC").
		Limit(1).
		Pluck("fixes_continued_at", &times).
		Error
	if err != nil || len(times) == 0 {
		return nil, err
	}
	return &times[0], nil
}

func latestTime(first, second *time.Time) *time.Time {
	if first == nil {
		return second
	}
	if second == nil || first.After(*second) {
		return first
	}
	return second
}

func findActiveHandlerRevisionActivity(tx *gorm.DB, pullRequestID, revisionID, handlerID uuid.UUID) (*FactoryPullRequestRun, error) {
	var activity FactoryPullRequestRun
	err := tx.
		Where("pull_request_id = ?", pullRequestID).
		Where("revision_id = ?", revisionID).
		Where("feedback_handler_id = ?", handlerID).
		Where("state = ?", FactoryPullRequestActivityStateActive).
		First(&activity).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &activity, nil
}

func oldestWaitingActivity(tx *gorm.DB, pullRequestID uuid.UUID) (*FactoryPullRequestRun, error) {
	var activity FactoryPullRequestRun
	err := tx.
		Where("pull_request_id = ?", pullRequestID).
		Where("state = ?", FactoryPullRequestActivityStateActive).
		Where("access = ?", FactoryPullRequestAccessWaiting).
		Where("access_requested_at IS NOT NULL").
		Order("access_requested_at ASC").
		Order("created_at ASC").
		Order("run_id ASC").
		First(&activity).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &activity, nil
}

func reloadActivity(tx *gorm.DB, activity *FactoryPullRequestRun) error {
	reloaded, err := FindPullRequestActivityByRunID(tx, activity.RunID)
	if err != nil {
		return err
	}
	*activity = *reloaded
	return nil
}

func currentRevisionOf(tx *gorm.DB, pullRequest *FactoryPullRequest) *FactoryPullRequestRevision {
	if pullRequest.CurrentRevisionID == nil {
		return nil
	}
	revision, err := FindPullRequestRevision(tx, *pullRequest.CurrentRevisionID)
	if err != nil {
		return nil
	}
	return revision
}

func outcomeForActivity(activity *FactoryPullRequestRun) FactoryPullRequestActivityOutcome {
	switch activity.State {
	case FactoryPullRequestActivityStateLimitReached:
		return FactoryPullRequestActivityOutcomeLimitReached
	}
	if activity.Access == FactoryPullRequestAccessWaiting {
		return FactoryPullRequestActivityOutcomeWaiting
	}
	return FactoryPullRequestActivityOutcomeReady
}

func normalizeActivityAccess(access string) (string, error) {
	trimmed := strings.TrimSpace(access)
	if trimmed == "" {
		return FactoryPullRequestAccessConcurrent, nil
	}
	switch trimmed {
	case FactoryPullRequestAccessConcurrent, FactoryPullRequestAccessExclusive:
		return trimmed, nil
	default:
		return "", fmt.Errorf("%w: invalid access %q", ErrFactoryPullRequestInvalid, access)
	}
}
