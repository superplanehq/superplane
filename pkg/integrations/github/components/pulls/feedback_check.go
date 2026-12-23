package pulls

import (
	"context"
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
		return finishFeedbackCheck(state, "error", "The pull request closed during this attempt.")
	}
	head := pr.GetHead().GetSHA()
	if step.Result == "" {
		if head != config.AssessedSHA || headChanged {
			// Retire the spinner now. The runner can still confirm that this attempt pushed the new head.
			state.State, state.Description = "error", feedbackHeadChanged
		}
		return true, nil
	}

	result, _ := data["result"].(map[string]any)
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
