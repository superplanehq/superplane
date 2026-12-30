package pulls

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

const feedbackHeadChanged = "The pull request head changed during this attempt."

func evaluateFeedbackCheck(client *common.Client, store core.PublicationStore, record *core.OrderedPublication, state *reviewCheckState) (bool, error) {
	config := state.Configuration
	headChanged := state.SHA == config.AssessedSHA && state.Description == feedbackHeadChanged
	state.SHA, state.State, state.Description = config.AssessedSHA, config.State, config.Reason
	if config.State != "pending" {
		return false, nil
	}
	step, err := store.AttemptStepResult(record.Order.AttemptRootEventID, config.FollowStep)
	if err != nil {
		return true, err
	}
	output, _ := step.Output.(map[string]any)
	data, _ := output["data"].(map[string]any)
	if step.Result != "" && (step.Result != core.RunResultPassed || step.Channel != "passed") {
		if config.Context == CodeReviewCheckName {
			if step.Result == core.RunResultCancelled || data["status"] == "canceled" {
				return finishFeedbackCheck(state, "neutral", "The review was cancelled.")
			}
			return finishFeedbackCheck(state, "error", "Code review incomplete. Check the run and retry the review.")
		}
		reason := "SuperPlane could not complete the feedback run."
		status, _ := data["status"].(string)
		failure, _ := data["error"].(string)
		if step.Result == core.RunResultCancelled || status == "canceled" {
			reason = "The feedback run was cancelled."
		} else if strings.Contains(strings.ToLower(step.Message), "timed out") || failure == "execution timed out" {
			reason = "The feedback run timed out."
		}
		return finishFeedbackCheck(state, "error", reason)
	}

	number, _ := parsePullNumber(config.PullNumber)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pr, _, err := client.GetPullRequest(ctx, config.Repository, number)
	if err != nil {
		return true, err
	}
	if pr.GetState() != "open" || pr.GetMerged() {
		return finishFeedbackCheck(state, "neutral", "The pull request closed during this attempt.")
	}
	head := pr.GetHead().GetSHA()
	if step.Result == "" {
		if head != config.AssessedSHA || headChanged {
			// Retire the spinner now. The runner can still confirm that this attempt pushed the new head.
			state.State, state.Description = "neutral", feedbackHeadChanged
		}
		return true, nil
	}

	result, _ := data["result"].(map[string]any)
	if config.Context == CodeReviewCheckName {
		if headChanged || head != config.AssessedSHA {
			return finishFeedbackCheck(state, "neutral", feedbackHeadChanged)
		}
		report, _ := result["codeReview"].(map[string]any)
		if pr.GetDraft() {
			return finishFeedbackCheck(state, "neutral", "The pull request is now a draft.")
		}
		if report != nil && report["target"] != pr.GetBase().GetSHA() {
			return finishFeedbackCheck(state, "neutral", "The pull request base changed. Run the review again.")
		}
		return finishCodeReviewCheck(state, report)
	}
	started, _ := result["feedbackStart"].(string)
	finished, _ := result["feedbackHead"].(string)
	if started == "" || finished == "" {
		return finishFeedbackCheck(state, "error", "The feedback runner did not report its result.")
	}
	if started != config.AssessedSHA || finished != head {
		return finishFeedbackCheck(state, "error", feedbackHeadChanged)
	}
	if head == config.AssessedSHA {
		return finishFeedbackCheck(state, "success", "The feedback run completed. No code changes were needed.")
	}
	return finishFeedbackCheck(state, "success", "SuperPlane addressed the pull request comments and pushed changes.")
}

func finishFeedbackCheck(state *reviewCheckState, outcome, reason string) (bool, error) {
	state.State, state.Description = outcome, reason
	state.Configuration.State, state.Configuration.Reason = outcome, reason
	return false, nil
}

// A successful runner exit alone cannot certify a clean review.
func finishCodeReviewCheck(state *reviewCheckState, report map[string]any) (bool, error) {
	incomplete := "Code review incomplete. Run the review again."
	if report["head"] != state.Configuration.AssessedSHA {
		return finishFeedbackCheck(state, "error", incomplete)
	}
	counts := map[string]int{}
	for _, key := range []string{"p0", "p1", "p2", "p3", "unplaced"} {
		value := report[key]
		if _, text := value.(string); text {
			return finishFeedbackCheck(state, "error", incomplete)
		}
		n, ok := int64FromJSON(value)
		if f, isFloat := value.(float64); isFloat && f != float64(n) {
			return finishFeedbackCheck(state, "error", incomplete)
		}
		if !ok || n < 0 || n > math.MaxInt32 {
			return finishFeedbackCheck(state, "error", incomplete)
		}
		counts[key] = int(n)
	}
	if counts["unplaced"] > 0 {
		return finishFeedbackCheck(state, "neutral", fmt.Sprintf("🟠 Verified findings · %d without inline comments · See the run log", counts["unplaced"]))
	}
	if counts["p0"]+counts["p1"]+counts["p2"]+counts["p3"] == 0 {
		return finishFeedbackCheck(state, "success", "No verified defects.")
	}
	summary := fmt.Sprintf("Verified defects · P0: %d · P1: %d · P2: %d", counts["p0"], counts["p1"], counts["p2"])
	if counts["p3"] > 0 {
		summary += fmt.Sprintf(" · P3: %d", counts["p3"])
	}
	if report["newFindings"] == false {
		return finishFeedbackCheck(state, "success", "No new findings · "+summary)
	}
	return finishFeedbackCheck(state, "neutral", "🟠 "+summary)
}
