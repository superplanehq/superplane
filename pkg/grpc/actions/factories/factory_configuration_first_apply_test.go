package factories

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

func TestFactoryConfigurationFirstApplyPublishesEditedScript(t *testing.T) {
	r, factory := resetTestFactory(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	deps := testIntakeDependencies(r)
	org := r.Organization.ID.String()
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	repo, branch, issues, awaiting := "example/repository", "main", models.FactoryOnboardingIssuesSourceSkip, true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &vcsID, AppRepository: &repo, BacklogRepository: &repo, DefaultBranch: &branch,
		IssuesSource: &issues, AwaitingFirstApply: &awaiting,
	}))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	require.NoError(t, db.Where("organization_id = ?", r.Organization.ID).Delete(&billingmodels.OrganizationLLMCreditGrant{}).Error)
	require.ErrorIs(t, billingmodels.AssertHostedCreditAvailable(db, r.Organization.ID), billingmodels.ErrHostedCreditEmpty)
	seedAutomationTestFleets(t, "e1-large-amd64")

	manifest := `apiVersion: v2
kind: Factory
name: Edited workspace
stages:
  - id: backlog
    name: Backlog
    automations: []
  - id: done
    name: Done
    automations:
      - id: scan
        name: Edited scan
        uses: automations/scan.yml
`
	cron := time.Now().UTC().Add(2*time.Hour).Format("4 15") + " * * *"
	script := fmt.Sprintf(`apiVersion: v2
kind: Automation
name: Edited scan
triggers:
  - uses: schedule
    run_context: [workspace]
    config:
      cron: %q
steps:
  - name: Check dependencies
    bash: echo edited
`, cron)
	bundle := &pb.FactoryConfigurationBundle{
		ManifestPath: factoryConfigurationManifestPath,
		Files: []*pb.FactoryConfigurationFile{
			{Path: factoryConfigurationManifestPath, Content: manifest},
			{Path: ".superplane/automations/scan.yml", Content: script},
		},
	}
	initial := configurationResourceCounts(t)
	plan, err := PlanFactoryConfiguration(ctx, deps, org, &pb.PlanFactoryConfigurationRequest{FactoryId: factory.Key, Bundle: bundle})
	require.NoError(t, err)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
	require.NotEmpty(t, plan.BaseStateToken)
	require.Equal(t, initial, configurationResourceCounts(t))

	apply := &pb.ApplyFactoryConfigurationRequest{FactoryId: factory.Key, Bundle: bundle, BaseStateToken: plan.BaseStateToken}
	bundle.Files[1].Content = strings.Replace(script, "echo edited", "echo changed after plan", 1)
	_, err = ApplyFactoryConfiguration(ctx, deps, org, apply)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.Equal(t, initial, configurationResourceCounts(t))

	bundle.Files[1].Content = script
	// Fail after the schedule write to exercise rollback of the workspace itself.
	const rejectSchedule = "reject_first_apply_schedule"
	scheduleRejected := false
	require.NoError(t, db.Callback().Create().After("gorm:create").Register(rejectSchedule, func(tx *gorm.DB) {
		if tx.Statement.Table == "workflow_node_requests" {
			scheduleRejected = true
			tx.AddError(errors.New("reject schedule in test"))
		}
	}))
	_, err = ApplyFactoryConfiguration(ctx, deps, org, apply)
	require.NoError(t, db.Callback().Create().Remove(rejectSchedule))
	require.Error(t, err)
	require.True(t, scheduleRejected)
	require.Equal(t, initial, configurationResourceCounts(t))
	pending, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.True(t, pending.IsAwaitingFirstApply())
	require.Equal(t, factory.Name, pending.Name)

	result, err := ApplyFactoryConfiguration(ctx, deps, org, apply)
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Equal(t, plan.Changes, result.Changes)
	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.True(t, saved.IsOnboardingComplete())
	require.False(t, saved.IsAwaitingFirstApply())
	require.Equal(t, "Edited workspace", saved.Name)
	require.Equal(t, factory.Key, saved.Key)
	lines, err := saved.ListLines(db)
	require.NoError(t, err)
	require.Len(t, lines, 1)
	require.Empty(t, lines[0].Steps)
	canvas, err := models.FindCanvasByName(db, r.Organization.ID, &factory.ID, "Edited scan")
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	var scheduleFound, scriptFound bool
	for _, node := range live.Nodes {
		if node.ComponentName() == "schedule" {
			_, err := models.FindPendingRequestForNode(db, canvas.ID, node.ID)
			require.NoError(t, err)
			scheduleFound = true
		}
		if models.IsScriptOnlyRunner(node.ComponentName(), node.Configuration) {
			scriptFound = true
		}
	}
	require.True(t, scheduleFound)
	require.True(t, scriptFound)

	configured, err := PlanFactoryConfiguration(ctx, deps, org, &pb.PlanFactoryConfigurationRequest{FactoryId: factory.Key, Bundle: bundle})
	require.NoError(t, err)
	require.Empty(t, configured.Diagnostics)
	require.Empty(t, configured.Changes)
}

func TestFactoryConfigurationFirstApplyBindsPhaseRunners(t *testing.T) {
	r, factory := resetTestFactory(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	deps := testIntakeDependencies(r)
	org := r.Organization.ID.String()
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	configureConfigurationCatalogIntegration(t, configurationFixture{r: r, factory: factory}, vcsID, models.ProviderGitHub)
	unsetOnboardingHostedDefault(t, db)
	agentID := createReadyOnboardingIntegration(t, r.Organization.ID, "openai")
	harness := models.FactoryOnboardingAgentHarnessCodex
	_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, []string{"gpt-5"})
	require.NoError(t, err)
	repo, branch, issues, awaiting := "acme/app", "main", models.FactoryOnboardingIssuesSourceSkip, true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &vcsID, AppRepository: &repo, BacklogRepository: &repo, DefaultBranch: &branch,
		AgentHarness: &harness, AgentIntegrationID: &agentID,
		IssuesSource: &issues, AwaitingFirstApply: &awaiting,
	}))
	const manifest = `apiVersion: v2
kind: Factory
name: Runner workspace
stages:
  - id: backlog
    name: Backlog
    automations: []
  - id: build
    name: Build
    run: build
    automations:
      - {id: build, name: Build changes, uses: '@superplane/implement'}
  - id: fixup
    name: Fixup
    run: fixup
    automations:
      - {id: fixup, name: Fix changes, uses: '@superplane/implement'}
  - id: done
    name: Done
    automations: []
`
	bundle := &pb.FactoryConfigurationBundle{ManifestPath: factoryConfigurationManifestPath, Files: []*pb.FactoryConfigurationFile{
		{Path: factoryConfigurationManifestPath, Content: manifest},
	}}
	request := &pb.PlanFactoryConfigurationRequest{FactoryId: factory.Key, Bundle: bundle}
	plan, err := PlanFactoryConfiguration(ctx, deps, org, request)
	require.NoError(t, err)
	require.Empty(t, plan.Diagnostics)
	// The legacy preference for Claude must not change an existing plan.
	createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
	require.NoError(t, db.Model(&models.Integration{}).Where("id = ?", agentID).Update("state", models.IntegrationStateError).Error)
	_, err = PlanFactoryConfiguration(ctx, deps, org, request)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.NoError(t, db.Model(&models.Integration{}).Where("id = ?", agentID).Update("state", models.IntegrationStateReady).Error)
	_, err = ApplyFactoryConfiguration(ctx, deps, org, &pb.ApplyFactoryConfigurationRequest{FactoryId: factory.Key, Bundle: bundle, BaseStateToken: plan.BaseStateToken})
	require.NoError(t, err)
	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.Equal(t, agentID, saved.OnboardingConfigValue().AgentIntegrationID)
	lines, err := factory.ListLines(db)
	require.NoError(t, err)
	require.Len(t, lines, 1)
	steps := lines[0].Steps
	require.Len(t, steps, 2)
	for i, name := range []string{"Build changes", "Fix changes"} {
		canvas, err := models.FindCanvasByName(db, r.Organization.ID, &factory.ID, name)
		require.NoError(t, err)
		require.Equal(t, canvas.ID, steps[i].AppID)
		live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
		require.NoError(t, err)
		trigger := findIntakeNode(live.Nodes, steps[i].Entrypoint)
		require.NotNil(t, trigger)
		require.Equal(t, "onRun", trigger.ComponentName())
		agent := findIntakeNode(live.Nodes, implementationAgentNodeID)
		require.NotNil(t, agent)
		require.Equal(t, "runnerCodex", agent.ComponentName())
	}
}

func TestFactoryConfigurationFirstApplyChecksSavedSubscriptionWithHostedDefault(t *testing.T) {
	const manifest = `apiVersion: v2
kind: Factory
name: Subscription workspace
stages:
  - {id: backlog, name: Backlog, automations: []}
  - {id: done, name: Done, automations: []}
`
	for _, tc := range []struct {
		provider models.SubscriptionProvider
		saved    string
		harness  string
	}{
		{models.SubscriptionProviderClaude, "claude", models.FactoryOnboardingAgentHarnessClaudeCode},
		{models.SubscriptionProviderCodex, "", models.FactoryOnboardingAgentHarnessCodex},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			r, factory := resetTestFactory(t)
			ctx := onboardingContext(r)
			db := database.DB(ctx)
			deps := testIntakeDependencies(r)
			org := r.Organization.ID.String()
			support.SetHostedDefaultModel(t, "sonnet")
			vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
			repo, issues, owner := "example/repository", models.FactoryOnboardingIssuesSourceSkip, r.User.String()
			enabled := true
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
				VCSIntegrationID: &vcsID, AppRepository: &repo, BacklogRepository: &repo, IssuesSource: &issues,
				AgentHarness: &tc.harness, CodexSubscription: &enabled, MemberSubscriptionProvider: &tc.saved,
				CodexDefaultOwnerID: &owner, AwaitingFirstApply: &enabled,
			}))
			bundle := &pb.FactoryConfigurationBundle{ManifestPath: factoryConfigurationManifestPath, Files: []*pb.FactoryConfigurationFile{
				{Path: factoryConfigurationManifestPath, Content: manifest},
			}}
			connect := func() {
				t.Helper()
				if tc.provider == models.SubscriptionProviderClaude {
					connectClaudeForTest(t, db, r.Organization.ID, r.User)
					return
				}
				connection, err := models.FindCodexConnection(db, r.Organization.ID, r.User)
				if errors.Is(err, models.ErrCodexConnectionNotFound) {
					connection, err = models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
				}
				require.NoError(t, err)
				require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
				require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "subscription-model"}}, time.Now()))
			}
			connect()
			request := &pb.PlanFactoryConfigurationRequest{FactoryId: factory.Key, Bundle: bundle}
			plan, err := PlanFactoryConfiguration(ctx, deps, org, request)
			require.NoError(t, err)
			require.Empty(t, plan.Diagnostics)
			require.NotEmpty(t, plan.BaseStateToken)
			apply := &pb.ApplyFactoryConfigurationRequest{FactoryId: factory.Key, Bundle: bundle, BaseStateToken: plan.BaseStateToken}

			if tc.provider == models.SubscriptionProviderClaude {
				connection, err := models.FindClaudeConnection(db, r.Organization.ID, r.User)
				require.NoError(t, err)
				_, err = connection.Disconnect(db, time.Now())
				require.NoError(t, err)
			} else {
				connection, err := models.FindCodexConnection(db, r.Organization.ID, r.User)
				require.NoError(t, err)
				require.NoError(t, connection.Disconnect(db, time.Now()))
			}
			_, err = PlanFactoryConfiguration(ctx, deps, org, request)
			require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
			require.ErrorContains(t, err, "Open Models in workspace settings")
			_, err = ApplyFactoryConfiguration(ctx, deps, org, apply)
			require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
			require.ErrorContains(t, err, "Open Models in workspace settings")

			disabled := false
			_, err = UpdateFactoryOnboarding(ctx, IntakeDependencies{}, org, &pb.UpdateFactoryOnboardingRequest{
				Id: factory.ID.String(), CodexSubscription: &disabled,
			})
			require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
			pending, err := models.FindFactory(db, r.Organization.ID, factory.ID)
			require.NoError(t, err)
			require.Equal(t, tc.provider, pending.SubscriptionProvider())
			require.Equal(t, tc.harness, pending.OnboardingConfigValue().AgentHarness)
			require.True(t, pending.IsAwaitingFirstApply())
			require.False(t, pending.IsOnboardingComplete())
			lines, err := pending.ListLines(db)
			require.NoError(t, err)
			require.Empty(t, lines)

			connect()
			plan, err = PlanFactoryConfiguration(ctx, deps, org, request)
			require.NoError(t, err)
			apply.BaseStateToken = plan.BaseStateToken
			_, err = ApplyFactoryConfiguration(ctx, deps, org, apply)
			require.NoError(t, err)

			bundle.Files[0].Content = strings.Replace(manifest, "Subscription workspace", "Updated subscription workspace", 1)
			plan, err = PlanFactoryConfiguration(ctx, deps, org, request)
			require.NoError(t, err)
			require.Empty(t, plan.Diagnostics)
			apply.BaseStateToken = plan.BaseStateToken
			result, err := ApplyFactoryConfiguration(ctx, deps, org, apply)
			require.NoError(t, err)
			require.True(t, result.Changed)
			saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
			require.NoError(t, err)
			require.True(t, saved.IsOnboardingComplete())
			require.Equal(t, tc.provider, saved.SubscriptionProvider())
		})
	}
}
