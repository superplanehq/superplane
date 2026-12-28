package pulls

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

const ReviewCheckHook = "refreshPullRequestReviewCheck"
const reviewCheckWaitHook = "awaitReviewCheck"
const reviewCheckPrefix = "github.review-check/"

type SetPullRequestReviewCheck struct{}

type reviewCheckConfiguration struct {
	CheckRun                   bool               `json:"checkRun,omitempty" mapstructure:"-"`
	FollowStep                 string             `json:"followStep,omitempty" mapstructure:"followStep"`
	ActivationNodeID           string             `json:"activationNodeId,omitempty" mapstructure:"activationNodeId"`
	Enabled                    *bool              `json:"enabled,omitempty" mapstructure:"enabled"`
	Repository                 string             `json:"repository" mapstructure:"repository"`
	PullNumber                 any                `json:"pullNumber" mapstructure:"pullNumber"`
	AssessedSHA                string             `json:"assessedSha" mapstructure:"assessedSha"`
	Context                    string             `json:"context" mapstructure:"context"`
	ActivationGeneration       int64              `json:"activationGeneration" mapstructure:"activationGeneration"`
	SourceRunID                string             `json:"sourceRunId,omitempty" mapstructure:"sourceRunId"`
	AttemptRootEventID         string             `json:"attemptRootEventId,omitempty" mapstructure:"attemptRootEventId"`
	Phase                      string             `json:"phase" mapstructure:"phase"`
	State                      string             `json:"state,omitempty" mapstructure:"state"`
	Reviewers                  []ReviewerIdentity `json:"reviewers" mapstructure:"reviewers"`
	ReviewerRequestExecutionID string             `json:"reviewerRequestExecutionId,omitempty" mapstructure:"reviewerRequestExecutionId"`
	Reason                     string             `json:"reason" mapstructure:"reason"`
	ResultURL                  string             `json:"resultUrl,omitempty" mapstructure:"resultUrl"`
}

type observedReviewRequest struct {
	Reviewer ReviewerIdentity `json:"reviewer"`
	ReviewID int64            `json:"reviewId"`
}

type reviewRequestActivity struct {
	RequestedAt time.Time        `json:"requestedAt,omitempty"`
	Reviewer    ReviewerIdentity `json:"reviewer"`
	SHA         string           `json:"sha"`
	Action      string           `json:"action"`
	At          time.Time        `json:"at"`
}

type verifiedReviewActivity struct {
	ID          int64            `json:"id"`
	Reviewer    ReviewerIdentity `json:"reviewer"`
	SHA         string           `json:"sha"`
	State       string           `json:"state"`
	SubmittedAt time.Time        `json:"submittedAt,omitzero"`
}

type reviewVerification struct {
	Result string `json:"result"`
	Reason string `json:"reason"`
}

type reviewCheckState struct {
	ReviewActivity  []verifiedReviewActivity `json:"reviewActivity,omitempty"`
	Requests        []observedReviewRequest  `json:"requests,omitempty"`
	RequestActivity []reviewRequestActivity  `json:"requestActivity,omitempty"`
	ObservedAt      time.Time                `json:"observedAt,omitempty"`
	RemovedRequests []observedReviewRequest  `json:"removedRequests,omitempty"`
	Configuration   reviewCheckConfiguration `json:"configuration"`
	SHA             string                   `json:"sha"`
	State           string                   `json:"state"`
	Description     string                   `json:"description"`
	Verification    *reviewVerification      `json:"verification,omitempty"`
	Delivered       string                   `json:"delivered,omitempty"`
	Delivery        *reviewCheckDelivery     `json:"delivery,omitempty"`
	Error           string                   `json:"error,omitempty"`
	SetupFailures   int                      `json:"setupFailures,omitempty"`
	CheckRun        *pullRequestCheckRun     `json:"checkRun,omitempty"`
	Retired         []retiredCommitCheck     `json:"retired,omitempty"`
}

type pullRequestCheckRun struct {
	ID         int64  `json:"id,omitempty"`
	ExternalID string `json:"externalId"`
}

type retiredCommitCheck struct {
	CheckRun  *pullRequestCheckRun `json:"checkRun,omitempty"`
	SHA       string               `json:"sha"`
	ResultURL string               `json:"resultUrl"`
	// State and Description keep an undelivered terminal result. Empty values
	// publish the superseded error.
	State       string `json:"state,omitempty"`
	Description string `json:"description,omitempty"`
}

type reviewCheckDelivery struct {
	ID        uuid.UUID `json:"id"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (*SetPullRequestReviewCheck) Name() string  { return "github.setPullRequestReviewCheck" }
func (*SetPullRequestReviewCheck) Label() string { return "Set Pull Request Review Check" }
func (*SetPullRequestReviewCheck) Description() string {
	return "Track required approvals for the assessed pull request commit"
}
func (*SetPullRequestReviewCheck) Icon() string  { return "github" }
func (*SetPullRequestReviewCheck) Color() string { return "gray" }
func (*SetPullRequestReviewCheck) OutputChannels(any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}
func (*SetPullRequestReviewCheck) Documentation() string {
	return `Publish a commit status and track required reviewers in any canvas. Pending selection finishes after durable registration. Other phases finish after delivery. Approval monitoring continues through integration hooks.

Use pending_selection before selection, required_reviewers after Ensure Pull Request Reviewers, no_review for an explicit decision, selection_error for failed selection, or disabled to release the check.

Supply the assessed SHA, status context, reason, and optional result URL. For required_reviewers, supply reviewer IDs and logins and reviewerRequestExecutionId from the recorded Ensure Pull Request Reviewers output. This component does not request reviewers again.

An optional Activation Node ID binds participation to that check node in the admitted canvas version. Its live enabled state and activation generation must still match. Saving false releases owned checks durably.

Source Run ID and Attempt Root Event ID default to trusted current execution records. Cross-canvas sources require broadcast provenance. Persisted creation times and IDs determine order. Older attempts cannot replace newer state, including on the same commit. Disabled activations remain fenced. Activation Generation is a positive saved version. After disabling, use a greater activation generation to enable the check again.

One effective approval from a human other than the PR author passes the check. The approver must have repository write, maintain, or admin access and approve the current assessed commit. Any eligible human can approve, including someone outside the suggested selection. Other pending requests or another person's requested changes do not override that approval. GitHub branch rules can require more approvals.

Follow all current human assignments, including manual replacements. Removing the last human request without approval fails the check. A comment-only submission keeps review pending. An empty request list never proves approval. Later changes requests or dismissals revoke that person's approval. Comments do not revoke approval. Dismissed replacement reviews cannot revive older approvals. New heads stay pending for a new decision. Closed pull requests stop polling; reopening resumes monitoring.

Provider failures publish error and retry. Delivery is durable and at least once. A crash after a GitHub write can repeat the same status. This component does not change branch rules or start agents.`
}
func (*SetPullRequestReviewCheck) Configuration() []configuration.Field {
	fields := (&ListPullRequestReviewCandidates{}).Configuration()
	reviewerField := reviewerConfigurationField()
	reviewerField.Required = false
	return append(fields,
		configuration.Field{Name: "enabled", Label: "Enabled", Type: configuration.FieldTypeBool, Default: true, Description: "Disabling this node releases its managed checks."},
		configuration.Field{Name: "activationNodeId", Label: "Activation node ID", Type: configuration.FieldTypeString, Description: "Optional check node whose saved enabled state and activation generation govern this action."},
		configuration.Field{Name: "assessedSha", Label: "Assessed SHA", Type: configuration.FieldTypeString, Required: true},
		configuration.Field{Name: "context", Label: "Status context", Type: configuration.FieldTypeString, Required: true, Description: "Stable status name for this requirement."},
		configuration.Field{Name: "activationGeneration", Label: "Activation generation", Type: configuration.FieldTypeNumber, Default: 1, Description: "Use a positive saved generation. After disabling, select a greater generation to enable again."},
		configuration.Field{Name: "sourceRunId", Label: "Source run ID", Type: configuration.FieldTypeString, Description: "Defaults to the broadcast source or current run."},
		configuration.Field{Name: "attemptRootEventId", Label: "Attempt root event ID", Type: configuration.FieldTypeString, Description: "Defaults to the current run root event."},
		configuration.Field{Name: "phase", Label: "Phase", Type: configuration.FieldTypeString, Required: true, Description: "Enter a phase or an expression that returns one: pending_selection, required_reviewers, no_review, selection_error, disabled."},
		reviewerField,
		configuration.Field{Name: "reviewerRequestExecutionId", Label: "Reviewer request execution ID", Type: configuration.FieldTypeString, Description: "Execution ID from Ensure Pull Request Reviewers. Required when reviewers are required."},
		configuration.Field{Name: "reason", Label: "Reason", Type: configuration.FieldTypeString, Required: true},
		configuration.Field{Name: "resultUrl", Label: "Result URL", Type: configuration.FieldTypeString},
	)
}

func (c *SetPullRequestReviewCheck) Setup(ctx core.SetupContext) error {
	var config struct {
		Enabled          *bool  `mapstructure:"enabled"`
		ActivationNodeID string `mapstructure:"activationNodeId"`
	}
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return err
	}
	if config.ActivationNodeID != "" && config.ActivationNodeID != ctx.NodeID {
		return nil
	}
	if config.Enabled != nil && !*config.Enabled {
		return c.Cleanup(ctx)
	}
	if err := (&ListPullRequestReviewCandidates{}).Setup(ctx); err != nil {
		return err
	}
	var candidatesConfig reviewCandidatesConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &candidatesConfig); err != nil {
		return err
	}
	webhook, err := common.WorkspaceWebhookConfiguration(ctx.Factory, common.WebhookConfiguration{Repository: candidatesConfig.Repository, EventTypes: []string{"pull_request", "pull_request_review"}})
	if err != nil {
		return err
	}
	return ctx.Integration.RequestWebhook(webhook)
}

func (*SetPullRequestReviewCheck) Execute(ctx core.ExecutionContext) error {
	var scopeConfig reviewCheckConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &scopeConfig); err != nil {
		return err
	}
	if scopeConfig.ActivationNodeID != "" {
		if ctx.Publications == nil {
			return fmt.Errorf("publication context is required")
		}
		order, err := ctx.Publications.ResolveOrder(uuid.Nil, uuid.Nil)
		if err != nil {
			return err
		}
		generation, eligible, err := reviewCheckActivation(ctx.Publications, uuid.MustParse(ctx.WorkflowID), scopeConfig.ActivationNodeID, order.AttemptRootEventID)
		if err != nil {
			return err
		}
		if !eligible {
			return emitReviewCheck(ctx.ExecutionState, "skipped", nil, nil)
		}
		raw, err := configurationWithActivation(ctx.Configuration, generation)
		if err != nil {
			return err
		}
		ctx.Configuration = raw
	} else if scopeConfig.Enabled != nil && !*scopeConfig.Enabled {
		return emitReviewCheck(ctx.ExecutionState, "skipped", nil, nil)
	}
	config, err := decodeReviewCheck(ctx.Configuration)
	if err != nil {
		return err
	}
	return executePullRequestCheck(ctx, config)
}

func executePullRequestCheck(ctx core.ExecutionContext, config reviewCheckConfiguration) error {
	if ctx.Publications == nil {
		return fmt.Errorf("publication context is required")
	}
	client, err := common.NewClient(ctx.Integration, ctx.HTTP)
	if err != nil {
		return err
	}
	config.Repository = client.RepositoryFullName(config.Repository)
	source, err := optionalPublicationID(config.SourceRunID)
	if err != nil {
		return err
	}
	attempt, err := optionalPublicationID(config.AttemptRootEventID)
	if err != nil {
		return err
	}
	order, err := ctx.Publications.ResolveOrder(source, attempt)
	if err != nil {
		return err
	}
	config.SourceRunID, config.AttemptRootEventID = order.SourceRunID.String(), order.AttemptRootEventID.String()
	var requests []observedReviewRequest
	if config.Phase == "required_reviewers" {
		requests, err = validateRecordedReviewers(ctx.Publications, config)
		if err != nil {
			return err
		}
	}
	if config.ActivationNodeID != "" {
		generation, eligible, err := reviewCheckActivation(ctx.Publications, uuid.MustParse(ctx.WorkflowID), config.ActivationNodeID, order.AttemptRootEventID)
		if err != nil {
			return err
		}
		if !eligible || generation != config.ActivationGeneration {
			return emitReviewCheck(ctx.ExecutionState, "superseded", nil, nil)
		}
	}
	key := config.key()
	var generation int64
	status := "applied"
	err = ctx.Publications.Update(key, func(record *core.OrderedPublication) error {
		comparison := order.Compare(record.Order)
		if !record.CanReplace(order, config.ActivationGeneration, config.Phase == "disabled") {
			status = "superseded"
			return core.ErrPublicationUnchanged
		}
		var previous reviewCheckState
		if record.Generation > 0 {
			previous, err = decodeReviewCheckState(record.Payload)
			if err != nil {
				return err
			}
		}
		if comparison == 0 && record.Generation > 0 && record.ActivationGeneration == config.ActivationGeneration {
			if (config.CheckRun || previous.Configuration.CheckRun) && (previous.Configuration.AssessedSHA != config.AssessedSHA || previous.Configuration.CheckRun != config.CheckRun) {
				status = "superseded"
				return core.ErrPublicationUnchanged
			}
			if reflect.DeepEqual(previous.Configuration, config) {
				generation = record.Generation
				if previous.Error != "" {
					previous.Error = ""
					previous.SetupFailures = 0
					record.Payload, err = json.Marshal(previous)
					if err != nil {
						return err
					}
					record.WakeAt = reviewCheckWake(time.Second)
					return nil
				}
				if previous.Delivered == "" || previous.Delivered != previous.fingerprint() {
					record.WakeAt = reviewCheckWake(time.Second)
					return nil
				}
				return core.ErrPublicationUnchanged
			}
			// One attempt can move from selection to one outcome, then disable.
			if previous.Configuration.Phase != "pending_selection" && previous.Configuration.State != "pending" && config.Phase != "disabled" {
				status = "superseded"
				return core.ErrPublicationUnchanged
			}
		}
		record.Generation++
		record.Order = order
		record.Disabled, record.ActivationGeneration = config.Phase == "disabled", config.ActivationGeneration
		record.OwnerCanvasID, record.OwnerNodeID = uuid.MustParse(ctx.WorkflowID), ctx.NodeID
		if config.ActivationNodeID != "" {
			record.OwnerNodeID = config.ActivationNodeID
		}
		// A replacement waits for a claimed write and retires its attempt's spinner.
		retired := previous.Retired
		// Reuse the code review check on a manual retry of the same commit.
		// Publication order still fences off the previous runner's result.
		sameCommit := previous.Configuration.AssessedSHA == config.AssessedSHA && previous.Configuration.CheckRun == config.CheckRun
		sameAttempt := sameCommit && (comparison == 0 || config.Context == CodeReviewCheckName)
		checkRun := previous.CheckRun
		if config.CheckRun && (!sameAttempt || checkRun == nil) {
			identity := fmt.Sprintf("%s/%s/%s/%s/%d", ctx.Integration.ID(), key, order.SourceRunID, order.AttemptRootEventID, config.ActivationGeneration)
			if config.Context == CodeReviewCheckName {
				// Find the original check when a force-push restores an earlier head.
				identity = fmt.Sprintf("%s/%s/%s", ctx.Integration.ID(), key, config.AssessedSHA)
			}
			externalID := uuid.NewSHA1(uuid.NameSpaceURL, []byte(identity)).String()
			checkRun = &pullRequestCheckRun{ExternalID: externalID}
		}
		if !config.CheckRun {
			checkRun = nil
		}
		replaceAttempt := config.State != "" && (previous.Configuration.AssessedSHA != config.AssessedSHA || previous.Configuration.CheckRun != config.CheckRun || previous.CheckRun != nil && !sameAttempt)
		if replaceAttempt {
			if check, ok := previous.undeliveredCommitCheck(); ok {
				retired = append(retired, check)
			}
		}
		record.Payload, err = json.Marshal(reviewCheckState{Configuration: config, Requests: requests, ReviewActivity: previous.ReviewActivity, RequestActivity: previous.RequestActivity, Delivery: previous.Delivery, Retired: retired, CheckRun: checkRun})
		if err != nil {
			return err
		}
		record.Hook = ReviewCheckHook
		record.WakeAt = reviewCheckWake(time.Second)
		generation = record.Generation
		return nil
	})
	if err != nil {
		return err
	}
	if status == "superseded" {
		return emitReviewCheck(ctx.ExecutionState, status, nil, &reviewCheckState{Configuration: config})
	}
	if config.followsRunnerStep() {
		return emitReviewCheck(ctx.ExecutionState, "registered", nil, &reviewCheckState{Configuration: config})
	}
	if config.Phase == "pending_selection" {
		return emitReviewCheck(ctx.ExecutionState, "registered", nil, nil)
	}
	if err := ctx.Metadata.Set(map[string]any{"key": key, "generation": generation}); err != nil {
		return err
	}
	return ctx.Requests.ScheduleActionCall(reviewCheckWaitHook, nil, time.Second)
}

func (*SetPullRequestReviewCheck) Hooks() []core.Hook {
	return []core.Hook{{Name: reviewCheckWaitHook, Type: core.HookTypeInternal}}
}
func (*SetPullRequestReviewCheck) HandleHook(ctx core.ActionHookContext) error {
	if ctx.Name != reviewCheckWaitHook {
		return fmt.Errorf("unknown hook: %s", ctx.Name)
	}
	if ctx.ExecutionState.IsFinished() || ctx.ExecutionState.IsCancelling() {
		return nil
	}
	var metadata struct {
		Key        string
		Generation int64
	}
	if err := mapstructure.Decode(ctx.Metadata.Get(), &metadata); err != nil {
		return err
	}
	if ctx.Publications == nil {
		return fmt.Errorf("publication context is required")
	}
	record, err := ctx.Publications.Get(metadata.Key)
	if err != nil {
		return err
	}
	if record == nil || record.Generation != metadata.Generation {
		var config reviewCheckConfiguration
		if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
			return err
		}
		return emitReviewCheck(ctx.ExecutionState, "superseded", nil, &reviewCheckState{Configuration: config})
	}
	state, err := decodeReviewCheckState(record.Payload)
	if err != nil {
		return err
	}
	if state.Error != "" {
		return ctx.ExecutionState.Fail("error", state.Error)
	}
	if state.Configuration.State != "" {
		owner, err := ctx.Publications.OwnerStatus(record.OwnerCanvasID, record.OwnerNodeID)
		if err != nil {
			return err
		}
		if !owner.Available {
			return ctx.ExecutionState.Fail("error", "The organization or integration is unavailable.")
		}
	}
	if state.Delivered == "" || state.Delivered != state.fingerprint() {
		return ctx.Requests.ScheduleActionCall(reviewCheckWaitHook, nil, time.Second)
	}
	return emitReviewCheck(ctx.ExecutionState, "applied", record, &state)
}

func (*SetPullRequestReviewCheck) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	code, err := common.VerifySignature(ctx)
	if err != nil {
		return code, nil, err
	}
	err = WakeReviewChecks(ctx.Integration, ctx.Headers.Get("X-GitHub-Event"), ctx.Body)
	if err != nil {
		return http.StatusInternalServerError, nil, err
	}
	return http.StatusOK, nil, nil
}
func (*SetPullRequestReviewCheck) Cancel(core.ExecutionContext) error { return nil }
func (*SetPullRequestReviewCheck) Cleanup(ctx core.SetupContext) error {
	if ctx.WorkflowID == "" || ctx.Integration == nil {
		return nil
	}
	store, err := reviewCheckStore(ctx.Integration)
	if err != nil {
		return err
	}
	return releaseReviewChecks(store, uuid.MustParse(ctx.WorkflowID), ctx.NodeID)
}
func (*SetPullRequestReviewCheck) ExampleOutput() map[string]any {
	return map[string]any{"type": "github.pullRequestReviewCheck", "timestamp": "2026-11-13T09:00:00Z", "data": map[string]any{"status": "applied", "state": "pending", "phase": "required_reviewers", "sha": "abc", "context": "team/review", "generation": 2, "activationGeneration": 1, "sourceRunId": "source-run-id", "attemptRootEventId": "attempt-root-event-id", "verification": map[string]any{"result": "pending", "reason": "Waiting for one qualifying human approval"}}}
}

func decodeReviewCheck(raw any) (reviewCheckConfiguration, error) {
	c, err := decodePullRequestCheck(raw)
	if err != nil {
		return c, err
	}
	if c.State != "" || c.followsRunnerStep() || !slices.Contains([]string{"pending_selection", "required_reviewers", "no_review", "selection_error", "disabled"}, c.Phase) {
		return c, fmt.Errorf("invalid review check phase")
	}
	if c.Phase == "required_reviewers" {
		if err := ValidateDesiredReviewers(c.Reviewers); err != nil {
			return c, err
		}
		if _, err := uuid.Parse(c.ReviewerRequestExecutionID); err != nil {
			return c, fmt.Errorf("reviewer request execution ID is required")
		}
	}
	return c, nil
}

func decodePullRequestCheck(raw any) (reviewCheckConfiguration, error) {
	var c reviewCheckConfiguration
	if err := mapstructure.Decode(raw, &c); err != nil {
		return c, err
	}
	c.Repository, c.Context, c.AssessedSHA = strings.TrimSpace(c.Repository), strings.TrimSpace(c.Context), strings.TrimSpace(c.AssessedSHA)
	if !c.followsRunnerStep() {
		c.Context = strings.ToLower(c.Context)
	}
	number, err := parsePullNumber(c.PullNumber)
	if err != nil {
		return c, err
	}
	c.PullNumber = fmt.Sprint(number)
	if c.ActivationGeneration == 0 {
		c.ActivationGeneration = 1
	}
	if c.ActivationGeneration < 1 {
		return c, fmt.Errorf("activation generation must be positive")
	}
	if c.Repository == "" || c.Context == "" || (c.AssessedSHA == "" && !c.followsRunnerStep()) || strings.TrimSpace(c.Reason) == "" {
		return c, fmt.Errorf("repository, assessed SHA, context, and reason are required")
	}
	return c, nil
}
func (c reviewCheckConfiguration) key() string {
	number, _ := parsePullNumber(c.PullNumber)
	return fmt.Sprintf("%s%s/%d/%s", reviewCheckPrefix, strings.ToLower(c.Repository), number, strings.ToLower(c.Context))
}
func optionalPublicationID(raw string) (uuid.UUID, error) {
	if raw == "" {
		return uuid.Nil, nil
	}
	return uuid.Parse(raw)
}
func reviewCheckWake(delay time.Duration) *time.Time { wake := time.Now().Add(delay); return &wake }
func decodeReviewCheckState(raw json.RawMessage) (reviewCheckState, error) {
	var state reviewCheckState
	err := json.Unmarshal(raw, &state)
	return state, err
}
func (s reviewCheckState) fingerprint() string {
	fields := []string{s.SHA, s.State, s.Description, s.resultURL()}
	if target := s.checkRunTarget(); target != nil {
		fields = append(fields, target.ExternalID, fmt.Sprint(target.ID), fmt.Sprint(len(s.Retired) > 0))
	}
	b, _ := json.Marshal(fields)
	return string(b)
}

func (s reviewCheckState) resultURL() string {
	if len(s.Retired) > 0 {
		return s.Retired[0].ResultURL
	}
	return s.Configuration.ResultURL
}

// undeliveredCommitCheck returns the status that the assessed commit still
// needs when a newer commit replaces this check. A pending commit gets the
// superseded error. A terminal result that GitHub did not confirm is kept.
func (s reviewCheckState) undeliveredCommitCheck() (retiredCommitCheck, bool) {
	config := s.Configuration
	if config.State == "" {
		return retiredCommitCheck{}, false
	}
	check := retiredCommitCheck{SHA: config.AssessedSHA, ResultURL: config.ResultURL, CheckRun: s.CheckRun}
	if config.State == "pending" {
		return check, true
	}
	if s.terminalResultDelivered() {
		return retiredCommitCheck{}, false
	}
	check.State, check.Description = config.State, config.Reason
	return check, true
}

func (s reviewCheckState) terminalResultDelivered() bool {
	return len(s.Retired) == 0 && s.Delivered != "" && s.Delivered == s.fingerprint() &&
		s.SHA == s.Configuration.AssessedSHA && s.State == s.Configuration.State
}

func (s *reviewCheckState) markOwnerRemoved() {
	s.Configuration.State, s.Configuration.Reason = "error", "The canvas or check was removed."
	if len(s.Retired) > 0 {
		return
	}
	s.SHA, s.State, s.Description = s.Configuration.AssessedSHA, "error", s.Configuration.Reason
}
func emitReviewCheck(execution core.ExecutionStateContext, status string, record *core.OrderedPublication, state *reviewCheckState) error {
	out := map[string]any{"status": status}
	if record != nil {
		out["generation"], out["sourceRunId"], out["attemptRootEventId"] = record.Generation, record.Order.SourceRunID, record.Order.AttemptRootEventID
		out["activationGeneration"] = record.ActivationGeneration
	}
	if state != nil {
		if state.CheckRun != nil {
			out["checkRunId"] = state.CheckRun.ID
		}
		out["state"], out["sha"], out["phase"], out["context"] = state.State, state.SHA, state.Configuration.Phase, state.Configuration.Context
		if state.Configuration.State == "" && state.Verification != nil {
			out["verification"] = map[string]any{"result": state.Verification.Result, "reason": state.Verification.Reason}
		}
	}
	payloadType := "github.pullRequestReviewCheck"
	if state != nil && state.Configuration.State != "" {
		payloadType = "github.pullRequestCheck"
	}
	return execution.Emit("default", payloadType, []any{out})
}

func validateRecordedReviewers(publications core.PublicationContext, config reviewCheckConfiguration) ([]observedReviewRequest, error) {
	execution, err := publications.ExecutionOutput(uuid.MustParse(config.ReviewerRequestExecutionID))
	if err != nil {
		return nil, fmt.Errorf("read recorded reviewer requests: %w", err)
	}
	if execution.Component != "github.ensurePullRequestReviewers" {
		return nil, fmt.Errorf("reviewer outcome must come from Ensure Pull Request Reviewers")
	}
	var ensured ensureReviewersConfiguration
	if err := mapstructure.Decode(execution.Configuration, &ensured); err != nil {
		return nil, err
	}
	if !strings.Contains(ensured.Repository, "/") {
		owner, _, _ := strings.Cut(config.Repository, "/")
		ensured.Repository = owner + "/" + ensured.Repository
	}
	number, _ := parsePullNumber(config.PullNumber)
	ensuredNumber, err := parsePullNumber(ensured.PullNumber)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(ensured.Repository, config.Repository) || ensuredNumber != number {
		return nil, fmt.Errorf("reviewer outcome belongs to another pull request")
	}
	var envelope struct {
		Type string
		Data ensureReviewersOutcome
	}
	if err := mapstructure.Decode(execution.Output, &envelope); err != nil {
		return nil, err
	}
	if envelope.Type != "github.pullRequestReviewersEnsured" || !slices.Contains([]string{"requested", "already_covered"}, envelope.Data.Status) || envelope.Data.HeadSHA != config.AssessedSHA {
		return nil, fmt.Errorf("reviewer outcome does not cover the assessed commit")
	}
	covered := append(slices.Clone(envelope.Data.Requested), envelope.Data.AlreadyCovered...)
	if len(covered) != len(config.Reviewers) {
		return nil, fmt.Errorf("reviewers differ from the recorded outcome")
	}
	for _, reviewer := range config.Reviewers {
		if !slices.ContainsFunc(covered, func(other ReviewerIdentity) bool {
			return reviewer.ID == other.ID && strings.EqualFold(reviewer.Login, other.Login)
		}) {
			return nil, fmt.Errorf("reviewer is missing from the recorded outcome: %s", reviewer.Login)
		}
	}
	return envelope.Data.Requests, nil
}
