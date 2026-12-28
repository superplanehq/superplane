package factories

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/factories/vcs"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/datadog"
	ghcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	ghdependabot "github.com/superplanehq/superplane/pkg/integrations/github/dependabot"
	"github.com/superplanehq/superplane/pkg/integrations/jira"
	"github.com/superplanehq/superplane/pkg/integrations/sentry"
	"github.com/superplanehq/superplane/pkg/models"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

const (
	intakeConnectFirstMessage      = "Connect this intake first."
	intakeCouldNotLoadItemsMessage = "SuperPlane could not load items from this intake."
	linearIssueFilesMessage        = "SuperPlane could not store the Linear files. Try the import again."
)

func factoryErrorToStatus(err error, internalMessage string) error {
	if _, _, ok := grpcerrors.HandlerStatus(err); ok {
		return err
	}
	if grpcerrors.Code(err) != codes.Unknown {
		return err
	}

	var busy *models.CodexConnectionBusyError
	if errors.As(err, &busy) {
		return grpcerrors.Conflict(err, busy.Error())
	}

	var datadogAPIErr *datadog.APIError
	if errors.As(err, &datadogAPIErr) {
		return grpcerrors.FailedPrecondition(err, datadogAPIErr.Error())
	}

	var stageAutomationErr *models.FactoryLineStageAutomationError
	if errors.As(err, &stageAutomationErr) {
		return grpcerrors.FailedPrecondition(err, stageAutomationErr.Error())
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "40P01") {
		return grpcerrors.Conflict(err, "The task is busy. Try again.")
	}

	switch {
	case errors.Is(err, models.ErrTaskChatActionClosed),
		errors.Is(err, models.ErrTaskChatActionExpired),
		errors.Is(err, models.ErrTaskChatQuestionClosed):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, models.ErrTaskChatChoiceRequired):
		return grpcerrors.InvalidArgument(err, err.Error())
	case errors.Is(err, models.ErrTaskLabelsDisabled):
		return grpcerrors.NotFound(err, err.Error())
	case errors.Is(err, models.ErrTaskLabelMembersChanged):
		return grpcerrors.Conflict(err, "Label assignments changed. Try again.")
	case errors.Is(err, models.ErrInvalidTaskLabel):
		return grpcerrors.InvalidArgument(err, err.Error())
	case errors.Is(err, models.ErrFactoryCodexAssignmentModeInvalid), errors.Is(err, models.ErrFactoryCodexAssignmentMembersInvalid):
		return grpcerrors.InvalidArgument(err, err.Error())
	case errors.Is(err, errCodexConnectionRequired):
		return grpcerrors.FailedPreconditionWithReason("Connect your Codex account to take ownership of this task.", "CODEX_CONNECTION_REQUIRED")
	case errors.Is(err, errCursorConnectionRequired):
		return grpcerrors.FailedPreconditionWithReason("Connect Grok Build and refresh your models to take ownership of this task.", "CURSOR_CONNECTION_REQUIRED")
	case errors.Is(err, errClaudeConnectionRequired):
		return grpcerrors.FailedPreconditionWithReason("Connect your Claude subscription to take ownership of this task.", "CLAUDE_CONNECTION_REQUIRED")
	case errors.Is(err, billing.ErrPaymentMethodRequired):
		return grpcerrors.FailedPrecondition(err, "Add a payment method before you complete workspace setup.")
	case errors.Is(err, billing.ErrHostedCreditEmpty):
		return grpcerrors.FailedPrecondition(err, models.SuperPlaneRunnerNoCreditMessage+" Add hosted credit to continue.")
	case errors.Is(err, billing.ErrHostedSubscriptionRequired), errors.Is(err, billing.ErrHostedPaymentPastDue), errors.Is(err, billing.ErrHostedSubscriptionPaused):
		return grpcerrors.FailedPrecondition(err, models.SuperPlaneRunnerReadinessMessage(err))
	case errors.Is(err, models.ErrSubscriptionModelUnavailable), errors.Is(err, models.ErrSubscriptionOwnerRequired), errors.Is(err, models.ErrSubscriptionOwnerInvalid), errors.Is(err, models.ErrSubscriptionOwnerBusy), errors.Is(err, models.ErrSubscriptionTaskAssociation):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, models.ErrCursorMemberIneligible), errors.Is(err, models.ErrCursorFeatureDisabled), errors.Is(err, models.ErrCursorRunIneligible), errors.Is(err, models.ErrCursorRunConnection), errors.Is(err, models.ErrCursorCatalogRefreshRequired), errors.Is(err, models.ErrCursorModelChoiceRequired):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, models.ErrBYOKAccessDenied):
		return grpcerrors.PermissionDenied(err, err.Error())
	case errors.Is(err, models.ErrFactoryNameAlreadyExists):
		return grpcerrors.AlreadyExists(err, "factory with the same name already exists")
	case errors.Is(err, models.ErrFactoryNameRequired):
		return grpcerrors.InvalidArgument(err, "factory name is required")
	case errors.Is(err, models.ErrFactoryKeyRequired):
		return grpcerrors.InvalidArgument(err, "workspace key is required")
	case errors.Is(err, models.ErrFactoryKeyInvalid):
		return grpcerrors.InvalidArgument(err, "workspace key must be 2 to 5 uppercase letters")
	case errors.Is(err, models.ErrFactoryKeyAlreadyExists):
		return grpcerrors.AlreadyExists(err, "workspace key already exists in this organization")
	case errors.Is(err, models.ErrFactoryNotFound):
		return grpcerrors.NotFound(err, "factory not found")
	case errors.Is(err, models.ErrFactoryHostedSpendBudgetNegative):
		return grpcerrors.InvalidArgument(err, "hosted spend limit cannot be negative")
	case errors.Is(err, models.ErrFactoryOnboardingNotComplete):
		return grpcerrors.FailedPrecondition(err, "finish workspace setup before you change visibility")
	case errors.Is(err, models.ErrModelNotInParentList):
		return grpcerrors.InvalidArgument(err, "model is not in the parent selected-model list")
	case errors.Is(err, models.ErrFactoryOnboardingInvalidIssuesSource):
		return grpcerrors.InvalidArgument(err, "invalid issues source")
	case errors.Is(err, models.ErrFactoryOnboardingInvalidAgentHarness):
		return grpcerrors.InvalidArgument(err, "invalid agent harness")
	case errors.Is(err, models.ErrFactoryOnboardingInvalidIntegrationID):
		return grpcerrors.InvalidArgument(err, "invalid integration id")
	case errors.Is(err, models.ErrFactoryOnboardingInvalidAppID):
		return grpcerrors.InvalidArgument(err, "invalid provisioned app id")
	case errors.Is(err, models.ErrFactoryOnboardingInvalidLineID):
		return grpcerrors.InvalidArgument(err, "invalid provisioned line id")
	case errors.Is(err, models.ErrFactoryOnboardingInvalidVCSProvider):
		return grpcerrors.InvalidArgument(err, "invalid version control provider")
	case errors.Is(err, models.ErrFactoryOnboardingInvalidRepository):
		return grpcerrors.InvalidArgument(err, "repository must use the owner/name format")
	case errors.Is(err, models.ErrFactoryOnboardingVCSIntegrationRequired):
		return grpcerrors.InvalidArgument(err, "version control integration is required to complete onboarding")
	case errors.Is(err, models.ErrFactoryOnboardingAgentIntegrationRequired):
		return grpcerrors.InvalidArgument(err, "agent integration or hosted credit is required to complete onboarding")
	case errors.Is(err, models.ErrFactoryOnboardingHostedAgentUnavailable):
		return grpcerrors.InvalidArgument(err, "agent integration or SuperPlane-hosted models are required to complete onboarding")
	case errors.Is(err, models.ErrFactoryOnboardingAppRepositoryRequired):
		return grpcerrors.InvalidArgument(err, "app repository is required to complete onboarding")
	case errors.Is(err, models.ErrFactoryOnboardingBacklogRepoRequired):
		return grpcerrors.InvalidArgument(err, "backlog repository is required to complete onboarding")
	case errors.Is(err, models.ErrFactoryOnboardingIssuesSourceRequired):
		return grpcerrors.InvalidArgument(err, "issues source is required to complete onboarding")
	case errors.Is(err, models.ErrFactoryOnboardingAgentHarnessRequired):
		return grpcerrors.InvalidArgument(err, "agent harness is required to complete onboarding")
	case errors.Is(err, models.ErrFactoryOnboardingAppIDRequired):
		return grpcerrors.InvalidArgument(err, "provisioned app id is required to complete onboarding")
	case errors.Is(err, models.ErrFactoryOnboardingLineIDRequired):
		return grpcerrors.InvalidArgument(err, "provisioned line id is required to complete onboarding")
	case errors.Is(err, models.ErrFactoryWorkOrderNotFound):
		return grpcerrors.NotFound(err, "work order not found")
	case errors.Is(err, models.ErrFactoryLineNotFound):
		return grpcerrors.NotFound(err, "factory line not found")
	case errors.Is(err, models.ErrFactoryLineNameAlreadyExists):
		return grpcerrors.AlreadyExists(err, "factory line with the same name already exists")
	case errors.Is(err, models.ErrFactoryWorkOrderNotDispatchable):
		return grpcerrors.FailedPrecondition(err, "work order cannot be dispatched in its current state")
	case errors.Is(err, models.ErrFactoryWorkOrderInvalidState):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, models.ErrFactoryWorkOrderLineDispatchActive):
		return grpcerrors.FailedPrecondition(err, "work order already has an active line dispatch")
	case errors.Is(err, models.ErrFactoryLineHasNoSteps):
		return grpcerrors.FailedPrecondition(err, "factory line has no steps")
	case errors.Is(err, models.ErrFactoryLineStepOutOfRange):
		return grpcerrors.InvalidArgument(err, "factory line step index is out of range")
	case errors.Is(err, models.ErrFactoryLineStepNotOnRun):
		return grpcerrors.FailedPrecondition(err, "factory line step entrypoint must use the onRun trigger")
	case errors.Is(err, models.ErrFactoryWorkOrderArtifactInvalid):
		return grpcerrors.InvalidArgument(err, err.Error())
	case errors.Is(err, models.ErrFactoryWorkOrderArtifactNotFound):
		return grpcerrors.NotFound(err, "artifact not found")
	case errors.Is(err, models.ErrFactoryIntakeNotFound):
		return grpcerrors.NotFound(err, "factory intake not found")
	case errors.Is(err, models.ErrFactoryIntakeSourceInvalid):
		return grpcerrors.InvalidArgument(err, "intake source is not supported")
	case errors.Is(err, models.ErrFactoryIntakeCanvasInUse):
		return grpcerrors.AlreadyExists(err, "canvas already implements an intake")
	case errors.Is(err, models.ErrFactoryIntakeCanvasRequired):
		return grpcerrors.InvalidArgument(err, "intake canvas is required")
	case errors.Is(err, models.ErrFactoryPRFeedbackHandlerNotFound):
		return grpcerrors.NotFound(err, "factory PR feedback handler not found")
	case errors.Is(err, models.ErrFactoryPRFeedbackHandlerSubjectInvalid):
		return grpcerrors.InvalidArgument(err, "PR feedback handler subject is not supported")
	case errors.Is(err, models.ErrFactoryPRFeedbackHandlerSourceInvalid):
		return grpcerrors.InvalidArgument(err, "PR feedback handler source is not supported")
	case errors.Is(err, models.ErrFactoryPRFeedbackHandlerCanvasInUse):
		return grpcerrors.AlreadyExists(err, "canvas already implements a PR feedback handler")
	case errors.Is(err, models.ErrFactoryPRFeedbackHandlerCanvasRequired):
		return grpcerrors.InvalidArgument(err, "PR feedback handler canvas is required")
	case errors.Is(err, models.ErrFactoryPullRequestNotFound):
		return grpcerrors.NotFound(err, "factory pull request not found")
	case errors.Is(err, models.ErrFactoryPullRequestInvalid):
		return grpcerrors.InvalidArgument(err, err.Error())
	case errors.Is(err, models.ErrFactoryPullRequestRepositoryNotInWorkspace):
		return grpcerrors.InvalidArgument(err, errPullRequestRepositoryNotInWorkspace)
	case errors.Is(err, models.ErrFactoryPullRequestActivityNotFound):
		return grpcerrors.NotFound(err, "pull request activity not found")
	case errors.Is(err, models.ErrFactoryPullRequestFixesNotPaused):
		return grpcerrors.FailedPrecondition(err, "Automatic fixes are not paused for this pull request.")
	case errors.Is(err, models.ErrFactoryPullRequestAlreadyExists):
		return grpcerrors.AlreadyExists(err, "factory pull request already exists")
	case errors.Is(err, models.ErrFactoryPullRequestRunAlreadyLinked):
		return grpcerrors.FailedPrecondition(err, "run is already linked to a different pull request")
	case errors.Is(err, models.ErrFactoryPullRequestLookupIncomplete):
		return grpcerrors.InvalidArgument(err, "pull request lookup is incomplete")
	case errors.Is(err, errFactoryGitHubNotConnected):
		return grpcerrors.FailedPrecondition(err, "GitHub is not connected.")
	case errors.Is(err, errFactoryBitbucketNotConnected):
		return grpcerrors.FailedPrecondition(err, "Bitbucket is not connected.")
	case errors.Is(err, errCannotCloseBitbucketPullRequest):
		return grpcerrors.FailedPrecondition(err, "SuperPlane cannot close a Bitbucket pull request.")
	case errors.Is(err, vcs.ErrNotSupported):
		return grpcerrors.FailedPrecondition(err, "SuperPlane does not support this for Bitbucket.")
	case errors.Is(err, errCannotClosePullRequest):
		return grpcerrors.FailedPrecondition(err, joinedErrorMessage(err, "SuperPlane could not close a previous pull request."))
	case errors.Is(err, errWorkOrderNotClosedForBacklog):
		return grpcerrors.FailedPrecondition(err, "Only a closed task can move to the Backlog.")
	case errors.Is(err, errFactoryPullRequestProviderMismatch):
		return grpcerrors.FailedPrecondition(err, "The pull request provider must match the workspace Git host.")
	case errors.Is(err, errFactoryPullRequestNotOpen):
		return grpcerrors.FailedPrecondition(err, "The pull request is not open.")
	case errors.Is(err, models.ErrFactoryPlanningSessionNotFound):
		return grpcerrors.NotFound(err, "planning session not found")
	case errors.Is(err, models.ErrFactoryPlanningSessionInvalid):
		return grpcerrors.InvalidArgument(err, err.Error())
	case errors.Is(err, models.ErrFactoryPlanningSessionEnded):
		return grpcerrors.FailedPrecondition(err, "planning session has ended")
	case errors.Is(err, models.ErrFactoryPlanningSessionNoDraft):
		return grpcerrors.FailedPrecondition(err, "planning session has no draft")
	case errors.Is(err, models.ErrFactorySystemSkillRequired):
		return grpcerrors.FailedPrecondition(err, "Only system skills can be restored.")
	case errors.Is(err, models.ErrFactorySystemSkillProtected):
		return grpcerrors.FailedPrecondition(err, "System skills cannot be deleted, renamed, or disabled.")
	case errors.Is(err, models.ErrFactoryAgentResourceNotFound):
		return grpcerrors.NotFound(err, "agent resource not found")
	case errors.Is(err, models.ErrFactoryAgentResourceKindInvalid):
		return grpcerrors.InvalidArgument(err, "agent resource kind is not valid")
	case errors.Is(err, models.ErrFactoryAgentResourceNameInvalid):
		return grpcerrors.InvalidArgument(err, "name must be lowercase letters, digits, and dashes")
	case errors.Is(err, models.ErrFactoryAgentResourceNameReserved):
		return grpcerrors.InvalidArgument(err, "the name superplane is reserved")
	case errors.Is(err, models.ErrFactoryAgentResourceNameSetupReserved):
		return grpcerrors.InvalidArgument(err, "the name setup is reserved for setup commands")
	case errors.Is(err, models.ErrFactoryAgentResourceNameTaken):
		return grpcerrors.AlreadyExists(err, "an agent resource with this name already exists")
	case errors.Is(err, models.ErrFactoryAgentResourceURLTaken):
		return grpcerrors.AlreadyExists(err, "This MCP server is already connected.")
	case errors.Is(err, models.ErrFactoryAgentResourceAuthInvalid):
		return grpcerrors.InvalidArgument(err, "auth must be headers or oauth")
	case errors.Is(err, models.ErrFactoryAgentResourceURLRequired):
		return grpcerrors.InvalidArgument(err, "MCP URL is required")
	case errors.Is(err, models.ErrFactoryAgentResourceHeaderInvalid):
		return grpcerrors.InvalidArgument(err, "each header needs a name, secret, and key")
	case errors.Is(err, models.ErrFactoryAgentResourceKindNotSupported):
		return grpcerrors.FailedPrecondition(err, "GitHub skill packages are not available yet")
	case errors.Is(err, models.ErrFactoryAgentResourceMarkdownRequired):
		return grpcerrors.InvalidArgument(err, "SKILL.md content is required")
	case errors.Is(err, models.ErrFactoryAgentResourceMarkdownTooLarge):
		return grpcerrors.InvalidArgument(err, "SKILL.md must be 64 KiB or smaller")
	case errors.Is(err, models.ErrFactoryAgentResourceMCPCapReached):
		return grpcerrors.FailedPrecondition(err, "this workspace already has 20 enabled MCP connections")
	case errors.Is(err, models.ErrFactoryAgentResourceCommandsRequired):
		return grpcerrors.InvalidArgument(err, "setup commands are required")
	case errors.Is(err, models.ErrFactoryAgentResourceCommandTooLarge):
		return grpcerrors.InvalidArgument(err, "setup commands must be 32 KiB or smaller")
	case errors.Is(err, models.ErrFactoryAgentResourceTooManyCommands):
		return grpcerrors.InvalidArgument(err, "use at most 100 setup commands")
	case errors.Is(err, models.ErrFactoryAgentResourceRepositoryRequired):
		return grpcerrors.InvalidArgument(err, "repository is required")
	case errors.Is(err, models.ErrFactoryAgentResourceRepositoryInvalid):
		return grpcerrors.InvalidArgument(err, "repository must use the owner/name format")
	case errors.Is(err, models.ErrFactoryAgentResourceRefInvalid):
		return grpcerrors.InvalidArgument(err, "branch name is not valid")
	case errors.Is(err, models.ErrFactoryAgentResourceAccessInvalid):
		return grpcerrors.InvalidArgument(err, "access must be write or read")
	case errors.Is(err, models.ErrFactoryAgentResourceRepositoryTaken):
		return grpcerrors.AlreadyExists(err, "this repository is already added")
	case errors.Is(err, models.ErrFactoryAgentResourceContextRepoCapReached):
		return grpcerrors.FailedPrecondition(err, "this workspace already has 20 context repositories")
	case errors.Is(err, errFactoryAgentResourceNotConnected):
		return grpcerrors.FailedPrecondition(err, "Connect this MCP server first.")
	case errors.Is(err, errListMCPTools):
		return grpcerrors.FailedPrecondition(err, "SuperPlane could not load the tools. Try again.")
	case errors.Is(err, models.ErrSelectableLLMModelIncomplete):
		return grpcerrors.InvalidArgument(err, "Select a model from the list.")
	case errors.Is(err, models.ErrSelectableLLMModelNotAllowed):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, ghdependabot.ErrAlertsDisabled):
		return grpcerrors.FailedPrecondition(err, ghdependabot.AlertsDisabledMessage)
	case errors.Is(err, ghdependabot.ErrAlertsUnreadable):
		return grpcerrors.FailedPrecondition(err, ghdependabot.AlertsUnreadableMessage)
	case errors.Is(err, errIntakeNotConnected):
		return grpcerrors.FailedPrecondition(err, intakeConnectFirstMessage)
	case errors.Is(err, errIntakeConnectionBroken):
		return grpcerrors.FailedPrecondition(err, joinedErrorMessage(err, intakeConnectFirstMessage))
	case errors.Is(err, errIntakeSearchUnsupported):
		return grpcerrors.FailedPrecondition(err, "This intake cannot search items yet.")
	case errors.Is(err, errIntakeRefreshUnsupported):
		return grpcerrors.FailedPrecondition(err, "Add a readable intake before you refresh the backlog.")
	case errors.Is(err, errIntakeItemNotFound):
		return grpcerrors.NotFound(err, "intake item not found")
	case errors.Is(err, errLinearIssueFiles):
		return grpcerrors.FailedPrecondition(err, linearIssueFilesMessage)
	case errors.Is(err, datadog.ErrErrorTrackingForbidden):
		return grpcerrors.FailedPrecondition(err, datadog.ErrorTrackingForbiddenMessage)
	case errors.Is(err, models.ErrFileNotFound):
		return grpcerrors.NotFound(err, "file not found")
	case errors.Is(err, models.ErrFileNotReady), errors.Is(err, models.ErrFileForeignReference), errors.Is(err, models.ErrFileInvalid), errors.Is(err, models.ErrFileContentType):
		return grpcerrors.InvalidArgument(err, err.Error())
	case errors.Is(err, models.ErrFileQuotaExceeded):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, errFactoryAutomationReserved):
		return grpcerrors.FailedPrecondition(err, "This canvas belongs to a factory intake, line, backlog, or PR feedback handler.")
	case errors.Is(err, errWorkspaceSkillsDisabled):
		return grpcerrors.FailedPrecondition(err, "Workspace skills are not enabled for this organization.")
	case errors.Is(err, errSuperPlaneMCPServerDisabled):
		return grpcerrors.FailedPrecondition(err, "MCP Server is not enabled for this organization.")
	case errors.Is(err, models.ErrMCPOAuthRefreshNotFound):
		return grpcerrors.NotFound(err, "MCP client not found")
	case errors.Is(err, errInvalidArgument):
		return grpcerrors.InvalidArgument(err, err.Error())
	case errors.Is(err, models.ErrFactoryWorkOrderCheckOwned):
		return grpcerrors.FailedPrecondition(err, err.Error()+"; use another key")
	case errors.Is(err, models.ErrFactoryWorkOrderCheckInvalid):
		return grpcerrors.InvalidArgument(err, err.Error())
	case errors.Is(err, gorm.ErrRecordNotFound):
		return grpcerrors.NotFound(err, "resource not found")
	case errors.Is(err, models.ErrCodexConnectionNotFound):
		return grpcerrors.NotFound(err, "ChatGPT subscription connection not found")
	case errors.Is(err, models.ErrCodexConnectionNotEligible):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, models.ErrCodexConnectionNotReady):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, models.ErrCodexConnectionStale):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, models.ErrCodexConnectionActive):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, models.ErrCodexConnectionUnavailable):
		return grpcerrors.FailedPrecondition(err, err.Error())
	default:
		return grpcerrors.Internal(err, internalMessage)
	}
}

var errInvalidArgument = errors.New("invalid argument")
var errCodexConnectionRequired = errors.New("connect your Codex account to continue")
var errClaudeConnectionRequired = errors.New("connect your Claude subscription to continue")
var errCursorConnectionRequired = errors.New("connect Grok Build and refresh your models to continue")

// subscriptionConnectionRequired asks the caller to connect the workspace
// subscription provider.
func subscriptionConnectionRequired(provider models.SubscriptionProvider) error {
	if provider == models.SubscriptionProviderCursor {
		return errCursorConnectionRequired
	}
	if provider == models.SubscriptionProviderClaude {
		return errClaudeConnectionRequired
	}
	return errCodexConnectionRequired
}

var errFactoryAutomationReserved = errors.New("factory automation is reserved")
var errFactoryAgentResourceNotConnected = errors.New("connect this MCP server first")
var errListMCPTools = errors.New("could not list MCP tools")
var errMCPConnectionChanged = errors.New("mcp connection changed before tool defaults were saved")
var errWorkspaceSkillsDisabled = errors.New("workspace skills are not enabled")
var errSuperPlaneMCPServerDisabled = errors.New("superplane MCP server is not enabled")
var errCannotCloseBitbucketPullRequest = errors.New("cannot close a bitbucket pull request")
var errCannotClosePullRequest = errors.New("could not close a previous pull request")
var errWorkOrderNotClosedForBacklog = errors.New("only a closed task can move to the backlog")

func intakeErrorToStatus(err error, internalMessage string) error {
	if message, ok := liveIntakeClientRefusalMessage(err); ok {
		return grpcerrors.FailedPrecondition(err, message)
	}
	return factoryErrorToStatus(err, internalMessage)
}

func liveIntakeClientRefusalMessage(err error) (string, bool) {
	status, ok := liveIntakeSourceStatus(err)
	if !ok {
		return "", false
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return intakeConnectFirstMessage, true
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return "", false
	}
	if status >= http.StatusBadRequest && status < http.StatusInternalServerError {
		return intakeCouldNotLoadItemsMessage, true
	}
	return "", false
}

func liveIntakeSourceStatus(err error) (int, bool) {
	if status := ghcommon.StatusCode(err); status != 0 {
		return status, true
	}
	var jiraErr *jira.APIError
	if errors.As(err, &jiraErr) {
		return jiraErr.StatusCode, true
	}
	if status, ok := sentry.StatusCode(err); ok {
		return status, true
	}
	return 0, false
}

func invalidArgument(message string) error {
	return errors.Join(errInvalidArgument, errors.New(message))
}

func joinedErrorMessage(err error, fallback string) string {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return fallback
	}
	inner := joined.Unwrap()
	if len(inner) == 0 {
		return fallback
	}
	message := inner[len(inner)-1].Error()
	if message == "" {
		return fallback
	}
	return message
}
