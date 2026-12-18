package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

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

func (n *CanvasNode) ReportsCodeReviews() bool {
	template, _ := n.Metadata.Data()[FactoryAppTemplateMetadataKey].(map[string]any)
	return template["reportsReviews"] == true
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
	active, err := p.CodeReviewActive(tx)
	if err != nil || active {
		return nil, err
	}
	review = FactoryCodeReview{RunID: runID, PullRequestID: p.ID, HeadSHA: head}
	return &review, tx.Create(&review).Error
}

func (p *FactoryPullRequest) CodeReviewActive(tx *gorm.DB) (bool, error) {
	var active int64
	err := tx.Model(&FactoryCodeReview{}).
		Joins("JOIN workflow_runs r ON r.id = factory_code_reviews.run_id").
		Joins("LEFT JOIN workflow_runs fix ON fix.id = factory_code_reviews.fix_run_id").
		Where("pull_request_id = ? AND (r.state <> ? OR fix.state <> ?)",
			p.ID, CanvasRunStateFinished, CanvasRunStateFinished).Count(&active).Error
	return active > 0, err
}

// AdmitCodeReview serializes automatic review starts with runner reservations.
// Busy PRs retain a durable startup request instead of starting a waiting run.
func (n *CanvasNode) AdmitCodeReview(tx *gorm.DB, event *CanvasEvent, key string, prID uuid.UUID, deferred PullRequestChecksStartRequest) (bool, error) {
	var created bool
	err := tx.Transaction(func(tx *gorm.DB) error {
		pr := FactoryPullRequest{ID: prID}
		if err := pr.LockForUpdate(tx); err != nil {
			return err
		}
		if pr.State != FactoryPullRequestStateOpen {
			return nil
		}
		active, err := pr.CodeReviewActive(tx)
		if err != nil {
			return err
		}
		if active {
			return pr.deferCodeReview(tx, n.WorkflowID, n.NodeID, deferred)
		}
		created, err = n.CreateDeduplicatedRootEvent(tx, event, key)
		if err != nil || !created {
			return err
		}
		_, err = pr.ReserveCodeReview(tx, event.RunID, deferred.ReviewHead, true)
		return err
	})
	return created, err
}

func (p *FactoryPullRequest) deferCodeReview(tx *gorm.DB, workflowID uuid.UUID, nodeID string, spec PullRequestChecksStartRequest) error {
	spec.OrganizationID, spec.FactoryID, spec.PullRequestID = p.OrganizationID.String(), p.FactoryID.String(), p.ID.String()
	var count int64
	err := tx.Model(&CanvasNodeRequest{}).Where("workflow_id = ? AND node_id = ? AND type = ? AND state = ?", workflowID, nodeID, NodeRequestTypePullRequestChecksStart, NodeExecutionRequestStatePending).
		Where("spec->'pull_request_checks_start'->>'reconcile_review_run_id' IS NULL").
		Where("spec->'pull_request_checks_start'->>'pull_request_id' = ? AND spec->'pull_request_checks_start'->>'review_head' = ?", spec.PullRequestID, spec.ReviewHead).Count(&count).Error
	if err != nil || count > 0 {
		return err
	}
	return createCodeReviewRequest(tx, workflowID, nodeID, spec)
}

func createCodeReviewRequest(tx *gorm.DB, workflowID uuid.UUID, nodeID string, spec PullRequestChecksStartRequest) error {
	now := time.Now()
	return tx.Create(&CanvasNodeRequest{
		ID: uuid.New(), WorkflowID: workflowID, NodeID: nodeID,
		Type: NodeRequestTypePullRequestChecksStart, State: NodeExecutionRequestStatePending,
		Spec:  datatypes.NewJSONType(NodeExecutionRequestSpec{PullRequestChecksStart: &spec}),
		RunAt: now, CreatedAt: now, UpdatedAt: now,
	}).Error
}

func (r *FactoryCodeReview) CanRequestFix(tx *gorm.DB) (bool, error) {
	var count int64
	err := tx.Model(&FactoryCodeReview{}).Where("pull_request_id = ? AND fix_requested AND (head_sha = ? OR fix_sha = ?)", r.PullRequestID, r.HeadSHA, r.HeadSHA).Count(&count).Error
	return count == 0, err
}

func (r *FactoryCodeReview) SaveReport(tx *gorm.DB) error {
	return tx.Model(r).Updates(map[string]any{"report": r.Report, "fix_requested": r.FixRequested, "fix_run_id": r.FixRunID}).Error
}

func IsCodeReviewFixRun(tx *gorm.DB, runID uuid.UUID) (bool, error) {
	var count int64
	err := tx.Model(&FactoryCodeReview{}).Where("fix_run_id = ?", runID).Count(&count).Error
	return count != 0, err
}

// A feedback run may fail before it creates an activity. Bind it by the
// trusted run ID recorded when the producer enqueued the batch.
func FindUnfinishedCodeReviewFix(tx *gorm.DB, runID uuid.UUID) (*FactoryCodeReview, error) {
	var review FactoryCodeReview
	err := tx.Where("fix_run_id = ? AND fix_sha IS NULL", runID).Take(&review).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &review, err
}

// The preparation node's result commits before the publisher can start.
func (r *FactoryCodeReview) FixResultSHA(tx *gorm.DB, node string) (string, error) {
	var sha string
	err := tx.Model(&CanvasEvent{}).Select("COALESCE(data->'data'->'result'->>'fixSha', '')").
		Where("run_id = ? AND node_id = ? AND channel = ?", r.FixRunID, node, "passed").
		Order("created_at DESC").Limit(1).Scan(&sha).Error
	return sha, err
}

func (r *FactoryCodeReview) FinishFix(tx *gorm.DB, sha string) error {
	return tx.Model(r).Update("fix_sha", sha).Error
}

func FindCodeReview(tx *gorm.DB, runID, pullRequestID uuid.UUID) (*FactoryCodeReview, error) {
	var review FactoryCodeReview
	err := tx.Where("run_id = ? AND pull_request_id = ?", runID, pullRequestID).Take(&review).Error
	return &review, err
}

func (r *FactoryCodeReview) EnqueueFixReconciliation(tx *gorm.DB, source *CanvasRun, pr *FactoryPullRequest, candidate string) error {
	return createCodeReviewRequest(tx, source.WorkflowID, source.NodeID, PullRequestChecksStartRequest{
		OrganizationID: pr.OrganizationID.String(), FactoryID: pr.FactoryID.String(), PullRequestID: pr.ID.String(),
		ReviewHead: candidate, ReconcileReviewRunID: &r.RunID,
	})
}

func (r *FactoryCodeReview) EnqueueFinalReview(tx *gorm.DB, source *CanvasRun, pr *FactoryPullRequest, head string) error {
	return pr.deferCodeReview(tx, source.WorkflowID, source.NodeID, PullRequestChecksStartRequest{ReviewHead: head, ReviewAction: "synchronize"})
}

func WakeDeferredCodeReviews(tx *gorm.DB, runID uuid.UUID) error {
	prs := tx.Model(&FactoryCodeReview{}).Select("pull_request_id::text").Where("run_id = ? OR fix_run_id = ?", runID, runID)
	now := time.Now()
	return tx.Model(&CanvasNodeRequest{}).
		Where("type = ? AND state = ? AND run_at > ?", NodeRequestTypePullRequestChecksStart, NodeExecutionRequestStatePending, now).
		Where("spec->'pull_request_checks_start'->>'reconcile_review_run_id' IS NULL").
		Where("spec->'pull_request_checks_start'->>'review_head' IS NOT NULL AND spec->'pull_request_checks_start'->>'pull_request_id' IN (?)", prs).
		Update("run_at", now).Error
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
