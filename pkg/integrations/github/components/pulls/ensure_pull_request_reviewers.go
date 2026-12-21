package pulls

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

type EnsurePullRequestReviewers struct{}

type ensureReviewersConfiguration struct {
	WithdrawalExplanationExecutionID string             `json:"withdrawalExplanationExecutionId,omitempty" mapstructure:"withdrawalExplanationExecutionId"`
	Repository                       string             `json:"repository" mapstructure:"repository"`
	PullNumber                       any                `json:"pullNumber" mapstructure:"pullNumber"`
	Reviewers                        []ReviewerIdentity `json:"reviewers" mapstructure:"reviewers"`
	Managed                          bool               `json:"managed" mapstructure:"managed"`
	ExpectedHeadSHA                  string             `json:"expectedHeadSha" mapstructure:"expectedHeadSha"`
}

type reviewerWithdrawal struct {
	Reviewer    ReviewerIdentity `json:"reviewer"`
	AssessedSHA string           `json:"assessedSha"`
}

type ReviewersOutcome struct {
	Requests       []observedReviewRequest `json:"requests,omitempty"`
	Withdrawals    []reviewerWithdrawal    `json:"withdrawals"`
	ExecutionID    string                  `json:"executionId"`
	Status         string                  `json:"status"`
	Reason         string                  `json:"reason,omitempty"`
	HeadSHA        string                  `json:"headSha"`
	Requested      []ReviewerIdentity      `json:"requested"`
	AlreadyCovered []ReviewerIdentity      `json:"alreadyCovered"`
	Selected       []ReviewerIdentity      `json:"selected"`
	Removed        []ReviewerIdentity      `json:"removed"`
}

type ensureReviewersOutcome = ReviewersOutcome

func (c *EnsurePullRequestReviewers) Name() string  { return "github.ensurePullRequestReviewers" }
func (c *EnsurePullRequestReviewers) Label() string { return "Ensure Pull Request Reviewers" }
func (c *EnsurePullRequestReviewers) Description() string {
	return "Request missing reviews after checking reviewer eligibility and the pull request head"
}
func (c *EnsurePullRequestReviewers) Documentation() string {
	return `Ensure desired human reviewers have a review request or an approval for the current commit. Recheck IDs and repository write access. Closed pull requests and unexpected commits emit a skipped outcome. Provider failures and ineligible identities fail the execution.

By default, add missing requests and preserve all existing requests. Enable managed reconciliation to track requests added by this automation after enablement. Managed execution requires expectedHeadSha. An empty managed selection withdraws its pending requests.

Request replacements before withdrawals. Preserve pre-existing requests, requests owned by other automations, team requests, and submitted reviews. Never infer ownership from old PR descriptions or current requests. Keep suitable reviewers across selections.

Ordered publication state fences superseded runs and records partial writes for retry. Output includes requested, alreadyCovered, selected, and removed identities. The withdrawals ledger preserves confirmed removals and their assessed commits across retries. An uncertain withdrawal that remains requested prevents an empty selection from completing. Supply withdrawalExplanationExecutionId after the managed withdrawal comment succeeds to acknowledge its ledger without changing requests. GitHub reads and mutations are not atomic.`
}
func (c *EnsurePullRequestReviewers) Icon() string  { return "github" }
func (c *EnsurePullRequestReviewers) Color() string { return "gray" }
func (c *EnsurePullRequestReviewers) OutputChannels(any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}
func (c *EnsurePullRequestReviewers) Configuration() []configuration.Field {
	fields := (&ListPullRequestReviewCandidates{}).Configuration()
	return append(fields,
		reviewerConfigurationField(),
		configuration.Field{Name: "managed", Label: "Manage reviewer requests", Type: configuration.FieldTypeBool, Description: "Reconcile requests added by this automation. An empty selection withdraws its pending requests."},
		configuration.Field{Name: "withdrawalExplanationExecutionId", Label: "Withdrawal Explanation Execution ID", Type: configuration.FieldTypeString, Description: "A confirmed managed withdrawal comment in this attempt. Acknowledge its withdrawal ledger without changing requests."},
		configuration.Field{Name: "expectedHeadSha", Label: "Expected Head SHA", Type: configuration.FieldTypeString, Description: "Skip the request if the current head differs from this commit."},
	)
}

func reviewerConfigurationField() configuration.Field {
	return configuration.Field{Name: "reviewers", Label: "Reviewers", Type: configuration.FieldTypeList, Required: true, TypeOptions: &configuration.TypeOptions{List: &configuration.ListTypeOptions{ItemLabel: "Reviewer", ItemDefinition: &configuration.ListItemDefinition{Type: configuration.FieldTypeObject, Schema: []configuration.Field{
		{Name: "id", Label: "GitHub user ID", Type: configuration.FieldTypeNumber, Required: true},
		{Name: "login", Label: "GitHub login", Type: configuration.FieldTypeString, Required: true},
	}}}}}
}
func (c *EnsurePullRequestReviewers) Setup(ctx core.SetupContext) error {
	fields, ok := ctx.Configuration.(map[string]any)
	if !ok {
		return fmt.Errorf("configuration must be an object")
	}
	if expression, ok := fields["reviewers"].(string); !ok || !common.IsExpression(expression) {
		var config ensureReviewersConfiguration
		if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
			return err
		}
		if err := validateReviewerSelection(config); err != nil {
			return err
		}
	}
	return (&ListPullRequestReviewCandidates{}).Setup(ctx)
}
func ValidateDesiredReviewers(reviewers []ReviewerIdentity) error {
	if len(reviewers) == 0 {
		return fmt.Errorf("at least one reviewer is required")
	}
	seenIDs := map[int64]bool{}
	seenLogins := map[string]bool{}
	for _, reviewer := range reviewers {
		login := strings.ToLower(strings.TrimSpace(reviewer.Login))
		if reviewer.ID <= 0 || login == "" || seenIDs[reviewer.ID] || seenLogins[login] {
			return fmt.Errorf("reviewers require distinct IDs and logins")
		}
		seenIDs[reviewer.ID], seenLogins[login] = true, true
	}
	return nil
}
func (c *EnsurePullRequestReviewers) Execute(ctx core.ExecutionContext) error {
	var config ensureReviewersConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return err
	}
	if err := validateReviewerSelection(config); err != nil {
		return err
	}
	number, err := parsePullNumber(config.PullNumber)
	if err != nil {
		return err
	}
	if strings.TrimSpace(config.Repository) == "" {
		return fmt.Errorf("repository is required")
	}
	client, err := common.NewClient(ctx.Integration, ctx.HTTP)
	if err != nil {
		return err
	}
	if config.Managed {
		return reconcileManagedReviewers(ctx, client, config, number)
	}
	outcome, err := EnsureMissingReviewers(context.Background(), client, config.Repository, number, config.Reviewers, config.ExpectedHeadSHA)
	if err != nil {
		return err
	}
	outcome.ExecutionID = ctx.ID.String()
	return ctx.ExecutionState.Emit("default", "github.pullRequestReviewersEnsured", []any{*outcome})
}

// EnsureMissingReviewers adds eligible missing requests without managing withdrawals.
func EnsureMissingReviewers(ctx context.Context, client *common.Client, repository string, number int, reviewers []ReviewerIdentity, expectedHead string) (*ReviewersOutcome, error) {
	config := ensureReviewersConfiguration{Repository: repository, Reviewers: reviewers, ExpectedHeadSHA: expectedHead}
	read := func() (*github.PullRequest, error) {
		pr, _, err := client.GetPullRequest(ctx, repository, number)
		return pr, err
	}
	skipped := func(pr *github.PullRequest) string {
		if pr.GetState() != "open" || pr.GetMerged() {
			return "closed"
		}
		if config.ExpectedHeadSHA != "" && pr.GetHead().GetSHA() != config.ExpectedHeadSHA {
			return "head_mismatch"
		}
		return ""
	}
	pr, err := read()
	if err != nil {
		return nil, fmt.Errorf("read pull request: %w", err)
	}
	outcome := &ensureReviewersOutcome{Requested: []ReviewerIdentity{}, AlreadyCovered: []ReviewerIdentity{}, Removed: []ReviewerIdentity{}}
	if reason := skipped(pr); reason != "" {
		outcome.Status, outcome.Reason, outcome.HeadSHA = "skipped", reason, pr.GetHead().GetSHA()
		return outcome, nil
	}
	initialHead := pr.GetHead().GetSHA()
	if initialHead == "" {
		return nil, fmt.Errorf("pull request head is missing")
	}
	if err := validateReviewerEligibility(ctx, client, config, pr); err != nil {
		return nil, err
	}
	reviews, err := client.ListReviews(ctx, repository, number)
	if err != nil {
		return nil, fmt.Errorf("read pull request reviews: %w", err)
	}
	// Keep this as the last provider read: eligibility checks can outlive a push.
	pr, err = read()
	if err != nil {
		return nil, fmt.Errorf("recheck pull request: %w", err)
	}
	outcome.HeadSHA = pr.GetHead().GetSHA()
	if reason := skipped(pr); reason != "" {
		outcome.Status, outcome.Reason = "skipped", reason
		return outcome, nil
	}
	if outcome.HeadSHA != initialHead {
		outcome.Status, outcome.Reason = "skipped", "head_mismatch"
		return outcome, nil
	}
	logins := []string{}
	for _, reviewer := range config.Reviewers {
		requested := slices.ContainsFunc(pr.RequestedReviewers, func(user *github.User) bool {
			return user.GetID() == reviewer.ID && strings.EqualFold(user.GetLogin(), reviewer.Login)
		})
		approved := hasCurrentApproval(reviews, reviewer, outcome.HeadSHA)
		if requested || !approved {
			outcome.Requests = append(outcome.Requests, observedReviewRequest{Reviewer: reviewer, ReviewID: reviewerSubmittedReviewID(reviews, reviewer)})
		}
		if requested || approved {
			outcome.AlreadyCovered = append(outcome.AlreadyCovered, reviewer)
			continue
		}
		logins = append(logins, reviewer.Login)
		outcome.Requested = append(outcome.Requested, reviewer)
	}
	outcome.Selected = config.Reviewers
	outcome.Status = "already_covered"
	if len(logins) > 0 {
		if _, _, err := client.AddPullRequestReviewers(ctx, repository, number, github.ReviewersRequest{Reviewers: logins}); err != nil {
			return nil, fmt.Errorf("request pull request reviewers: %w", err)
		}
		outcome.Status = "requested"
	}
	return outcome, nil
}
func validateReviewerSelection(config ensureReviewersConfiguration) error {
	if config.WithdrawalExplanationExecutionID != "" && (!config.Managed || len(config.Reviewers) > 0) {
		return fmt.Errorf("withdrawal explanation requires an empty managed selection")
	}
	if len(config.Reviewers) == 0 && config.Managed {
		return nil
	}
	return ValidateDesiredReviewers(config.Reviewers)
}

func validateReviewerEligibility(providerContext context.Context, client *common.Client, config ensureReviewersConfiguration, pr *github.PullRequest) error {
	users, err := client.ListHumanReviewers(providerContext, config.Repository)
	if err != nil {
		return err
	}
	if pr.GetUser().GetLogin() == "" {
		return fmt.Errorf("pull request author is missing")
	}
	for _, reviewer := range config.Reviewers {
		if strings.EqualFold(reviewer.Login, pr.GetUser().GetLogin()) || !slices.ContainsFunc(users, func(user *github.User) bool {
			return user.GetID() == reviewer.ID && strings.EqualFold(user.GetLogin(), reviewer.Login)
		}) {
			return fmt.Errorf("reviewer is not eligible: %s", reviewer.Login)
		}
		permission, _, err := client.GetRepositoryPermissionLevel(providerContext, config.Repository, reviewer.Login)
		if err != nil {
			return fmt.Errorf("read reviewer permission: %w", err)
		}
		if !slices.Contains([]string{"write", "maintain", "admin"}, permission.GetPermission()) {
			return fmt.Errorf("reviewer requires repository write access: %s", reviewer.Login)
		}
	}
	return nil
}

func hasCurrentApproval(reviews []*github.PullRequestReview, reviewer ReviewerIdentity, sha string) bool {
	latest := latestReviewerDecision(reviews, reviewer)
	return latest != nil && latest.GetState() == "APPROVED" && latest.GetCommitID() == sha
}

func latestReviewerDecision(reviews []*github.PullRequestReview, reviewer ReviewerIdentity) *github.PullRequestReview {
	var latest *github.PullRequestReview
	for _, review := range reviews {
		if review.GetUser().GetID() != reviewer.ID || !strings.EqualFold(review.GetUser().GetLogin(), reviewer.Login) || review.GetState() == "COMMENTED" || review.GetState() == "PENDING" {
			continue
		}
		if latest == nil || review.GetSubmittedAt().After(latest.GetSubmittedAt().Time) || (review.GetSubmittedAt().Time.Equal(latest.GetSubmittedAt().Time) && review.GetID() > latest.GetID()) {
			latest = review
		}
	}
	return latest
}
func (c *EnsurePullRequestReviewers) Hooks() []core.Hook {
	return []core.Hook{{Name: reviewerRetryHook, Type: core.HookTypeInternal}}
}
func (c *EnsurePullRequestReviewers) HandleHook(ctx core.ActionHookContext) error {
	if ctx.Name != reviewerRetryHook {
		return fmt.Errorf("unknown hook: %s", ctx.Name)
	}
	if ctx.ExecutionState.IsFinished() || ctx.ExecutionState.IsCancelling() {
		return nil
	}
	var metadata struct {
		ExecutionID string
		Write       core.OrderedWrite
	}
	if err := mapstructure.Decode(ctx.Metadata.Get(), &metadata); err != nil {
		return err
	}
	id, err := uuid.Parse(metadata.ExecutionID)
	if err != nil {
		return err
	}
	var config ensureReviewersConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return err
	}
	number, err := parsePullNumber(config.PullNumber)
	if err != nil {
		return err
	}
	client, err := common.NewClient(ctx.Integration, ctx.HTTP)
	if err != nil {
		return err
	}
	publications := ctx.Publications
	if independent, ok := publications.(core.IndependentPublicationContext); ok {
		publications = independent.Independent()
	}
	return runManagedReviewers(core.ExecutionContext{ID: id, Publications: publications, Metadata: ctx.Metadata, Requests: ctx.Requests, ExecutionState: ctx.ExecutionState}, client, config, number, metadata.Write)
}
func (c *EnsurePullRequestReviewers) HandleWebhook(core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return 200, nil, nil
}
func (c *EnsurePullRequestReviewers) Cancel(core.ExecutionContext) error { return nil }
func (c *EnsurePullRequestReviewers) Cleanup(core.SetupContext) error    { return nil }

func (c *EnsurePullRequestReviewers) ExampleOutput() map[string]any {
	return map[string]any{"type": "github.pullRequestReviewersEnsured", "timestamp": "2026-01-01T09:00:00Z", "data": map[string]any{
		"withdrawals": []any{}, "executionId": "11111111-1111-1111-1111-111111111111", "status": "requested", "headSha": "abc", "requested": []any{map[string]any{"id": 123, "login": "octocat"}}, "alreadyCovered": []any{}, "selected": []any{map[string]any{"id": 123, "login": "octocat"}}, "removed": []any{},
	}}
}
