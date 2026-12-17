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
	accepted, err := publication.LoadAccepted(database.DB(ctx))
	if err != nil {
		return nil, err
	}
	if accepted {
		return acceptedMergeConfidence(publication, input)
	}
	report, err := s.verifiedMergeConfidenceReport(ctx, task, target, input)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"type":            mergeConfidenceCompletedEvent,
		"reportId":        task.canvasRunID.String(),
		"pullRequestId":   report.PullRequestID,
		"repository":      report.Repository,
		"pullNumber":      report.PullNumber,
		"reviewedCommit":  report.ReviewedCommit,
		"mergeConfidence": report,
	}
	// GitHub calls stay outside the transaction, which holds a lock.
	err = publication.PublishOnce(database.DB(ctx), func(tx *gorm.DB, receipt *models.MergeConfidencePublication) error {
		receipt.ReviewedCommit = report.ReviewedCommit
		receipt.OverallScore = *report.OverallScore
		receipt.OverallLevel = report.OverallLevel
		return models.CreateAppMessage(tx, task.canvasID, task.nodeID, payload, task.canvasRunID)
	})
	if err != nil {
		return nil, err
	}
	return acceptedMergeConfidence(publication, input)
}

// acceptedMergeConfidence replays the first result only for the commit it
// reviewed. A run cannot publish a second commit for the same pull request.
func acceptedMergeConfidence(publication models.MergeConfidencePublication, input runnerPublishMergeConfidenceRequest) (map[string]any, error) {
	if publication.ReviewedCommit != normalizedReviewedCommit(input) {
		return nil, &factoryactions.AutomationPullRequestConflict{Message: "This run already published merge confidence for another commit."}
	}
	return map[string]any{"status": "published", "report_id": publication.RunID.String(), "overall_score": publication.OverallScore, "overall_level": publication.OverallLevel}, nil
}

func normalizedReviewedCommit(input runnerPublishMergeConfidenceRequest) string {
	return strings.ToLower(strings.TrimSpace(input.ReviewedCommit))
}

func (s *Server) verifiedMergeConfidenceReport(ctx context.Context, task *taskOwnerTarget, target *factoryactions.AutomationPullRequest, input runnerPublishMergeConfidenceRequest) (mergeconfidence.ReportData, error) {
	reviewedCommit := normalizedReviewedCommit(input)
	report, err := mergeconfidence.PublishedReport(reviewedCommit, publishedChecks(input.Checks))
	if err != nil {
		return report, runnerPullRequestInputError(err.Error())
	}
	pullRequest, _, err := target.Client.GetPullRequest(ctx, target.PullRequest.Repository, int(target.PullRequest.Number))
	if err != nil {
		return report, err
	}
	if pullRequest.GetState() != "open" {
		return report, &factoryactions.AutomationPullRequestConflict{Message: "The pull request is not open."}
	}
	if pullRequest.GetHead().GetSHA() != reviewedCommit {
		return report, &factoryactions.AutomationPullRequestConflict{Message: "The pull request head moved. Review the current head before you publish."}
	}
	report.PullRequestID = target.PullRequest.ID.String()
	report.Repository = target.PullRequest.Repository
	report.PullNumber = target.PullRequest.Number
	report.TaskURL = runnerTaskURL(s.BaseURL, task.factory, task.order.Number)
	return report, nil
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
