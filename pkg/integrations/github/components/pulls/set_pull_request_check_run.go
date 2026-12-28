package pulls

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

// SetPullRequestCheckRun uses the ordered status lifecycle with Checks API delivery.
type SetPullRequestCheckRun struct{ SetPullRequestCheck }

const CodeReviewCheckName = "SuperPlane / Code review"
const FeedbackCheckName = "SuperPlane / Addressing comments"

func (c reviewCheckConfiguration) followsRunnerStep() bool {
	return (c.Context == FeedbackCheckName || c.Context == CodeReviewCheckName) && c.FollowStep != ""
}

type checkRunActivationConfiguration struct {
	Enabled          *bool  `mapstructure:"enabled"`
	ActivationNodeID string `mapstructure:"activationNodeId"`
}

func (*SetPullRequestCheckRun) Name() string  { return "github.setPullRequestCheckRun" }
func (*SetPullRequestCheckRun) Label() string { return "Set Pull Request Check Run" }
func (*SetPullRequestCheckRun) Description() string {
	return "Publish a running check for a pull request assessment"
}
func (*SetPullRequestCheckRun) Configuration() []configuration.Field {
	fields := (&SetPullRequestCheck{}).Configuration()
	for i := range fields {
		if fields[i].Name == "assessedSha" {
			fields[i].Required = false
			fields[i].Description = "The commit to check. The managed pull request check uses the current PR head when this field is empty."
		}
	}
	return append(fields,
		configuration.Field{Name: "followStep", Label: "Runner step ID", Type: configuration.FieldTypeString, Description: "Managed PR discussion or code review step to monitor for this attempt."},
		configuration.Field{Name: "enabled", Label: "Enabled", Type: configuration.FieldTypeBool, Default: true, Description: "Disabling this node releases its managed checks."},
		configuration.Field{Name: "activationNodeId", Label: "Activation node ID", Type: configuration.FieldTypeString, Description: "Optional node whose enabled state and activation generation govern this check."})
}

func (c *SetPullRequestCheckRun) Setup(ctx core.SetupContext) error {
	var config checkRunActivationConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return err
	}
	if config.ActivationNodeID != "" && config.ActivationNodeID != ctx.NodeID {
		return nil
	}
	if config.Enabled != nil && !*config.Enabled {
		return (&SetPullRequestReviewCheck{}).Cleanup(ctx)
	}
	return c.SetPullRequestCheck.Setup(ctx)
}

func (*SetPullRequestCheckRun) Documentation() string {
	return `Publish a GitHub check run for an assessed pull request commit. Use the same configuration as Set Pull Request Check.

Pending shows a running check. Success completes the check successfully. Failure and error complete the check as failed. The output includes the reason and result URL.

The same attempt updates one check run. A stable external ID recovers interrupted creation. New attempts retire running checks, including retries on the same commit. Results stay on the assessed commit.

Cancellation, removal, a closed or changed pull request, and completion without a final result fail the running check. Delivery uses the existing durable retries and ordering.

Enabled defaults to true. Bind Activation Node ID to the starting check node to apply its admitted and live activation generation. Disabling that node releases its outstanding checks. Increase the generation when enabling it again so old callbacks cannot reopen them.

The GitHub App needs Checks write and Pull requests read permissions. Existing installations must accept the permission update. This component does not change branch rules.

In a GitHub factory, set with.pr_feedback.publish_check to true on @superplane/pr-discussion to show SuperPlane / Addressing comments. The check links to the feedback run. If the GitHub App lacks permission, the feedback run can continue.`
}
func (*SetPullRequestCheckRun) Execute(ctx core.ExecutionContext) error {
	config, err := decodePullRequestCheck(ctx.Configuration)
	if err != nil {
		return err
	}
	if config.Phase != "" || !slices.Contains([]string{"pending", "success", "failure", "error"}, config.State) {
		return fmt.Errorf("state must be pending, success, failure, or error")
	}
	config.CheckRun = true
	if config.Enabled != nil && !*config.Enabled {
		return emitReviewCheck(ctx.ExecutionState, "skipped", nil, nil)
	}
	if config.followsRunnerStep() {
		if config.State != "pending" || config.ActivationNodeID != "" || config.SourceRunID != "" || config.AttemptRootEventID != "" || config.FollowStep == ctx.NodeID {
			return fmt.Errorf("invalid managed pull request check configuration")
		}
		return startFeedbackCheck(ctx, config)
	}
	if config.ActivationNodeID != "" {
		if ctx.Publications == nil {
			return fmt.Errorf("publication context is required")
		}
		order, err := ctx.Publications.ResolveOrder(uuid.Nil, uuid.Nil)
		if err != nil {
			return err
		}
		generation, eligible, err := reviewCheckActivation(ctx.Publications, uuid.MustParse(ctx.WorkflowID), config.ActivationNodeID, order.AttemptRootEventID)
		if err != nil {
			return err
		}
		if !eligible {
			return emitReviewCheck(ctx.ExecutionState, "skipped", nil, nil)
		}
		config.ActivationGeneration = generation
	}
	return executePullRequestCheck(ctx, config)
}

func startFeedbackCheck(ctx core.ExecutionContext, config reviewCheckConfiguration) error {
	if ctx.Publications == nil {
		return fmt.Errorf("publication context is required")
	}
	client, err := common.NewClient(ctx.Integration, ctx.HTTP)
	if err != nil {
		return skipFeedbackCheck(ctx, "Could not connect to GitHub. Check the GitHub integration.", err)
	}
	config.Repository = client.RepositoryFullName(config.Repository)
	order, err := ctx.Publications.ResolveOrder(uuid.Nil, uuid.Nil)
	if err != nil {
		return err
	}
	previous, err := ctx.Publications.Get(config.key())
	if err != nil {
		return err
	}
	if previous != nil {
		switch order.Compare(previous.Order) {
		case -1:
			return emitReviewCheck(ctx.ExecutionState, "superseded", nil, &reviewCheckState{Configuration: config})
		case 0:
			// Retry the saved head and outcome, even if GitHub now reports another head.
			state, err := decodeReviewCheckState(previous.Payload)
			if err != nil {
				return err
			}
			return executePullRequestCheck(ctx, state.Configuration)
		}
	}
	requestCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.VerifyCheckRunPermissions(requestCtx); err != nil {
		// Leave temporary token failures to the durable check publisher.
		if config.Context == CodeReviewCheckName && config.AssessedSHA != "" &&
			!errors.Is(err, common.ErrCheckRunPermissions) && !errors.Is(err, common.ErrCheckRunAppRequired) {
			return executePullRequestCheck(ctx, config)
		}
		return skipFeedbackCheck(ctx, "Could not publish the pull request check. Give the GitHub App Checks write and Pull requests read permissions, then accept the update in GitHub installation settings.", err)
	}
	if config.AssessedSHA == "" {
		number, _ := parsePullNumber(config.PullNumber)
		pr, _, err := client.GetPullRequest(requestCtx, config.Repository, number)
		if err != nil || pr.GetHead().GetSHA() == "" {
			return skipFeedbackCheck(ctx, "Could not read the pull request head. Check the GitHub integration's repository access.", err)
		}
		config.AssessedSHA = pr.GetHead().GetSHA()
	}
	return executePullRequestCheck(ctx, config)
}

func skipFeedbackCheck(ctx core.ExecutionContext, message string, err error) error {
	if ctx.Logger != nil {
		ctx.Logger.WithError(err).Warn(message)
	}
	return ctx.ExecutionState.Emit("default", "github.pullRequestCheck", []any{map[string]any{"status": "skipped", "message": message}})
}
