package public

import (
	"context"
	"errors"
	"strings"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/factories/mergeconfidence"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// mergeConfidenceCompletedEvent is the broadcast type that Review request reads.
const mergeConfidenceCompletedEvent = "merge-confidence.completed"

type runnerPublishMergeConfidenceRequest struct {
	runnerLinkedPullRequest
	ReviewedCommit string                                `json:"reviewed_commit"`
	Checks         []runnerPublishedMergeConfidenceCheck `json:"checks"`
}

type runnerPublishedMergeConfidenceCheck struct {
	ID       string  `json:"id"`
	Label    string  `json:"label"`
	Score    float64 `json:"score"`
	MaxScore float64 `json:"max_score"`
	Level    string  `json:"level"`
	Summary  string  `json:"summary"`
}

// publishRunnerMergeConfidence broadcasts the same completion event as the
// built-in Merge confidence app. The pull request fields come from the
// resolved pull request, so a script cannot name another pull request.
func (s *Server) publishRunnerMergeConfidence(ctx context.Context, task *taskOwnerTarget, target *factoryactions.AutomationPullRequest, input runnerPublishMergeConfidenceRequest) (any, error) {
	if task.nodeID == "" {
		return nil, errors.New("runner node is missing")
	}
	publication := models.MergeConfidencePublication{RunID: task.canvasRunID, PullRequestID: target.PullRequest.ID}
	err := publication.PublishOnce(database.DB(ctx), func(tx *gorm.DB, receipt *models.MergeConfidencePublication) error {
		return s.queueRunnerMergeConfidence(ctx, tx, task, target, input, receipt)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": "published", "report_id": publication.RunID.String(), "overall_score": publication.OverallScore, "overall_level": publication.OverallLevel}, nil
}

func (s *Server) queueRunnerMergeConfidence(ctx context.Context, tx *gorm.DB, task *taskOwnerTarget, target *factoryactions.AutomationPullRequest, input runnerPublishMergeConfidenceRequest, receipt *models.MergeConfidencePublication) error {
	reviewedCommit := strings.ToLower(strings.TrimSpace(input.ReviewedCommit))
	report, err := mergeconfidence.PublishedReport(reviewedCommit, publishedChecks(input.Checks))
	if err != nil {
		return runnerPullRequestInputError(err.Error())
	}

	pullRequest, _, err := target.Client.GetPullRequest(ctx, target.PullRequest.Repository, int(target.PullRequest.Number))
	if err != nil {
		return err
	}
	if pullRequest.GetState() != "open" {
		return &factoryactions.AutomationPullRequestConflict{Message: "The pull request is not open."}
	}
	if pullRequest.GetHead().GetSHA() != reviewedCommit {
		return &factoryactions.AutomationPullRequestConflict{Message: "The pull request head moved. Review the current head before you publish."}
	}

	report.PullRequestID = target.PullRequest.ID.String()
	report.Repository = target.PullRequest.Repository
	report.PullNumber = target.PullRequest.Number
	report.TaskURL = runnerTaskURL(s.BaseURL, task.factory, task.order.Number)
	payload := map[string]any{
		"type":            mergeConfidenceCompletedEvent,
		"reportId":        task.canvasRunID.String(),
		"pullRequestId":   report.PullRequestID,
		"repository":      report.Repository,
		"pullNumber":      report.PullNumber,
		"reviewedCommit":  report.ReviewedCommit,
		"mergeConfidence": report,
	}
	receipt.OverallScore = *report.OverallScore
	receipt.OverallLevel = report.OverallLevel
	return models.CreateAppMessage(tx, task.canvasID, task.nodeID, payload, task.canvasRunID)
}

func publishedChecks(checks []runnerPublishedMergeConfidenceCheck) []mergeconfidence.PublishedCheck {
	published := make([]mergeconfidence.PublishedCheck, 0, len(checks))
	for _, check := range checks {
		published = append(published, mergeconfidence.PublishedCheck{
			ID: check.ID, Label: check.Label, Score: check.Score, MaxScore: check.MaxScore, Level: check.Level, Summary: check.Summary,
		})
	}
	return published
}
