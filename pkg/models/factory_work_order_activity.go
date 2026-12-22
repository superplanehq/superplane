package models

import (
	"errors"
	"slices"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// CreatedByCanvas reports whether a run of the automation canvas created the task.
func (o *FactoryWorkOrder) CreatedByCanvas(tx *gorm.DB, canvasID uuid.UUID) (bool, error) {
	if o.SourceRunID == nil {
		return false, nil
	}
	run, err := FindUnscopedCanvasRun(tx, *o.SourceRunID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return run.WorkflowID == canvasID, nil
}

// HasActiveWork reports whether a run other than exceptRunID works on the
// task, a line stage has pending work, or a pull request is still open.
func (o *FactoryWorkOrder) HasActiveWork(tx *gorm.DB, exceptRunID uuid.UUID) (bool, error) {
	runs, err := o.ListRuns(tx)
	if err != nil {
		return false, err
	}
	for _, run := range runs {
		if run.ID != exceptRunID && (run.State == CanvasRunStatePending || run.State == CanvasRunStateStarted) {
			return true, nil
		}
	}

	dispatch, err := o.FindActiveLineDispatch(tx)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	if err == nil {
		open, err := dispatch.HasOpenWork(tx)
		if err != nil || open {
			return open, err
		}
	}

	pullRequests, err := ListPullRequestsByWorkOrderIDs(tx, []uuid.UUID{o.ID})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(pullRequests[o.ID], func(pullRequest FactoryPullRequest) bool {
		return pullRequest.State == FactoryPullRequestStateOpen || pullRequest.State == FactoryPullRequestStateDraft
	}), nil
}
