package factories

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	ghcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

var (
	errFactoryPullRequestProviderMismatch        = errors.New("the pull request provider does not match the workspace Git host")
	errFactoryPullRequestMissing                 = errors.New("GitHub did not return the pull request")
	errFactoryPullRequestNotOpen                 = errors.New("the pull request is not open")
	errFactoryPullRequestMergeabilityUnavailable = errors.New("merge status is unavailable")
	errFactoryPullRequestMergeabilityTemporary   = errors.New("merge status lookup failed temporarily")
)

const (
	mergeBlockedActiveRun          = "Automation is still running."
	mergeBlockedChecksUnfinished   = "Checks are still running."
	mergeBlockedCheckFailed        = "A check failed."
	mergeBlockedDraft              = "The pull request is a draft."
	mergeBlockedConflicting        = "The pull request has conflicts."
	mergeBlockedMissingIntegration = "GitHub is not connected."
	mergeBlockedUnavailable        = "Merge status is unavailable right now."
)

type factoryPullRequestMergeability struct {
	CanMerge         bool
	BlockedReason    pb.FactoryPullRequestMergeability_BlockedReason
	Message          string
	AllowedMethods   []pb.FactoryPullRequestMergeability_MergeMethod
	HeadSHA          string
	PullRequest      *models.FactoryPullRequest
	githubRepository *github.Repository
	canRetry         bool
}

func loadFactoryPullRequestForMergeability(
	db *gorm.DB,
	orgID uuid.UUID,
	factoryID string,
	prID string,
) (*models.Factory, *models.FactoryPullRequest, error) {
	parsedPRID, err := parsePullRequestID(prID)
	if err != nil {
		return nil, nil, err
	}

	factory, err := findFactory(db, orgID, factoryID)
	if err != nil {
		return nil, nil, err
	}

	pullRequest, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: parsedPRID})
	if err != nil {
		return nil, nil, err
	}
	if !strings.EqualFold(pullRequest.Provider, factory.OnboardingConfigValue().EffectiveVCSProvider()) {
		return nil, nil, errFactoryPullRequestProviderMismatch
	}
	if pullRequest.State != models.FactoryPullRequestStateOpen {
		return nil, nil, errFactoryPullRequestNotOpen
	}
	return factory, pullRequest, nil
}

func evaluateFactoryPullRequestMergeability(
	ctx context.Context,
	db *gorm.DB,
	deps IntakeDependencies,
	factory *models.Factory,
	pullRequest *models.FactoryPullRequest,
) (*factoryPullRequestMergeability, error) {
	result := &factoryPullRequestMergeability{PullRequest: pullRequest}

	client, err := newFactoryGitHubAPI(db, deps, factory)
	if err != nil {
		if errors.Is(err, errFactoryGitHubNotConnected) {
			return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_MISSING_INTEGRATION, mergeBlockedMissingIntegration), nil
		}
		return recoverFactoryPullRequestMergeability(ctx, factory, result, fmt.Errorf("create GitHub client: %w", err))
	}

	active, err := factoryPullRequestHasActiveAutomation(db, factory, pullRequest)
	if err != nil {
		return nil, err
	}
	githubPR, _, err := client.GetPullRequest(ctx, pullRequest.Repository, int(pullRequest.Number))
	if err != nil {
		if active {
			return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_ACTIVE_RUN, mergeBlockedActiveRun), nil
		}
		return recoverFactoryPullRequestMergeability(ctx, factory, result, fmt.Errorf("get pull request: %w", err))
	}
	if githubPR == nil {
		return nil, errFactoryPullRequestMissing
	}
	result.HeadSHA = githubPR.GetHead().GetSHA()
	if githubPR.Draft != nil && strings.EqualFold(githubPR.GetState(), "open") {
		// Keep the pre-fetch mergeability snapshot for the stale-head write guard.
		draftStatePullRequest := *pullRequest
		if _, err := draftStatePullRequest.SyncDraftState(db, models.FactoryPullRequestDraftStateSnapshot{
			Draft: githubPR.GetDraft(), UpdatedAt: githubPR.GetUpdatedAt().Time, FromLookup: true,
		}); err != nil {
			return nil, fmt.Errorf("sync pull request draft state: %w", err)
		}
		pullRequest.State = draftStatePullRequest.State
		pullRequest.DraftStateUpdatedAt = draftStatePullRequest.DraftStateUpdatedAt
		pullRequest.UpdatedAt = draftStatePullRequest.UpdatedAt
	}
	if active {
		return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_ACTIVE_RUN, mergeBlockedActiveRun), nil
	}
	result, err = evaluateLiveGitHubMergeability(ctx, client, result, githubPR)
	if err != nil {
		return recoverFactoryPullRequestMergeability(ctx, factory, result, err)
	}
	return result, nil
}

func evaluateLiveGitHubMergeability(ctx context.Context, client factoryGitHubAPI, result *factoryPullRequestMergeability, githubPR *github.PullRequest) (*factoryPullRequestMergeability, error) {
	pullRequest := result.PullRequest
	if githubPR.GetDraft() || strings.EqualFold(githubPR.GetMergeableState(), "draft") {
		return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_DRAFT, mergeBlockedDraft), nil
	}
	if isConflictingPullRequest(githubPR) {
		return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_CONFLICTING, mergeBlockedConflicting), nil
	}
	if strings.EqualFold(githubPR.GetMergeableState(), "unknown") || githubPR.Mergeable == nil {
		return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_CHECKS_UNFINISHED, mergeBlockedChecksUnfinished), nil
	}

	checks, err := evaluatePullRequestChecks(ctx, client, pullRequest.Repository, result.HeadSHA)
	if err != nil {
		return result, fmt.Errorf("evaluate pull request checks: %w", err)
	}
	if checks.unfinished {
		return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_CHECKS_UNFINISHED, mergeBlockedChecksUnfinished), nil
	}
	if checks.failed {
		return blockedMergeability(
			result,
			pb.FactoryPullRequestMergeability_BLOCKED_REASON_CHECK_FAILED,
			formatFailedChecksMessage("GitHub", checks.failedChecks),
		), nil
	}

	repository, err := client.FindRepository(pullRequest.Repository)
	if err != nil {
		return result, fmt.Errorf("find repository: %w", err)
	}
	result.githubRepository = repository
	result.AllowedMethods = allowedMergeMethods(repository)
	if len(result.AllowedMethods) == 0 {
		return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_UNSPECIFIED, mergeBlockedConflicting), nil
	}

	result.CanMerge = true
	return result, nil
}

func recoverFactoryPullRequestMergeability(
	ctx context.Context,
	factory *models.Factory,
	result *factoryPullRequestMergeability,
	err error,
) (*factoryPullRequestMergeability, error) {
	if !isRecoverableGitHubMergeabilityError(ctx, err) {
		return nil, err
	}
	factoryID := factory.ID.String()
	pullRequestID := result.PullRequest.ID.String()
	repository := result.PullRequest.Repository
	logFactoryPullRequestMergeabilityLookupFailure(factoryID, pullRequestID, repository, err)
	retryable := isRetryableGitHubMergeabilityError(err)
	if !retryable {
		captureFactoryPullRequestMergeabilityException(ctx, factoryID, pullRequestID, repository, err)
	}
	result.canRetry = retryable
	return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_UNAVAILABLE, mergeBlockedUnavailable), nil
}

func isRetryableGitHubMergeabilityError(err error) bool {
	if isDeniedOrLimitedGitHubMergeabilityError(err) {
		return false
	}
	status := ghcommon.StatusCode(err)
	if status == http.StatusRequestTimeout || status >= http.StatusInternalServerError {
		return true
	}
	if status != 0 {
		return false
	}
	var networkErr net.Error
	return errors.As(err, &networkErr) || errors.Is(err, context.DeadlineExceeded)
}

func isDeniedOrLimitedGitHubMergeabilityError(err error) bool {
	var rateLimitErr *github.RateLimitError
	var abuseRateLimitErr *github.AbuseRateLimitError
	if errors.As(err, &rateLimitErr) || errors.As(err, &abuseRateLimitErr) {
		return true
	}
	switch ghcommon.StatusCode(err) {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests:
		return true
	default:
		return false
	}
}

func unavailableFactoryPullRequestMergeabilityError(pullRequestID uuid.UUID, canRetry bool) error {
	err := fmt.Errorf(
		"failed to refresh pull request %s: %w",
		pullRequestID,
		errFactoryPullRequestMergeabilityUnavailable,
	)
	if !canRetry {
		return err
	}
	return fmt.Errorf("%w: %w", err, errFactoryPullRequestMergeabilityTemporary)
}

func isRecoverableGitHubMergeabilityError(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return false
	}
	if ghcommon.StatusCode(err) != 0 {
		return true
	}
	var githubErr *github.ErrorResponse
	var installationErr *ghinstallation.HTTPError
	var rateLimitErr *github.RateLimitError
	var abuseRateLimitErr *github.AbuseRateLimitError
	var networkErr net.Error
	return errors.As(err, &githubErr) || errors.As(err, &installationErr) ||
		errors.As(err, &rateLimitErr) || errors.As(err, &abuseRateLimitErr) ||
		errors.As(err, &networkErr) || errors.Is(err, context.DeadlineExceeded)
}

func persistFactoryPullRequestMergeability(
	db *gorm.DB,
	pullRequest *models.FactoryPullRequest,
	result *factoryPullRequestMergeability,
) error {
	if pullRequest == nil || result == nil {
		return nil
	}
	if result.BlockedReason == pb.FactoryPullRequestMergeability_BLOCKED_REASON_ACTIVE_RUN ||
		result.BlockedReason == pb.FactoryPullRequestMergeability_BLOCKED_REASON_MISSING_INTEGRATION ||
		result.BlockedReason == pb.FactoryPullRequestMergeability_BLOCKED_REASON_UNAVAILABLE {
		return nil
	}
	return pullRequest.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{
		Mergeable:      result.CanMerge,
		BlockedReason:  mergeabilityBlockedReasonName(result.BlockedReason),
		BlockedMessage: result.Message,
		HeadSHA:        result.HeadSHA,
		AllowedMethods: mergeMethodNames(result.AllowedMethods),
	})
}

func syncFactoryPullRequestMergeability(
	ctx context.Context,
	db *gorm.DB,
	deps IntakeDependencies,
	factory *models.Factory,
	pullRequest *models.FactoryPullRequest,
) (*factoryPullRequestMergeability, error) {
	return readFactoryPullRequestMergeability(ctx, db, openFactoryVCS(db, deps, factory), pullRequest)
}

func mergeabilityFromCache(
	db *gorm.DB,
	factory *models.Factory,
	pullRequest *models.FactoryPullRequest,
) (*factoryPullRequestMergeability, bool, error) {
	result := &factoryPullRequestMergeability{
		PullRequest:    pullRequest,
		HeadSHA:        pullRequest.MergeableHeadSHA,
		AllowedMethods: mergeMethodsFromNames(pullRequest.CachedAllowedMethods()),
	}
	active, err := factoryPullRequestHasActiveAutomation(db, factory, pullRequest)
	if err != nil {
		return nil, false, err
	}
	if active {
		return blockedMergeability(result, pb.FactoryPullRequestMergeability_BLOCKED_REASON_ACTIVE_RUN, mergeBlockedActiveRun), true, nil
	}
	if !pullRequest.HasCachedMergeability() {
		return result, false, nil
	}
	matchesHead, err := cachedMergeabilityMatchesHead(db, pullRequest)
	if err != nil {
		return nil, false, err
	}
	if !matchesHead {
		return result, false, nil
	}
	reason := mergeabilityBlockedReasonFromName(pullRequest.MergeBlockedReason)
	if reason == pb.FactoryPullRequestMergeability_BLOCKED_REASON_ACTIVE_RUN ||
		reason == pb.FactoryPullRequestMergeability_BLOCKED_REASON_MISSING_INTEGRATION ||
		reason == pb.FactoryPullRequestMergeability_BLOCKED_REASON_UNAVAILABLE {
		return result, false, nil
	}
	if pullRequest.Mergeable {
		if len(result.AllowedMethods) == 0 {
			return result, false, nil
		}
		result.CanMerge = true
		return result, true, nil
	}
	return blockedMergeability(result, reason, pullRequest.MergeBlockedMessage), true, nil
}

func cachedMergeabilityMatchesHead(db *gorm.DB, pullRequest *models.FactoryPullRequest) (bool, error) {
	if pullRequest.CurrentRevisionID == nil {
		return true, nil
	}
	revision, err := models.FindPullRequestRevision(db, *pullRequest.CurrentRevisionID)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(strings.TrimSpace(revision.SHA), strings.TrimSpace(pullRequest.MergeableHeadSHA)), nil
}

func mergeMethodNames(methods []pb.FactoryPullRequestMergeability_MergeMethod) string {
	names := make([]string, 0, len(methods))
	for _, method := range methods {
		switch method {
		case pb.FactoryPullRequestMergeability_MERGE_METHOD_SQUASH:
			names = append(names, "SQUASH")
		case pb.FactoryPullRequestMergeability_MERGE_METHOD_MERGE:
			names = append(names, "MERGE")
		case pb.FactoryPullRequestMergeability_MERGE_METHOD_REBASE:
			names = append(names, "REBASE")
		}
	}
	return strings.Join(names, ",")
}

func mergeMethodsFromNames(names []string) []pb.FactoryPullRequestMergeability_MergeMethod {
	methods := make([]pb.FactoryPullRequestMergeability_MergeMethod, 0, len(names))
	for _, name := range names {
		switch strings.ToUpper(strings.TrimSpace(name)) {
		case "SQUASH":
			methods = append(methods, pb.FactoryPullRequestMergeability_MERGE_METHOD_SQUASH)
		case "MERGE":
			methods = append(methods, pb.FactoryPullRequestMergeability_MERGE_METHOD_MERGE)
		case "REBASE":
			methods = append(methods, pb.FactoryPullRequestMergeability_MERGE_METHOD_REBASE)
		}
	}
	return methods
}

func mergeabilityBlockedReasonName(reason pb.FactoryPullRequestMergeability_BlockedReason) string {
	switch reason {
	case pb.FactoryPullRequestMergeability_BLOCKED_REASON_ACTIVE_RUN:
		return "ACTIVE_RUN"
	case pb.FactoryPullRequestMergeability_BLOCKED_REASON_CHECKS_UNFINISHED:
		return "CHECKS_UNFINISHED"
	case pb.FactoryPullRequestMergeability_BLOCKED_REASON_CHECK_FAILED:
		return "CHECK_FAILED"
	case pb.FactoryPullRequestMergeability_BLOCKED_REASON_DRAFT:
		return "DRAFT"
	case pb.FactoryPullRequestMergeability_BLOCKED_REASON_CONFLICTING:
		return "CONFLICTING"
	case pb.FactoryPullRequestMergeability_BLOCKED_REASON_MISSING_INTEGRATION:
		return "MISSING_INTEGRATION"
	case pb.FactoryPullRequestMergeability_BLOCKED_REASON_UNAVAILABLE:
		return "UNAVAILABLE"
	default:
		return ""
	}
}

func mergeabilityBlockedReasonFromName(name string) pb.FactoryPullRequestMergeability_BlockedReason {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "ACTIVE_RUN":
		return pb.FactoryPullRequestMergeability_BLOCKED_REASON_ACTIVE_RUN
	case "CHECKS_UNFINISHED":
		return pb.FactoryPullRequestMergeability_BLOCKED_REASON_CHECKS_UNFINISHED
	case "CHECK_FAILED":
		return pb.FactoryPullRequestMergeability_BLOCKED_REASON_CHECK_FAILED
	case "DRAFT":
		return pb.FactoryPullRequestMergeability_BLOCKED_REASON_DRAFT
	case "CONFLICTING":
		return pb.FactoryPullRequestMergeability_BLOCKED_REASON_CONFLICTING
	case "MISSING_INTEGRATION":
		return pb.FactoryPullRequestMergeability_BLOCKED_REASON_MISSING_INTEGRATION
	case "UNAVAILABLE":
		return pb.FactoryPullRequestMergeability_BLOCKED_REASON_UNAVAILABLE
	default:
		return pb.FactoryPullRequestMergeability_BLOCKED_REASON_UNSPECIFIED
	}
}

func blockedMergeability(
	result *factoryPullRequestMergeability,
	reason pb.FactoryPullRequestMergeability_BlockedReason,
	message string,
) *factoryPullRequestMergeability {
	result.CanMerge = false
	result.BlockedReason = reason
	result.Message = message
	return result
}

func factoryPullRequestHasActiveAutomation(db *gorm.DB, factory *models.Factory, pullRequest *models.FactoryPullRequest) (bool, error) {
	if pullRequest.ActiveMutationRunID != nil {
		return true, nil
	}
	return workOrderHasActiveRun(db, factory, pullRequest.WorkOrderID)
}

func workOrderHasActiveRun(db *gorm.DB, factory *models.Factory, workOrderID uuid.UUID) (bool, error) {
	order, err := factory.FindWorkOrder(db, workOrderID)
	if err != nil {
		return false, err
	}
	_, err = order.FindActiveLineDispatch(db)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

func isConflictingPullRequest(pullRequest *github.PullRequest) bool {
	if pullRequest == nil {
		return false
	}
	if pullRequest.Mergeable != nil && !pullRequest.GetMergeable() {
		return true
	}
	return strings.EqualFold(pullRequest.GetMergeableState(), "dirty")
}

type pullRequestCheckEvaluation struct {
	unfinished   bool
	failed       bool
	failedChecks []string
}

func (e *pullRequestCheckEvaluation) merge(other pullRequestCheckEvaluation) {
	e.unfinished = e.unfinished || other.unfinished
	e.failed = e.failed || other.failed
	for _, name := range other.failedChecks {
		e.failedChecks = appendUniqueCheckName(e.failedChecks, name)
	}
}

func appendUniqueCheckName(names []string, name string) []string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || slices.Contains(names, trimmed) {
		return names
	}
	return append(names, trimmed)
}

func formatFailedChecksMessage(provider string, failedChecks []string) string {
	providerName := strings.TrimSpace(provider)
	switch len(failedChecks) {
	case 0:
		if providerName == "" {
			return mergeBlockedCheckFailed
		}
		return fmt.Sprintf("A %s check failed.", providerName)
	case 1:
		if providerName == "" {
			return fmt.Sprintf("Check failed: %s.", failedChecks[0])
		}
		return fmt.Sprintf("%s check failed: %s.", providerName, failedChecks[0])
	case 2:
		if providerName == "" {
			return fmt.Sprintf("2 checks failed: %s, %s.", failedChecks[0], failedChecks[1])
		}
		return fmt.Sprintf("2 %s checks failed: %s, %s.", providerName, failedChecks[0], failedChecks[1])
	default:
		remaining := len(failedChecks) - 2
		if providerName == "" {
			return fmt.Sprintf("%d checks failed: %s, %s, and %d more.", len(failedChecks), failedChecks[0], failedChecks[1], remaining)
		}
		return fmt.Sprintf("%d %s checks failed: %s, %s, and %d more.", len(failedChecks), providerName, failedChecks[0], failedChecks[1], remaining)
	}
}

func evaluatePullRequestChecks(
	ctx context.Context,
	client factoryGitHubAPI,
	repository string,
	sha string,
) (pullRequestCheckEvaluation, error) {
	if sha == "" {
		return pullRequestCheckEvaluation{unfinished: true}, nil
	}

	eval, err := evaluateCombinedStatuses(ctx, client, repository, sha)
	if err != nil {
		return pullRequestCheckEvaluation{}, err
	}

	checkRuns, err := evaluateCheckRuns(ctx, client, repository, sha)
	if err != nil {
		return pullRequestCheckEvaluation{}, err
	}
	eval.merge(checkRuns)
	return eval, nil
}

func evaluateCombinedStatuses(
	ctx context.Context,
	client factoryGitHubAPI,
	repository string,
	sha string,
) (pullRequestCheckEvaluation, error) {
	opts := &github.ListOptions{PerPage: 100}
	var eval pullRequestCheckEvaluation
	for {
		combined, response, err := client.GetCombinedStatus(ctx, repository, sha, opts)
		if err != nil {
			return pullRequestCheckEvaluation{}, fmt.Errorf("get combined status: %w", err)
		}
		eval.merge(combinedStatusGate(combined))
		if response == nil || response.NextPage == 0 {
			return eval, nil
		}
		opts.Page = response.NextPage
	}
}

func evaluateCheckRuns(
	ctx context.Context,
	client factoryGitHubAPI,
	repository string,
	sha string,
) (pullRequestCheckEvaluation, error) {
	opts := &github.ListCheckRunsOptions{
		Filter:      github.Ptr("latest"),
		ListOptions: github.ListOptions{PerPage: 100},
	}
	var eval pullRequestCheckEvaluation
	for {
		checks, response, err := client.ListCheckRunsForRef(ctx, repository, sha, opts)
		if err != nil {
			return pullRequestCheckEvaluation{}, fmt.Errorf("list check runs: %w", err)
		}
		eval.merge(checkRunGate(checks))
		if response == nil || response.NextPage == 0 {
			return eval, nil
		}
		opts.Page = response.NextPage
	}
}

func combinedStatusGate(combined *github.CombinedStatus) pullRequestCheckEvaluation {
	if combined == nil {
		return pullRequestCheckEvaluation{}
	}
	// GitHub sets combined state to "pending" when the commit has no statuses.
	// That rollup is not an unfinished check.
	if len(combined.Statuses) == 0 {
		return pullRequestCheckEvaluation{}
	}
	stateUnfinished, stateFailed := classifyCommitStatus(combined.GetState())
	eval := pullRequestCheckEvaluation{
		unfinished: stateUnfinished,
		failed:     stateFailed,
	}
	for _, status := range combined.Statuses {
		if status == nil {
			continue
		}
		statusUnfinished, statusFailed := classifyCommitStatus(status.GetState())
		eval.unfinished = eval.unfinished || statusUnfinished
		if statusFailed {
			eval.failed = true
			eval.failedChecks = appendUniqueCheckName(eval.failedChecks, status.GetContext())
		}
	}
	return eval
}

func classifyCommitStatus(state string) (unfinished bool, failed bool) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "", "success":
		return false, false
	case "pending":
		return true, false
	case "failure", "error":
		return false, true
	default:
		return true, false
	}
}

func checkRunGate(results *github.ListCheckRunsResults) pullRequestCheckEvaluation {
	if results == nil {
		return pullRequestCheckEvaluation{}
	}
	var eval pullRequestCheckEvaluation
	for _, run := range results.CheckRuns {
		if run == nil {
			continue
		}
		runUnfinished, runFailed := classifyCheckRun(run)
		eval.unfinished = eval.unfinished || runUnfinished
		if runFailed {
			eval.failed = true
			eval.failedChecks = appendUniqueCheckName(eval.failedChecks, run.GetName())
		}
	}
	return eval
}

func classifyCheckRun(run *github.CheckRun) (unfinished bool, failed bool) {
	if !strings.EqualFold(run.GetStatus(), "completed") {
		return true, false
	}
	switch strings.ToLower(strings.TrimSpace(run.GetConclusion())) {
	case "success", "neutral", "skipped":
		return false, false
	case "failure", "error", "timed_out", "action_required", "cancelled", "canceled":
		return false, true
	default:
		return true, false
	}
}

func allowedMergeMethods(repository *github.Repository) []pb.FactoryPullRequestMergeability_MergeMethod {
	if repository == nil {
		return nil
	}
	methods := make([]pb.FactoryPullRequestMergeability_MergeMethod, 0, 3)
	if repository.AllowSquashMerge == nil || repository.GetAllowSquashMerge() {
		methods = append(methods, pb.FactoryPullRequestMergeability_MERGE_METHOD_SQUASH)
	}
	if repository.AllowMergeCommit == nil || repository.GetAllowMergeCommit() {
		methods = append(methods, pb.FactoryPullRequestMergeability_MERGE_METHOD_MERGE)
	}
	if repository.AllowRebaseMerge == nil || repository.GetAllowRebaseMerge() {
		methods = append(methods, pb.FactoryPullRequestMergeability_MERGE_METHOD_REBASE)
	}
	return methods
}

func (m *factoryPullRequestMergeability) proto() *pb.FactoryPullRequestMergeability {
	if m == nil {
		return &pb.FactoryPullRequestMergeability{}
	}
	return &pb.FactoryPullRequestMergeability{
		CanMerge:       m.CanMerge,
		BlockedReason:  m.BlockedReason,
		Message:        m.Message,
		AllowedMethods: m.AllowedMethods,
		HeadSha:        m.HeadSHA,
	}
}
