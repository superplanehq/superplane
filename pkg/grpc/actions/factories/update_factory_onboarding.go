package factories

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func UpdateFactoryOnboarding(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.UpdateFactoryOnboardingRequest,
) (*pb.UpdateFactoryOnboardingResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory onboarding")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory onboarding")
	}
	var wasComplete bool

	patch, err := factoryOnboardingPatchFromRequest(req)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory onboarding")
	}
	setOnboardingVCSProvider(db, orgID, &patch)
	patch, err = verifiedOnboardingDefaultBranch(ctx, deps, db, orgID, organizationID, factory, patch)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory onboarding")
	}

	if err := rejectVCSProviderChange(factory, patch); err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory onboarding")
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		if err := factory.LockForUpdate(tx); err != nil {
			return err
		}
		wasComplete = factory.IsOnboardingComplete()
		// Keep the saved source so first apply can reject it if it is no longer available.
		if factory.IsAwaitingFirstApply() && !req.GetComplete() && !updatesOnboardingModelSettings(req, patch) {
			return factory.UpdateOnboarding(tx, patch)
		}
		if err := setOnboardingSubscriptionChoice(tx, factory, &patch); err != nil {
			return err
		}
		config, err := factory.OnboardingConfigAfter(patch)
		if err != nil {
			return err
		}
		if config.AgentIntegrationID != "" && (patch.AgentIntegrationID != nil || patch.AgentHarness != nil || req.GetComplete()) {
			if err := requireOnboardingAgentBYOK(tx, orgID, config.AgentIntegrationID); err != nil {
				return err
			}
		}
		if req.GetComplete() && !wasComplete && billing.Enabled() {
			if err := billing.AssertOrganizationPlanAllowsRuns(tx, orgID); err != nil {
				return err
			}
			if err := billing.AssertOrganizationPaymentMethod(tx, orgID); err != nil {
				return err
			}
		}
		if !wasComplete || patch.CodexAssignmentMode != nil || patch.CodexAssignmentMemberIDs != nil {
			if err := requireWorkspaceSubscriptionAccess(tx, orgID, config.SubscriptionProvider()); err != nil {
				return err
			}
		}
		if patch.CodexAssignmentMode != nil || patch.CodexAssignmentMemberIDs != nil {
			if err := validateCodexAssignmentSettings(tx, factory, config); err != nil {
				return err
			}
		}
		if !wasComplete && config.CodexSubscription {
			ownerID, err := onboardingSubscriptionOwner(ctx, tx, factory, config, req.DefaultOwnerId)
			if err != nil {
				return err
			}
			changedCursorOwner := config.SubscriptionProvider() == models.SubscriptionProviderCursor && ownerID != config.CodexDefaultOwnerID
			if req.GetCodexSubscription() || config.CodexDefaultOwnerID == "" || changedCursorOwner {
				patch.CodexDefaultOwnerID = &ownerID
				config.CodexDefaultOwnerID = ownerID
				if _, err := replaceSubscriptionIntakeOwners(tx, factory, uuid.MustParse(ownerID), versionOwnerID(ctx)); err != nil {
					return err
				}
			}
		}
		if !req.GetComplete() {
			return factory.UpdateOnboarding(tx, patch)
		}
		if err := validateFactoryOnboardingResources(ctx, tx, orgID, factory, config); err != nil {
			return err
		}
		if !wasComplete {
			if err := synchronizeOnboardingSubscriptionApps(ctx, tx, deps, factory, config); err != nil {
				return err
			}
			if err := ensureOnboardingDiscussionHandler(ctx, deps, organizationID, tx, factory, patch, config); err != nil {
				return err
			}
		}
		return factory.CompleteOnboarding(tx, patch)
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory onboarding")
	}

	if err := ensureFactoryMergeabilityWebhook(ctx, db, deps, factory); err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory onboarding")
	}

	if !wasComplete && factory.IsOnboardingComplete() {
		config := factory.OnboardingConfigValue()
		captureFactoryProductEvent(
			ctx,
			db,
			factory,
			uuid.Nil,
			productanalytics.EventFactoryOnboardingCompleted,
			productanalytics.StableEventID(productanalytics.EventFactoryOnboardingCompleted, factory.ID.String()),
			productanalytics.Properties{
				"vcs_provider":  config.EffectiveVCSProvider(),
				"issues_source": config.IssuesSource,
				"agent_harness": config.AgentHarness,
			},
		)
	}

	lines, err := factory.ListLines(db)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory onboarding")
	}

	serialized, err := serializeFactoryWithLineMetrics(db, factory, lines)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory onboarding")
	}

	return &pb.UpdateFactoryOnboardingResponse{
		Factory: serialized,
	}, nil
}

const onboardingHostedOrAPIKeyRequired = "Choose hosted models or an API key during workspace setup"

func updatesOnboardingModelSettings(req *pb.UpdateFactoryOnboardingRequest, patch models.FactoryOnboardingPatch) bool {
	return patch.AgentHarness != nil || patch.AgentIntegrationID != nil || patch.CodexSubscription != nil ||
		req.DefaultOwnerId != nil || patch.CodexAssignmentMode != nil || patch.CodexAssignmentMemberIDs != nil
}

func hasOnboardingHostedDefault(tx *gorm.DB) (bool, error) {
	defaultModel, err := models.GetInstallationDefaultHostedLLMModel(tx)
	return defaultModel.IsSet(), err
}

func onboardingSubscriptionBlockedByHostedDefault(tx *gorm.DB, factory *models.Factory, provider models.SubscriptionProvider) (bool, error) {
	if factory.IsOnboardingComplete() || (provider != models.SubscriptionProviderClaude && provider != models.SubscriptionProviderCodex) {
		return false, nil
	}
	return hasOnboardingHostedDefault(tx)
}

func setOnboardingSubscriptionChoice(tx *gorm.DB, factory *models.Factory, patch *models.FactoryOnboardingPatch) error {
	if factory.IsOnboardingComplete() {
		patch.CodexSubscription = nil
		return nil
	}
	hasHostedDefault, err := hasOnboardingHostedDefault(tx.Clauses(clause.Locking{Strength: "SHARE"}))
	if err != nil {
		return err
	}
	current := factory.OnboardingConfigValue()
	unset := ""
	patch.MemberSubscriptionProvider = &unset
	harness := onboardingSubscriptionHarness(factory, *patch)
	subscriptionRequested := patch.CodexSubscription != nil && *patch.CodexSubscription
	keepSubscription := patch.CodexSubscription == nil
	cursorChoice := harness == models.FactoryOnboardingAgentHarnessCursor &&
		(subscriptionRequested || (keepSubscription && current.SubscriptionProvider() == models.SubscriptionProviderCursor))
	if hasHostedDefault && !cursorChoice {
		if subscriptionRequested {
			return invalidArgument(onboardingHostedOrAPIKeyRequired)
		}
		subscription := false
		patch.CodexSubscription = &subscription
		if factory.IsAwaitingFirstApply() && current.CodexSubscription && current.SubscriptionProvider() != models.SubscriptionProviderCursor {
			if !selectsOnboardingHostedOrAPIKey(*patch) {
				return invalidArgument(onboardingHostedOrAPIKeyRequired)
			}
			return nil
		}
		if current.CodexSubscription && patch.AgentHarness == nil {
			patch.AgentHarness = &unset
			patch.AgentIntegrationID = &unset
		}
		return nil
	}
	subscription := current.CodexSubscription
	if patch.CodexSubscription != nil {
		subscription = *patch.CodexSubscription
	}
	if subscription {
		patch.AgentHarness = &harness
		patch.AgentIntegrationID = &unset
		if harness == models.FactoryOnboardingAgentHarnessCursor {
			if !cursorChoice {
				return invalidArgument("Confirm Grok Build and select a default task owner.")
			}
			provider := string(models.SubscriptionProviderCursor)
			patch.MemberSubscriptionProvider = &provider
			if current.SubscriptionProvider() != models.SubscriptionProviderCursor && patch.CodexAssignmentMode == nil {
				patch.CodexAssignmentMode = &unset
				patch.CodexAssignmentMemberIDs = &[]string{}
			}
		}
		if harness == models.FactoryOnboardingAgentHarnessClaudeCode {
			provider := string(models.SubscriptionProviderClaude)
			patch.MemberSubscriptionProvider = &provider
		}
	}
	return nil
}

func selectsOnboardingHostedOrAPIKey(patch models.FactoryOnboardingPatch) bool {
	if patch.AgentHarness != nil && *patch.AgentHarness == models.FactoryOnboardingAgentHarnessSuperPlane {
		return true
	}
	return (patch.AgentHarness == nil || *patch.AgentHarness != "") &&
		patch.AgentIntegrationID != nil && strings.TrimSpace(*patch.AgentIntegrationID) != ""
}

func requireOnboardingAgentBYOK(tx *gorm.DB, orgID uuid.UUID, integrationID string) error {
	integration, err := findReadyOnboardingIntegration(tx, orgID, integrationID)
	if err != nil {
		return err
	}
	provider := ""
	if integration.AppName == models.CustomLLMAppName {
		provider = models.UsageProviderCustom
	}
	return models.RequireOrganizationBYOKAccess(tx, orgID, provider)
}

// Older setup requests omit the harness for ChatGPT subscriptions.
func onboardingSubscriptionHarness(factory *models.Factory, patch models.FactoryOnboardingPatch) string {
	harness := factory.OnboardingConfigValue().AgentHarness
	if patch.AgentHarness != nil {
		harness = strings.TrimSpace(*patch.AgentHarness)
	}
	if harness == models.FactoryOnboardingAgentHarnessClaudeCode || harness == models.FactoryOnboardingAgentHarnessCursor {
		return harness
	}
	return models.FactoryOnboardingAgentHarnessCodex
}

func onboardingSubscriptionOwner(ctx context.Context, tx *gorm.DB, factory *models.Factory, config models.FactoryOnboardingConfig, selected *string) (string, error) {
	provider := config.SubscriptionProvider()
	callerID, err := codexCallerID(ctx)
	if err != nil {
		return "", err
	}
	if _, err := models.ActiveCodexMember(tx, factory.OrganizationID, callerID); err != nil {
		return "", err
	}
	if provider == models.SubscriptionProviderCursor {
		value := ""
		if factory.SubscriptionProvider() == provider {
			value = config.CodexDefaultOwnerID
		}
		if selected != nil {
			value = strings.TrimSpace(*selected)
		}
		owner, err := uuid.Parse(value)
		if err != nil || owner == uuid.Nil {
			return "", invalidArgument(subscriptionDefaultOwnerRequired(provider))
		}
		if err := requireSubscriptionConnection(tx, factory, provider, owner); err != nil {
			if owner != callerID && errors.Is(err, errCursorConnectionRequired) {
				return "", models.ErrCursorSubscriptionOwner
			}
			return "", err
		}
		return owner.String(), nil
	}
	if provider == models.SubscriptionProviderClaude {
		connected, err := models.ClaudeSubscriptionOwnerEligible(tx, factory.OrganizationID, callerID, time.Now())
		if err != nil {
			return "", err
		}
		if !connected {
			return "", errClaudeConnectionRequired
		}
		return callerID.String(), nil
	}
	if err := requireOnboardingCodexConnection(tx, factory.OrganizationID, callerID); err != nil {
		return "", err
	}
	return callerID.String(), nil
}

func requireOnboardingCodexConnection(tx *gorm.DB, organizationID, callerID uuid.UUID) error {
	connection, err := models.FindCodexConnection(tx, organizationID, callerID)
	if errors.Is(err, models.ErrCodexConnectionNotFound) {
		return errCodexConnectionRequired
	}
	if err != nil {
		return err
	}
	_, err = onboardingCodexModels(tx, connection)
	return err
}

func onboardingCodexModels(tx *gorm.DB, connection *models.FactoryCodexConnection) ([]string, error) {
	if connection == nil {
		return nil, errCodexConnectionRequired
	}
	ids := connection.AvailableSubscriptionModels()
	if len(ids) == 0 {
		return nil, errCodexConnectionRequired
	}
	lease, err := models.FindCodexLoginLease(tx, connection.ID)
	if err != nil {
		return nil, err
	}
	if lease != nil {
		return nil, &models.CodexConnectionBusyError{}
	}
	return ids, nil
}

func ensureOnboardingDiscussionHandler(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	db *gorm.DB,
	factory *models.Factory,
	patch models.FactoryOnboardingPatch,
	config models.FactoryOnboardingConfig,
) error {
	if err := config.ReadyForCompletion(); err != nil {
		return nil
	}
	repository := strings.TrimSpace(config.AppRepository)
	if repository == "" {
		return nil
	}
	if err := factory.UpdateOnboarding(db, patch); err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(
			"SELECT pg_advisory_xact_lock(hashtextextended(?, 0))",
			"factory-discussion-handler:"+factory.ID.String(),
		).Error; err != nil {
			return err
		}
		handlers, err := factory.ListPRFeedbackHandlers(tx)
		if err != nil {
			return err
		}
		for _, handler := range handlers {
			if handler.Source == models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion {
				return nil
			}
		}
		_, err = createFactoryPRFeedbackHandler(ctx, deps, organizationID, tx, &pb.CreateFactoryPRFeedbackHandlerRequest{
			FactoryId: factory.ID.String(),
			Settings: &pb.FactoryPRFeedbackHandler_Settings{
				Subject: &pb.FactoryPRFeedbackHandler_SubjectSettings{
					Repository: repository,
				},
				Discussion: &pb.FactoryPRFeedbackHandler_DiscussionSettings{
					Mention:        prFeedbackDefaultMention,
					IgnoreBots:     true,
					AddressAllBots: true,
				},
			},
		})
		return err
	})
}

func validateFactoryOnboardingResources(
	ctx context.Context,
	db *gorm.DB,
	organizationID uuid.UUID,
	factory *models.Factory,
	config models.FactoryOnboardingConfig,
) error {
	if config.IssuesSource == models.FactoryOnboardingIssuesSourceVCS && config.EffectiveVCSProvider() != models.ProviderGitHub {
		return invalidArgument("GitHub Issues requires a GitHub repository")
	}
	if config.VCSIntegrationID != "" {
		integration, err := findReadyOnboardingIntegration(db, organizationID, config.VCSIntegrationID)
		if err != nil {
			return err
		}
		if integration.AppName != models.ProviderGitHub && integration.AppName != "gitlab" && integration.AppName != models.ProviderBitbucket {
			return invalidArgument("version control integration must be GitHub, GitLab, or Bitbucket")
		}
	}

	if !config.CodexSubscription {
		if err := validateOnboardingAgentResources(db, organizationID, config); err != nil {
			return err
		}
	}

	if config.ProvisionedAppID != "" {
		appID, err := uuid.Parse(config.ProvisionedAppID)
		if err != nil {
			return models.ErrFactoryOnboardingInvalidAppID
		}
		app, err := models.FindCanvasInTransaction(db, organizationID, appID)
		if err != nil || app.FactoryID == nil || *app.FactoryID != factory.ID {
			return invalidArgument("provisioned app does not belong to this workspace")
		}
	}

	if config.ProvisionedLineID != "" {
		lineID, err := uuid.Parse(config.ProvisionedLineID)
		if err != nil {
			return models.ErrFactoryOnboardingInvalidLineID
		}
		line, err := factory.FindLine(db, lineID)
		if err != nil {
			return invalidArgument("provisioned line does not belong to this workspace")
		}
		appID, err := uuid.Parse(config.ProvisionedAppID)
		if err != nil {
			return models.ErrFactoryOnboardingInvalidAppID
		}
		if !slices.ContainsFunc(line.Steps, func(step models.FactoryLineStep) bool {
			return step.AppID == appID
		}) {
			return invalidArgument("provisioned line does not run the provisioned app")
		}
	}

	return nil
}

func validateOnboardingAgentResources(db *gorm.DB, organizationID uuid.UUID, config models.FactoryOnboardingConfig) error {
	if config.AgentIntegrationID != "" {
		integration, err := findReadyOnboardingIntegration(db, organizationID, config.AgentIntegrationID)
		if err != nil {
			return err
		}
		expectedNames := map[string][]string{
			// OpenCode agents (OpenRouter and a custom provider) use this harness.
			models.FactoryOnboardingAgentHarnessClaudeCode: {"claude", "openrouter", models.CustomLLMAppName},
			models.FactoryOnboardingAgentHarnessCursor:     {"cursor"},
			models.FactoryOnboardingAgentHarnessCodex:      {"openai"},
		}[config.AgentHarness]
		if len(expectedNames) > 0 && !slices.Contains(expectedNames, integration.AppName) {
			return invalidArgument("coding agent integration does not match the selected agent")
		}
	} else {
		offered, hostedErr := models.HasOfferedHostedLLMProvider(db)
		if hostedErr != nil {
			return hostedErr
		}
		if !offered {
			return models.ErrFactoryOnboardingHostedAgentUnavailable
		}
		defaultModel, modelErr := models.GetInstallationDefaultHostedLLMModel(db)
		if modelErr != nil {
			return modelErr
		}
		if !defaultModel.IsSet() {
			return models.ErrFactoryOnboardingHostedAgentUnavailable
		}
		if err := models.AssertDefaultHostedLLMModelAllowed(db, defaultModel); err != nil {
			return models.ErrFactoryOnboardingHostedAgentUnavailable
		}
	}

	return nil
}

// rejectVCSProviderChange locks the provider at the first saved VCS binding.
// Clearing the integration keeps the lock; switching hosts is rejected.
func rejectVCSProviderChange(factory *models.Factory, patch models.FactoryOnboardingPatch) error {
	if patch.VCSProvider == nil {
		return nil
	}
	next := strings.TrimSpace(*patch.VCSProvider)
	if next == "" {
		return nil
	}
	current := factory.OnboardingConfigValue()
	if strings.TrimSpace(current.VCSIntegrationID) == "" && strings.TrimSpace(current.VCSProvider) == "" {
		return nil
	}
	if !strings.EqualFold(next, current.EffectiveVCSProvider()) {
		return invalidArgument("version control provider cannot be changed")
	}
	return nil
}

func setOnboardingVCSProvider(db *gorm.DB, organizationID uuid.UUID, patch *models.FactoryOnboardingPatch) {
	if patch.VCSIntegrationID == nil {
		return
	}
	integrationID := strings.TrimSpace(*patch.VCSIntegrationID)
	if integrationID == "" {
		// ponytail: clearing the integration keeps the provider lock
		return
	}
	id, err := uuid.Parse(integrationID)
	if err != nil {
		return
	}
	integration, err := models.FindIntegrationInTransaction(db, organizationID, id)
	if err != nil {
		return
	}
	provider, ok := models.VCSProviderForIntegrationApp(integration.AppName)
	if !ok {
		return
	}
	patch.VCSProvider = &provider
}

func findReadyOnboardingIntegration(
	db *gorm.DB,
	organizationID uuid.UUID,
	integrationID string,
) (*models.Integration, error) {
	id, err := uuid.Parse(integrationID)
	if err != nil {
		return nil, models.ErrFactoryOnboardingInvalidIntegrationID
	}
	integration, err := models.FindIntegrationInTransaction(db, organizationID, id)
	if err != nil {
		return nil, invalidArgument("integration does not belong to this organization")
	}
	if integration.State != models.IntegrationStateReady {
		return nil, invalidArgument("integration is not ready")
	}
	return integration, nil
}

func factoryOnboardingPatchFromRequest(req *pb.UpdateFactoryOnboardingRequest) (models.FactoryOnboardingPatch, error) {
	patch := models.FactoryOnboardingPatch{
		VCSIntegrationID:   req.VcsIntegrationId,
		AgentIntegrationID: req.AgentIntegrationId,
		AppRepository:      req.AppRepository,
		BacklogRepository:  req.BacklogRepository,
		DefaultBranch:      req.DefaultBranch,
		ProvisionedAppID:   req.ProvisionedAppId,
		ProvisionedLineID:  req.ProvisionedLineId,
	}

	if req.IssuesSource != nil {
		source, err := factoryOnboardingIssuesSourceFromProto(*req.IssuesSource)
		if err != nil {
			return models.FactoryOnboardingPatch{}, err
		}
		patch.IssuesSource = &source
	}

	if req.AgentHarness != nil {
		harness, err := factoryOnboardingAgentHarnessFromProto(*req.AgentHarness)
		if err != nil {
			return models.FactoryOnboardingPatch{}, err
		}
		patch.AgentHarness = &harness
	}
	if req.CodexSubscription != nil {
		value := req.GetCodexSubscription()
		patch.CodexSubscription = &value
	}
	if req.CodexAssignmentMode != nil {
		mode := strings.TrimSpace(req.GetCodexAssignmentMode())
		if mode != "" && mode != models.FactoryCodexAssignmentModeRoundRobin {
			return models.FactoryOnboardingPatch{}, invalidArgument("invalid Codex assignment mode")
		}
		patch.CodexAssignmentMode = &mode
	}
	// Supplying the mode replaces the full rotation settings because protobuf
	// repeated fields do not retain presence for an empty member list.
	if req.CodexAssignmentMode != nil || req.CodexAssignmentMemberIds != nil {
		members := slices.Clone(req.CodexAssignmentMemberIds)
		patch.CodexAssignmentMemberIDs = &members
	}

	return patch, nil
}

func factoryOnboardingIssuesSourceFromProto(source pb.FactoryOnboarding_IssuesSource) (string, error) {
	switch source {
	case pb.FactoryOnboarding_ISSUES_SOURCE_UNSPECIFIED:
		return "", nil
	case pb.FactoryOnboarding_ISSUES_SOURCE_VCS:
		return models.FactoryOnboardingIssuesSourceVCS, nil
	case pb.FactoryOnboarding_ISSUES_SOURCE_LINEAR:
		return models.FactoryOnboardingIssuesSourceLinear, nil
	case pb.FactoryOnboarding_ISSUES_SOURCE_JIRA:
		return models.FactoryOnboardingIssuesSourceJira, nil
	case pb.FactoryOnboarding_ISSUES_SOURCE_SKIP:
		return models.FactoryOnboardingIssuesSourceSkip, nil
	default:
		return "", invalidArgument("invalid issues source")
	}
}

func factoryOnboardingAgentHarnessFromProto(harness pb.FactoryOnboarding_AgentHarness) (string, error) {
	switch harness {
	case pb.FactoryOnboarding_AGENT_HARNESS_UNSPECIFIED:
		return "", nil
	case pb.FactoryOnboarding_AGENT_HARNESS_CLAUDE_CODE:
		return models.FactoryOnboardingAgentHarnessClaudeCode, nil
	case pb.FactoryOnboarding_AGENT_HARNESS_CURSOR:
		return models.FactoryOnboardingAgentHarnessCursor, nil
	case pb.FactoryOnboarding_AGENT_HARNESS_CODEX:
		return models.FactoryOnboardingAgentHarnessCodex, nil
	case pb.FactoryOnboarding_AGENT_HARNESS_SUPERPLANE:
		return models.FactoryOnboardingAgentHarnessSuperPlane, nil
	default:
		return "", invalidArgument("invalid agent harness")
	}
}
