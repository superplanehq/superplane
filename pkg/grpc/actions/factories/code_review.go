package factories

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	factorycomp "github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/factories/mergeconfidence"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

type ReviewFinding struct {
	Severity string `json:"severity"`
	Category string `json:"category"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Body     string `json:"body"`
}

type CodeReviewInput struct {
	Phase    string          `json:"phase"`
	Head     string          `json:"expected_head_sha"`
	Findings []ReviewFinding `json:"findings"`
}

func (input CodeReviewInput) validate() error {
	if input.Head == "" || (input.Phase != "begin" && input.Phase != "complete") || (input.Phase == "complete") != (input.Findings != nil) {
		return invalidTaskPullRequest("Specify a head and a review phase. Include findings only for a complete review.")
	}
	if encoded, err := json.Marshal(input.Findings); err != nil || len(encoded) > 96*1024 {
		return invalidTaskPullRequest("Keep the review findings under 96 KiB.")
	}
	for _, f := range input.Findings {
		if (f.Severity != "critical" && f.Severity != "high") ||
			(f.Category != "bug" && f.Category != "performance" && f.Category != "security") ||
			f.Line < 0 || strings.TrimSpace(f.Body) == "" || strings.TrimSpace(f.Path) == "" {
			return invalidTaskPullRequest("Provide a high or critical finding with a category, file, line and explanation.")
		}
	}
	return nil
}

// ReportReview takes identity from the active task run and GitHub. The caller
// supplies findings, never a score, a destination or an authorization to push.
func (target *AutomationPullRequest) ReportReview(ctx context.Context, workspace *models.Factory, order *models.FactoryWorkOrder, runID uuid.UUID, input CodeReviewInput) (string, error) {
	if err := input.validate(); err != nil {
		return "", err
	}
	pr := target.PullRequest
	live, _, err := target.Client.GetPullRequest(ctx, pr.Repository, int(pr.Number))
	if err != nil {
		return "", err
	}
	if live.GetState() != "open" || live.GetDraft() || live.GetHead().GetSHA() != input.Head {
		return "stale", nil
	}
	canFix := len(input.Findings) > 0 && live.GetHead().GetRef() != "" && strings.EqualFold(live.GetHead().GetRepo().GetFullName(), pr.Repository)
	status := "ready"
	var emitted []models.CanvasEvent
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		run, err := models.FindUnscopedCanvasRun(tx, runID)
		if err != nil {
			return err
		}
		canvas, err := models.FindCanvasInTransaction(tx, workspace.OrganizationID, run.WorkflowID)
		if err != nil {
			return err
		}
		if canvas.FactoryID == nil || *canvas.FactoryID != workspace.ID ||
			canvas.ColumnKey == nil || *canvas.ColumnKey != models.CanvasColumnKeyVerify ||
			canvas.LiveVersionID == nil || *canvas.LiveVersionID != run.VersionID || run.State != models.CanvasRunStateStarted {
			return invalidTaskPullRequest("Use an active review run in Verify.")
		}
		root, err := run.RootEvent(tx)
		if err != nil {
			return err
		}
		if expected := mergeconfidence.ReviewedCommit(root); expected != "" && expected != input.Head {
			status = "stale"
			return nil
		}
		if err := order.LockForUpdate(tx); err != nil {
			return err
		}
		if err := pr.LockForUpdate(tx); err != nil {
			return err
		}
		if pr.WorkOrderID != order.ID || pr.State != models.FactoryPullRequestStateOpen {
			status = "stale"
			return nil
		}
		review, err := pr.ReserveCodeReview(tx, run.ID, input.Head, input.Phase == "begin")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return invalidTaskPullRequest("Reserve this revision before you submit a review.")
		}
		if err != nil {
			return err
		}
		if review == nil {
			status = "busy"
			return nil
		}
		if len(review.Report) > 0 {
			status = "reported"
			return nil
		}
		if input.Phase == "begin" {
			return nil
		}
		report, err := saveReviewChecks(tx, workspace, order, pr, canvas, run, input)
		if err != nil {
			return err
		}
		review.Report, err = json.Marshal(report)
		if err != nil {
			return err
		}
		if canFix && automaticReviewFixAllowed(root) {
			emitted, err = queueReviewFix(tx, workspace, canvas, review, report, live.GetHead().GetRef(), input.Findings)
			if err != nil {
				return err
			}
		}
		if err := review.SaveReport(tx); err != nil {
			return err
		}
		status = "reported"
		if review.FixRequested {
			return nil
		}
		return broadcastCodeReview(tx, run, report)
	})
	if err != nil {
		return "", err
	}
	for i := range emitted {
		if err := messages.PublishCanvasEventCreatedMessage(&emitted[i]); err != nil {
			log.WithError(err).Warn("Failed to notify the review feedback worker")
		}
	}
	if input.Phase == "complete" && status == "reported" {
		if err := messages.PublishFactoryWorkOrderUpdated(workspace.ID.String(), order.ID.String(), factoryevents.EventTypeOrderCheckReported); err != nil {
			log.WithError(err).Warn("Failed to notify the task of review checks")
		}
	}
	return status, nil
}

func automaticReviewFixAllowed(root *models.CanvasEvent) bool {
	envelope, _ := root.Data.Data().(map[string]any)
	if envelope["type"] != "github.pullRequest" {
		return false
	}
	data, _ := models.RootEventSourcePayload(envelope).(map[string]any)
	sender, _ := data["sender"].(map[string]any)
	// Only an initial review or a human push starts a fix pass. A push webhook
	// can arrive before the feedback runner has recorded its resulting SHA.
	return data["action"] == "opened" || data["action"] == "ready_for_review" || (data["action"] == "synchronize" && sender["type"] == "User")
}

func saveReviewChecks(tx *gorm.DB, workspace *models.Factory, order *models.FactoryWorkOrder, pr *models.FactoryPullRequest, canvas *models.Canvas, run *models.CanvasRun, input CodeReviewInput) (mergeconfidence.ReportData, error) {
	enabled := []string{"correctness", "security", "performance"}
	ref := &factoryevents.AutomationRef{AppID: canvas.ID, AppName: canvas.Name, NodeID: run.NodeID}
	for _, area := range enabled {
		score, summary := 5.0, "No open high or critical findings."
		for _, finding := range input.Findings {
			category := finding.Category
			if category == "bug" {
				category = "correctness"
			}
			if category != area {
				continue
			}
			value := 2.0
			if finding.Severity == "critical" {
				value = 1
			}
			if value < score {
				score = value
				summary = fmt.Sprintf("%.100s:%d %.140s", finding.Path, finding.Line, finding.Body)
			}
		}
		if _, err := factorycomp.ReportMergeConfidenceCheck(tx, order, run.ID, ref, pr.Repository, area, score, summary, enabled, nil); err != nil {
			return mergeconfidence.ReportData{}, err
		}
	}
	checks, err := order.ChecksForRun(tx, run.ID)
	if err != nil {
		return mergeconfidence.ReportData{}, err
	}
	report := (mergeconfidence.Assessment{
		Enabled: enabled, Checks: checks, Passed: true,
		ReviewedCommit: input.Head, TaskURL: mergeconfidence.TaskURL(workspace, order),
	}).ReportData()
	report.PullRequestID, report.Repository, report.PullNumber = pr.ID.String(), pr.Repository, pr.Number
	if !report.Complete {
		return report, fmt.Errorf("missing code review checks for run %s", run.ID)
	}
	return report, nil
}

func queueReviewFix(tx *gorm.DB, workspace *models.Factory, canvas *models.Canvas, review *models.FactoryCodeReview, report mergeconfidence.ReportData, branch string, findings []ReviewFinding) ([]models.CanvasEvent, error) {
	allowed, err := review.CanRequestFix(tx)
	if err != nil || !allowed {
		return nil, err
	}
	trigger, err := models.ReviewFeedbackTrigger(tx, workspace.ID, canvas.ID, codeReviewTrigger)
	if err != nil || trigger == nil {
		return nil, err
	}
	version, err := models.FindLiveCanvasVersionInTransaction(tx, trigger.WorkflowID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fixer := findIntakeNode(version.Nodes, CodeReviewRunner)
	if fixer == nil || unsupportedReviewFixCredentials(fixer.ComponentName(), fixer.Configuration) {
		return nil, nil
	}
	payload := map[string]any{
		"type": "code-review.fix-requested", "pullRequestId": report.PullRequestID,
		"repository": report.Repository, "pullNumber": report.PullNumber,
		"reviewedCommit": review.HeadSHA, "branch": branch, "findings": findings,
	}
	// Enqueue the single selected consumer in this transaction so its run ID
	// is durable even if it fails before acquiring exclusive PR access.
	var events []models.CanvasEvent
	producer := contexts.NewEventContext(tx, trigger, nil, func(created []models.CanvasEvent) { events = created }).WithSourceRun(&review.RunID)
	err = producer.EmitDeduplicated("app.broadcast", map[string]any{
		"app":     map[string]any{"id": canvas.ID.String(), "name": canvas.Name},
		"payload": payload,
	}, "code-review:"+report.PullRequestID+":"+review.HeadSHA)
	if err != nil || len(events) == 0 {
		return nil, err
	}
	review.FixRequested = true
	review.FixRunID = &events[0].RunID
	return events, nil
}

func broadcastCodeReview(tx *gorm.DB, source *models.CanvasRun, report mergeconfidence.ReportData) error {
	return models.CreateAppMessage(tx, source.WorkflowID, source.NodeID, map[string]any{
		"type": "merge-confidence.completed", "reportId": source.ID.String(), "pullRequestId": report.PullRequestID,
		"repository": report.Repository, "pullNumber": report.PullNumber, "reviewedCommit": report.ReviewedCommit, "mergeConfidence": report,
	}, source.ID)
}

// FinishCodeReviewFeedback records the candidate before another review can start.
// A separate request checks GitHub so provider errors cannot block finalization.
func FinishCodeReviewFeedback(tx *gorm.DB, run *models.CanvasRun) error {
	if run.NodeID != codeReviewTrigger {
		return nil
	}
	review, err := models.FindUnfinishedCodeReviewFix(tx, run.ID)
	if err != nil || review == nil {
		return err
	}
	candidate, err := review.FixResultSHA(tx, CodeReviewPrepare)
	if err != nil {
		return err
	}
	pr := models.FactoryPullRequest{ID: review.PullRequestID}
	if err := pr.LockForUpdate(tx); err != nil {
		return err
	}
	if err := review.FinishFix(tx, candidate); err != nil {
		return err
	}
	if pr.State != models.FactoryPullRequestStateOpen {
		return nil
	}
	source, err := models.FindUnscopedCanvasRun(tx, review.RunID)
	if err != nil {
		return err
	}
	if candidate == "" {
		return broadcastStoredCodeReview(tx, source, review)
	}
	return review.EnqueueFixReconciliation(tx, source, &pr, candidate)
}

func reconcileCodeReviewFix(ctx context.Context, db *gorm.DB, deps IntakeDependencies, request *models.CanvasNodeRequest, factory *models.Factory, pr *models.FactoryPullRequest) error {
	spec := request.Spec.Data().PullRequestChecksStart
	revision := pr.CurrentRevisionID
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client, err := newFactoryGitHubAPI(db, deps, factory)
	if err != nil {
		return err
	}
	live, _, err := client.GetPullRequest(ctx, pr.Repository, int(pr.Number))
	if err != nil {
		return err
	}
	if live == nil || (live.GetState() == "open" && live.GetHead().GetSHA() == "") {
		return errFactoryPullRequestMissing
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := pr.LockForUpdate(tx); err != nil {
			return err
		}
		if pr.State != models.FactoryPullRequestStateOpen {
			return request.Complete(tx)
		}
		if !reflect.DeepEqual(revision, pr.CurrentRevisionID) {
			return errors.New("pull request revision changed during review reconciliation")
		}
		if live.GetState() != "open" || live.GetDraft() {
			return request.Complete(tx)
		}
		review, err := models.FindCodeReview(tx, *spec.ReconcileReviewRunID, pr.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return request.Complete(tx)
		}
		if err != nil {
			return err
		}
		source, err := models.FindUnscopedCanvasRun(tx, review.RunID)
		if err != nil {
			return err
		}
		switch live.GetHead().GetSHA() {
		case spec.ReviewHead:
			if err := review.EnqueueFinalReview(tx, source, pr, spec.ReviewHead); err != nil {
				return err
			}
		case review.HeadSHA:
			if err := broadcastStoredCodeReview(tx, source, review); err != nil {
				return err
			}
		}
		return request.Complete(tx)
	})
}

func broadcastStoredCodeReview(tx *gorm.DB, source *models.CanvasRun, review *models.FactoryCodeReview) error {
	var report mergeconfidence.ReportData
	if err := json.Unmarshal(review.Report, &report); err != nil {
		return err
	}
	return broadcastCodeReview(tx, source, report)
}
