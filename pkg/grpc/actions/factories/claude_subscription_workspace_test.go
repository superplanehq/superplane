package factories

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// connectClaudeForTest gives the member a ready Claude subscription token.
func connectClaudeForTest(t *testing.T, db *gorm.DB, organizationID, userID uuid.UUID) {
	t.Helper()
	now := time.Now()
	connection, err := models.FindOrCreateClaudeConnection(db, organizationID, userID, now)
	require.NoError(t, err)
	taskID := uuid.New()
	_, err = connection.BeginLogin(db, taskID, now)
	require.NoError(t, err)
	require.NoError(t, connection.StoreToken(db, taskID, connection.LoginGeneration, []byte("token-ciphertext"), "", now))
}

func requireClaudeConnectionRequired(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	st := status.Convert(err)
	require.Equal(t, codes.FailedPrecondition, st.Code())
	require.Len(t, st.Details(), 1)
	info, ok := st.Details()[0].(*errdetails.ErrorInfo)
	require.True(t, ok)
	assert.Equal(t, "CLAUDE_CONNECTION_REQUIRED", info.Reason)
}

func assertClaudeSubscriptionAgent(t *testing.T, node *models.Node) {
	t.Helper()
	require.NotNil(t, node)
	assert.Equal(t, "runnerClaudeCode", node.ComponentName())
	assert.Equal(t, map[string]any{"source": runner.CredentialsSourceSubscription}, node.Configuration["credentials"])
	assert.Empty(t, node.Configuration["model"])
}

func TestOnboardingClaudeSubscriptionRunsWorkspaceAgentsOnClaudeCode(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	db := database.DB(t.Context())
	unsetOnboardingHostedDefault(t, db)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	appID, lineID := createOnboardingResources(t, r, factory)
	app := createLineAppWithRunner(t, r, factory.ID, "runnerCodex", "integration", "gpt-5")

	subscription := true
	harness := pb.FactoryOnboarding_AGENT_HARNESS_CLAUDE_CODE
	req := readyOnboardingRequest(factory.ID.String(), vcsID, "", appID, lineID)
	req.AgentHarness = &harness
	req.CodexSubscription = &subscription

	// A ChatGPT connection does not fund a Claude workspace.
	codex, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(codex).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
	require.NoError(t, codex.StoreUsage(db, nil, []models.CodexModel{{Model: "subscription-model"}}, time.Now()))
	_, err = UpdateFactoryOnboarding(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), req)
	requireClaudeConnectionRequired(t, err)
	unchanged, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.False(t, unchanged.OnboardingConfigValue().CodexSubscription)

	connectClaudeForTest(t, db, r.Organization.ID, r.User)
	response, err := UpdateFactoryOnboarding(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), req)
	require.NoError(t, err)
	assert.Equal(t, pb.FactoryOnboarding_AGENT_HARNESS_CLAUDE_CODE, response.Factory.Onboarding.AgentHarness)
	assert.Equal(t, "claude", response.Factory.Onboarding.SubscriptionProvider)
	assert.Equal(t, r.User.String(), response.Factory.Onboarding.CodexDefaultOwnerId)

	complete := true
	response, err = UpdateFactoryOnboarding(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryOnboardingRequest{Id: factory.ID.String(), Complete: &complete})
	require.NoError(t, err)
	require.NotNil(t, response.Factory.Onboarding.CompletedAt)
	assert.Equal(t, "claude", response.Factory.Onboarding.SubscriptionProvider)

	live, err := models.FindLiveCanvasVersionInTransaction(db, app.ID)
	require.NoError(t, err)
	assertClaudeSubscriptionAgent(t, findIntakeNode(live.Nodes, "agent"))

	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	intake := resolveIntakeAgent(db, saved)
	assert.Equal(t, "runnerClaudeCode", intake.component())
	assert.True(t, intake.subscription())
	assert.Empty(t, intake.model())
	enabled, err := models.OrganizationHasExperimentalFeatures(db, r.Organization.ID, features.FeatureClaudeCodeBYOS)
	require.NoError(t, err)
	assert.False(t, enabled)

	// Installing a hosted default must not strand a completed Claude workspace.
	hostedProvider, hostedModel := models.UsageProviderAnthropic, "claude-sonnet-4-6"
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider: hostedProvider, Enabled: true, APIKey: []byte("test-hosted-key"),
		AllowedModels: datatypes.JSONSlice[string]{hostedModel},
	})
	require.NoError(t, err)
	hostedSettings := models.InstallationLLMSettings{DefaultHostedProvider: &hostedProvider, DefaultHostedModel: &hostedModel}
	_, err = models.UpdateInstallationLLMSettings(db, hostedSettings)
	require.ErrorIs(t, err, models.ErrHostedDefaultWouldDisableClaude)

	// Check runner admission, including the association with the task owner.
	fleet := models.DefaultInstallationRunnerFleets(models.DefaultRunnerVersion)[0]
	require.NoError(t, fleet.Create(db))
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
		QueuedAt: time.Now(), PayloadCiphertext: []byte("encrypted"),
	}
	require.NoError(t, db.Create(task).Error)
	runID := support.CreateSubscriptionOwnedRunInWorkspace(t, db, r.Organization.ID, r.User, factory.ID, task.ID)
	_, err = models.ReserveClaudeRunLease(db, r.Organization.ID, factory.ID, runID, task.ID, "", time.Now())
	require.NoError(t, err)
	require.NoError(t, task.RequireSubscriptionLeaseAdmission(db))

	// An explicit opt-in lets the admin enable the default without losing access.
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	_, err = models.UpdateInstallationLLMSettings(db, hostedSettings)
	require.NoError(t, err)
	require.NoError(t, task.RequireSubscriptionLeaseAdmission(db))
}

func TestSwitchToClaudeSubscriptionWithoutFlag(t *testing.T) {
	for _, tc := range []struct {
		name             string
		installationType string
		selfHosted       string
		hostedDefault    string
		allowed          bool
	}{
		{name: "single host", installationType: "single-host", allowed: true},
		{name: "self-hosted Helm", installationType: "kubernetes", selfHosted: "yes", allowed: true},
		{name: "self-hosted with hosted default", installationType: "single-host", hostedDefault: "sonnet"},
		{name: "Cloud with hosted default", hostedDefault: "sonnet"},
		{name: "Cloud without hosted default"},
		{name: "Kubernetes without self-hosted settings", installationType: "kubernetes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SUPERPLANE_INSTALLATION_TYPE", tc.installationType)
			t.Setenv("SUPERPLANE_SELF_HOSTED", tc.selfHosted)
			r := support.Setup(t)
			db := database.DB(t.Context())
			support.SetHostedDefaultModel(t, "")
			connectClaudeForTest(t, db, r.Organization.ID, r.User)
			support.SetHostedDefaultModel(t, tc.hostedDefault)
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)

			_, switchErr := SwitchFactoryModelSource(onboardingContext(r), r.Registry, r.Organization.ID.String(), &pb.SwitchFactoryModelSourceRequest{
				Id: factory.ID.String(), Source: modelSourceClaudeSubscription, DefaultOwnerId: r.User.String(),
			})
			saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
			require.NoError(t, err)
			if !tc.allowed {
				require.Equal(t, codes.PermissionDenied, grpcerrors.Code(switchErr))
				assert.Empty(t, saved.SubscriptionProvider())
				return
			}
			require.NoError(t, switchErr)
			assert.Equal(t, models.SubscriptionProviderClaude, saved.SubscriptionProvider())
			assert.Equal(t, r.User.String(), saved.OnboardingConfigValue().CodexDefaultOwnerID)
			enabled, err := models.OrganizationHasExperimentalFeatures(db, r.Organization.ID, features.FeatureClaudeCodeBYOS)
			require.NoError(t, err)
			assert.False(t, enabled)
		})
	}
}

func TestSwitchToClaudeSubscriptionRequiresAClaudeOwner(t *testing.T) {
	r := support.Setup(t)
	support.SetHostedDefaultModel(t, "sonnet")
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	app := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	ctx := onboardingContext(r)

	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceClaudeSubscription, "", "", "", r.User.String())
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "Claude connected")

	eligibility, err := ListFactoryOwnerEligibility(ctx, r.Organization.ID.String(), &pb.ListFactoryOwnerEligibilityRequest{
		FactoryId: factory.ID.String(), ProspectiveSubscription: true, ProspectiveSubscriptionProvider: "claude",
	})
	require.NoError(t, err)
	require.NotEmpty(t, eligibility.Members)
	assert.False(t, eligibility.Members[0].Eligible)
	assert.Equal(t, "Connect Claude in this organization.", eligibility.Members[0].Reason)

	connectClaudeForTest(t, db, r.Organization.ID, r.User)
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceClaudeSubscription, "", "", "", r.User.String())
	require.NoError(t, err)
	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.Equal(t, models.SubscriptionProviderClaude, saved.SubscriptionProvider())
	assert.Equal(t, r.User.String(), saved.OnboardingConfigValue().CodexDefaultOwnerID)
	live, err := models.FindLiveCanvasVersionInTransaction(db, app.ID)
	require.NoError(t, err)
	assertClaudeSubscriptionAgent(t, findIntakeNode(live.Nodes, "agent"))

	// Task ownership checks the Claude connection, not the ChatGPT one.
	other := support.CreateUser(t, r, r.Organization.ID)
	_, err = saved.CreateWorkOrder(db, "Claude task", "", &r.User, []uuid.UUID{other.ID}, nil)
	require.ErrorIs(t, err, models.ErrClaudeSubscriptionOwner)
	require.ErrorIs(t, err, models.ErrSubscriptionOwnerInvalid)
	order, err := saved.CreateWorkOrder(db, "Claude task", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	owner, err := order.RequireSubscriptionOwner(db, false)
	require.NoError(t, err)
	assert.Equal(t, r.User, owner)

	eligibility, err = ListFactoryOwnerEligibility(ctx, r.Organization.ID.String(), &pb.ListFactoryOwnerEligibilityRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	assert.True(t, eligibility.Subscription)

	// Codex workspaces keep the ChatGPT behavior.
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceSubscription, "", "", "", r.User.String())
	require.Error(t, err)
	assert.Contains(t, status.Convert(err).Message(), "Codex connected")

	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	_, err = SwitchFactoryModelSource(ctx, r.Registry, r.Organization.ID.String(), &pb.SwitchFactoryModelSourceRequest{
		Id: factory.ID.String(), Source: modelSourceClaudeSubscription, DefaultOwnerId: r.User.String(),
	})
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	_, err = ListFactoryOwnerEligibility(ctx, r.Organization.ID.String(), &pb.ListFactoryOwnerEligibilityRequest{FactoryId: factory.ID.String()})
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	_, err = ListFactoryLLMModels(ctx, r.Organization.ID.String(), &pb.ListFactoryLLMModelsRequest{
		FactoryId: factory.ID.String(), Provider: models.UsageProviderAnthropic, FundingSource: models.UsageFundingSourceSubscription,
	})
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	switched, err := SwitchFactoryModelSource(ctx, r.Registry, r.Organization.ID.String(), &pb.SwitchFactoryModelSourceRequest{
		Id: factory.ID.String(), Source: modelSourceHosted,
	})
	require.NoError(t, err)
	assert.False(t, switched.Factory.Onboarding.CodexSubscription)
}

func TestTemplateAgentsFollowTheWorkspaceSubscriptionProvider(t *testing.T) {
	codexFactory := factoryWithOnboarding(t, models.FactoryOnboardingConfig{CodexSubscription: true, AgentHarness: models.FactoryOnboardingAgentHarnessCodex})
	legacyFactory := factoryWithOnboarding(t, models.FactoryOnboardingConfig{CodexSubscription: true})
	claudeFactory := factoryWithOnboarding(t, models.FactoryOnboardingConfig{CodexSubscription: true, AgentHarness: models.FactoryOnboardingAgentHarnessClaudeCode, MemberSubscriptionProvider: "claude"})
	// The harness alone never selects a Claude subscription.
	claudeHarnessOnly := factoryWithOnboarding(t, models.FactoryOnboardingConfig{CodexSubscription: true, AgentHarness: models.FactoryOnboardingAgentHarnessClaudeCode})

	assert.Equal(t, models.SubscriptionProviderCodex, codexFactory.SubscriptionProvider())
	assert.Equal(t, models.SubscriptionProviderCodex, legacyFactory.SubscriptionProvider(), "workspaces saved before Claude subscriptions stay on Codex")
	assert.Equal(t, models.SubscriptionProviderCodex, claudeHarnessOnly.SubscriptionProvider())
	assert.Equal(t, &factoryTemplateAgent{component: "runnerCodex", credentialSource: "subscription"}, resetFactoryTemplateAgent(nil, codexFactory, nil))

	agent := resetFactoryTemplateAgent(nil, claudeFactory, nil)
	assert.Equal(t, &factoryTemplateAgent{component: "runnerClaudeCode", credentialSource: "subscription"}, agent)

	codexNode := &yaml.Node{ID: "agent", Component: "runnerCodex", Configuration: map[string]any{"model": "gpt-5", "maxTurns": 10}}
	rewriteFactoryAgent(codexNode, agent)
	assert.Equal(t, "runnerClaudeCode", codexNode.Component)
	assert.Empty(t, codexNode.Configuration["model"])
	assert.NotContains(t, codexNode.Configuration, "maxTurns")

	claudeNode := &yaml.Node{ID: "agent", Component: "runnerClaudeCode", Configuration: map[string]any{"model": "claude-opus-5-5"}}
	rewriteFactoryAgent(claudeNode, agent)
	assert.Empty(t, claudeNode.Configuration["model"])

	explicit := "sonnet"
	requested := &factoryTemplateAgent{component: "runnerClaudeCode", credentialSource: "subscription", requestedModel: &explicit}
	hostedNode := &yaml.Node{ID: "agent", Component: models.SuperPlaneRunnerComponent, Configuration: map[string]any{}}
	rewriteFactoryAgent(hostedNode, requested)
	assert.Equal(t, "sonnet", hostedNode.Configuration[models.AutomationRequestedModelKey])

	intake := resetFactoryIntakeAgent(nil, claudeFactory, nil)
	assert.Equal(t, "runnerClaudeCode", intake.component())
	assert.Empty(t, intake.model())
	assert.Equal(t, "runnerCodex", resetFactoryIntakeAgent(nil, codexFactory, nil).component())
}

func factoryWithOnboarding(t *testing.T, config models.FactoryOnboardingConfig) *models.Factory {
	t.Helper()
	return &models.Factory{OnboardingConfig: datatypes.NewJSONType(config)}
}

func TestClaudeWorkspaceUsesOwnerCatalogPolicyAndAssignment(t *testing.T) {
	r, factory := resetTestFactory(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	db := database.DB(t.Context())
	ctx := onboardingContext(r)
	enabled, provider, owner := true, string(models.SubscriptionProviderClaude), r.User.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: &enabled, MemberSubscriptionProvider: &provider, CodexDefaultOwnerID: &owner,
	}))
	require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
	connectClaudeForTest(t, db, r.Organization.ID, r.User)
	modelRequest := &pb.ListFactoryLLMModelsRequest{FactoryId: factory.ID.String(), Provider: models.UsageProviderAnthropic, FundingSource: models.UsageFundingSourceSubscription}
	before, err := ListFactoryLLMModels(ctx, r.Organization.ID.String(), modelRequest)
	require.NoError(t, err)
	require.Empty(t, before.Parent, "a connection without a catalog cannot report model versions")
	connection, err := models.FindClaudeConnection(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{{ID: "haiku", DisplayName: "Claude Haiku 5.5"}}, time.Now()))
	loaded, err := ListFactoryLLMModels(ctx, r.Organization.ID.String(), modelRequest)
	require.NoError(t, err)
	require.Len(t, loaded.Parent, 1)
	require.Equal(t, "Claude Haiku 5.5", loaded.Parent[0].Name)
	other := support.CreateUser(t, r, r.Organization.ID)
	mode := models.FactoryCodexAssignmentModeRoundRobin
	_, err = UpdateFactoryOnboarding(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryOnboardingRequest{
		Id: factory.ID.String(), CodexAssignmentMode: &mode, CodexAssignmentMemberIds: []string{other.ID.String(), owner},
	})
	require.NoError(t, err)
	assignee, err := factory.NextSubscriptionAssignee(db, false)
	require.NoError(t, err)
	assert.Equal(t, r.User, assignee)

	node := map[string]any{"credentials": map[string]any{"source": "subscription"}}
	route, err := models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, r.User, "runnerClaudeCode", node, "")
	require.NoError(t, err)
	assert.Empty(t, route.Model, "Claude Code selects the member's native default when policy inherits")

	inherit := false
	_, err = UpdateFactoryLLMModels(ctx, r.Organization.ID.String(), &pb.UpdateFactoryLLMModelsRequest{
		FactoryId: factory.ID.String(), Provider: models.UsageProviderAnthropic, FundingSource: models.UsageFundingSourceSubscription,
		InheritParent: &inherit, AllowedModels: []string{"haiku"},
	})
	require.NoError(t, err)
	route, err = models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, r.User, "runnerClaudeCode", node, "")
	require.NoError(t, err)
	assert.Equal(t, "haiku", route.Model)
	_, err = models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, r.User, "runnerClaudeCode", node, "opus")
	require.Error(t, err)
	_, err = models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, other.ID, "runnerClaudeCode", node, "haiku")
	require.Error(t, err)
}
