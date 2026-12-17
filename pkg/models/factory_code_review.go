package models

import (
	"errors"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const FactoryCodeReviewRunner = "factoryCodeReviewRunner"

// AdmitCodeReview leaves waiting revisions in the durable node queue. The
// reservation and runner dispatch commit together, before checkout starts.
func (item *CanvasNodeQueueItem) AdmitCodeReview(tx *gorm.DB) (bool, error) {
	event, err := FindCanvasEventInTransaction(tx, item.RootEventID)
	if err != nil {
		return false, err
	}
	payload, _ := RootEventSourcePayload(event.Data.Data()).(map[string]any)
	linked, _ := payload["pullRequest"].(map[string]any)
	id, _ := linked["id"].(string)
	github, _ := payload["pull_request"].(map[string]any)
	head, _ := github["head"].(map[string]any)
	sha, _ := head["sha"].(string)
	prID, err := uuid.Parse(id)
	if err != nil || sha == "" {
		// Other triggers have no linked review to serialize.
		return true, nil
	}
	var pr FactoryPullRequest
	workspace := tx.Model(&Canvas{}).Select("factory_id").Where("id = ?", item.WorkflowID)
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND factory_id = (?)", prID, workspace).Take(&pr).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Let the normal task authorization path reject a removed link.
		return true, nil
	}
	if err != nil {
		return false, err
	}
	review, err := pr.ReserveCodeReview(tx, item.RunID, sha, true)
	return review != nil, err
}

// FactoryCodeReview binds a review and its single optional fix to immutable runs.
// The PR row serializes admission and publication across automatic and manual runs.
type FactoryCodeReview struct {
	RunID         uuid.UUID `gorm:"primaryKey"`
	PullRequestID uuid.UUID
	HeadSHA       string
	Report        datatypes.JSON
	FixRequested  bool
	FixRunID      *uuid.UUID
	FixSHA        *string
}

func (p *FactoryPullRequest) ReserveCodeReview(tx *gorm.DB, runID uuid.UUID, head string, begin bool) (*FactoryCodeReview, error) {
	var review FactoryCodeReview
	err := tx.Where("run_id = ? AND pull_request_id = ? AND head_sha = ?", runID, p.ID, head).Take(&review).Error
	if err == nil {
		return &review, nil
	}
	if !begin || !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var active int64
	// A synchronize webhook can beat the feedback runner's completion event.
	// Wait for its push result before admitting another revision.
	err = tx.Model(&FactoryCodeReview{}).
		Joins("JOIN workflow_runs r ON r.id = factory_code_reviews.run_id").
		Joins("LEFT JOIN workflow_runs fix ON fix.id = factory_code_reviews.fix_run_id").
		Where("pull_request_id = ? AND (r.state <> ? OR (fix.state <> ? AND fix_sha IS NULL))",
			p.ID, CanvasRunStateFinished, CanvasRunStateFinished).Count(&active).Error
	if err != nil || active > 0 {
		return nil, err
	}
	review = FactoryCodeReview{RunID: runID, PullRequestID: p.ID, HeadSHA: head}
	return &review, tx.Create(&review).Error
}

func (r *FactoryCodeReview) CanRequestFix(tx *gorm.DB) (bool, error) {
	var count int64
	err := tx.Model(&FactoryCodeReview{}).Where("pull_request_id = ? AND fix_requested AND (head_sha = ? OR fix_sha = ?)", r.PullRequestID, r.HeadSHA, r.HeadSHA).Count(&count).Error
	return count == 0, err
}

func (r *FactoryCodeReview) SaveReport(tx *gorm.DB) error {
	return tx.Model(r).Updates(map[string]any{"report": r.Report, "fix_requested": r.FixRequested, "fix_run_id": r.FixRunID}).Error
}

// A feedback run may fail before it creates an activity. Bind it by the
// trusted run ID recorded when the producer enqueued the batch.
func FinishCodeReviewFix(tx *gorm.DB, run *CanvasRun, runnerNode string) (*FactoryCodeReview, error) {
	var review FactoryCodeReview
	err := tx.Where("fix_run_id = ? AND fix_sha IS NULL", run.ID).Take(&review).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sha string
	err = tx.Model(&CanvasEvent{}).Select("COALESCE(data->'data'->'result'->>'fixSha', '')").
		Where("run_id = ? AND node_id = ? AND channel = ?", run.ID, runnerNode, "passed").
		Order("created_at DESC").Limit(1).Scan(&sha).Error
	if err != nil {
		return nil, err
	}
	review.FixSHA = &sha
	return &review, tx.Model(&review).Update("fix_sha", sha).Error
}

func ReviewFeedbackTrigger(tx *gorm.DB, workspace, source uuid.UUID, trigger string) (*CanvasNode, error) {
	var candidates []CanvasSubscription
	err := tx.Model(&CanvasSubscription{}).Joins("JOIN factory_pr_feedback_handlers h ON h.canvas_id = canvas_subscriptions.target_canvas_id").
		Where("source_canvas_id = ? AND target_node_id = ? AND h.factory_id = ? AND h.source = ?", source, trigger, workspace, FactoryPRFeedbackHandlerSourcePullRequestDiscussion).
		Limit(2).Find(&candidates).Error
	if err != nil || len(candidates) != 1 {
		return nil, err
	}
	node, err := FindCanvasNode(tx, candidates[0].TargetCanvasID, trigger)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	config := node.Configuration.Data()
	if node.State == CanvasNodeStateError || node.ComponentName() != "onBroadcast" || config["app"] != source.String() || config["enabled"] == false {
		return nil, nil
	}
	return node, nil
}
