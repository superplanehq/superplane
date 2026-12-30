package factories

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/superplanehq/superplane/pkg/authentication"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/configuration/expressionvalidation"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestCustomAutomationScheduleRoundTripAndTransitions(t *testing.T) {
	for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
		t.Run(provider, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			seedAutomationTestFleets(t, "team-builds")
			factory := seedHandOffFactory(t, r, db)
			integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, provider)
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSProvider: &provider, VCSIntegrationID: &integrationID}))
			r.Registry.Integrations[provider] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
				Triggers: []core.Trigger{impl.NewDummyIntegrationTrigger(impl.DummyIntegrationTriggerOptions{Name: prFeedbackTriggerComponent(provider)})},
			})
			ctx, deps, orgID := onboardingContext(r), onboardingDeps(r), r.Organization.ID.String()
			settings := &pb.FactoryCustomAutomation_Settings{
				FleetId:                 "team-builds",
				StartMode:               pb.FactoryCustomAutomation_START_MODE_SCHEDULED,
				Schedule:                &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 5.75},
				Agent:                   &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode", Model: "claude-sonnet-4-6"},
				ExecutionTimeoutSeconds: 7200,
				Steps: []*pb.FactoryCustomAutomation_Step{
					{Name: "Test", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "make test", Secrets: []string{"deploy-credentials"}},
					{Name: "Review", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Review the repository.", Secrets: []string{"figma-api-key", "deploy-credentials"}},
				},
			}
			created, err := CreateFactoryCustomAutomation(ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), Name: "Scheduled review", Settings: settings})
			require.NoError(t, err)
			id := created.GetCustomAutomation().GetAutomation().GetId()
			canvasID := uuid.MustParse(id)
			describe := func() *pb.FactoryCustomAutomation_Settings {
				response, err := DescribeFactoryCustomAutomation(ctx, orgID, &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id})
				require.NoError(t, err)
				return response.GetCustomAutomation().GetSettings()
			}
			assert.True(t, proto.Equal(customAutomationSettingsWithResolvedTriggers(settings), describe()))
			_, err = ResetOrganizationBuiltInAutomations(ctx, r.Organization.ID, deps)
			require.NoError(t, err)
			assert.True(t, proto.Equal(customAutomationSettingsWithResolvedTriggers(settings), describe()), "admin reset must preserve custom schedules")
			node, err := models.FindCanvasNode(db, canvasID, customAutomationRunnerID)
			require.NoError(t, err)
			env := environmentVars(t, node.Configuration.Data()["environment"])
			sources := node.Configuration.Data()["environmentFrom"].([]any)
			var imported []string
			for _, source := range sources {
				entry := source.(map[string]any)
				if entry["source"] == runner.EnvironmentFromSourceSecret {
					imported = append(imported, entry["secret"].(map[string]any)["secret"].(string))
				}
			}
			assert.ElementsMatch(t, []string{"deploy-credentials", "figma-api-key"}, imported)
			assert.Equal(t, runner.WorkspaceContextRepoURL(provider, "acme/app", ""), env["REPO_URL"])
			assert.Equal(t, "main", env["BASE"])
			assert.NotContains(t, env, "PR_NUMBER")
			assert.NotContains(t, env, "PR_HEAD")
			for _, repository := range []string{"acme/app", "acme/new-app"} {
				previous := factory.OnboardingConfigValue()
				branch := "develop"
				selectedID := previous.VCSIntegrationID
				if repository != previous.AppRepository {
					selectedID = createReadyOnboardingIntegration(t, r.Organization.ID, provider)
				}
				require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
					AppRepository: &repository, BacklogRepository: &repository,
					DefaultBranch: &branch, VCSIntegrationID: &selectedID,
				}))
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					return reconcileFactoryRepository(ctx, tx, deps, factory, r.User,
						previous.VCSIntegrationID, selectedID, previous.AppRepository,
						previous.BacklogRepository, previous.DefaultBranch, repository, true)
				}))
				node, err = models.FindCanvasNode(db, canvasID, customAutomationRunnerID)
				require.NoError(t, err)
				env = environmentVars(t, node.Configuration.Data()["environment"])
				assert.Equal(t, "develop", env["BASE"])
				assert.Equal(t, repository, env["REPO"])
				assert.Equal(t, repository, env["SOURCE_REPO"])
				assert.Equal(t, runner.WorkspaceContextRepoURL(provider, repository, ""), env["REPO_URL"])
				assert.NotContains(t, env, "PR_HEAD")
				assert.Equal(t, integrationName(t, r.Organization.ID, selectedID),
					node.Configuration.Data()["environmentFrom"].([]any)[0].(map[string]any)["integration"].(map[string]any)["name"])
				assert.True(t, proto.Equal(customAutomationSettingsWithResolvedTriggers(settings), describe()), "repository updates must preserve automation settings")
			}
			for _, invalid := range []*pb.FactoryCustomAutomation_Schedule{
				nil, {}, {CronExpression: "bad"}, {CronExpression: "0 9 31 2 *"},
				{CronExpression: "0 9 * * *", UtcOffset: 15}, {CronExpression: "0 9 * * *", UtcOffset: -13},
				{CronExpression: "0 9 * * *", UtcOffset: math.NaN()}, {CronExpression: "0 9 * * *", UtcOffset: math.Inf(1)},
			} {
				broken := proto.Clone(settings).(*pb.FactoryCustomAutomation_Settings)
				broken.Schedule = invalid
				_, err := UpdateFactoryCustomAutomation(ctx, deps, orgID, &pb.UpdateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id, Name: "Scheduled review", Settings: broken})
				code, _, ok := grpcerrors.HandlerStatus(err)
				require.True(t, ok)
				require.Equal(t, codes.InvalidArgument, code)
				assert.True(t, proto.Equal(customAutomationSettingsWithResolvedTriggers(settings), describe()), "invalid update must not publish")
				_, err = CreateFactoryCustomAutomation(ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), Name: "Invalid", Settings: broken})
				code, _, ok = grpcerrors.HandlerStatus(err)
				require.True(t, ok)
				require.Equal(t, codes.InvalidArgument, code)
			}
			for _, mode := range []pb.FactoryCustomAutomation_StartMode{pb.FactoryCustomAutomation_START_MODE_SCHEDULED, pb.FactoryCustomAutomation_START_MODE_MANUAL, pb.FactoryCustomAutomation_START_MODE_AUTOMATIC, pb.FactoryCustomAutomation_START_MODE_SCHEDULED} {
				settings.StartMode = mode
				settings.Schedule = nil
				if mode == pb.FactoryCustomAutomation_START_MODE_SCHEDULED {
					settings.Schedule = &pb.FactoryCustomAutomation_Schedule{CronExpression: "30 0 9 * * MON-FRI"}
				}
				_, err := UpdateFactoryCustomAutomation(ctx, deps, orgID, &pb.UpdateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id, Name: "Scheduled review", Settings: settings})
				require.NoError(t, err)
				assert.True(t, proto.Equal(customAutomationSettingsWithResolvedTriggers(settings), describe()))
			}
		})
	}
}

func TestCustomAutomationCustomStageFormRoundTrip(t *testing.T) {
	for _, test := range []struct {
		name       string
		key        string
		repository string
		withVCS    bool
	}{
		{name: "UUID key with workspace VCS", key: "custom-" + uuid.NewString(), repository: "acme/app", withVCS: true},
		{name: "named key without workspace VCS", key: "custom-qa", repository: "acme/app"},
		{name: "without workspace repository or VCS", key: "custom-qa"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			seedAutomationTestFleets(t, "team-builds")
			factory := seedHandOffFactory(t, r, db)
			vcsID := ""
			if test.withVCS {
				vcsID = createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
			}
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &test.repository, VCSIntegrationID: &vcsID}))
			line, err := factory.CreateLine(db, "QA", nil)
			require.NoError(t, err)
			stageID := uuid.New()
			stage := models.FactoryLineStage{ID: stageID, Key: test.key, Name: "QA", Kind: models.FactoryLineStagePhase}
			require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, append(line.StagesValue(), stage)))
			settings := &pb.FactoryCustomAutomation_Settings{
				FleetId:                 "team-builds",
				StartMode:               pb.FactoryCustomAutomation_START_MODE_AUTOMATIC,
				ExecutionTimeoutSeconds: 3600,
				Agent:                   &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode", Model: "claude-sonnet-4-6"},
				Steps:                   []*pb.FactoryCustomAutomation_Step{{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Inspect the changes."}},
			}
			ctx, deps := onboardingContext(r), onboardingDeps(r)
			request := &pb.CreateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), ColumnKey: "custom-" + uuid.NewString(), Name: "QA automation", Settings: settings}
			for _, invalidKey := range []string{request.ColumnKey, "custom-missing", "custom-", "phase-0"} {
				request.ColumnKey = invalidKey
				_, err = CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), request)
				code, _, ok := grpcerrors.HandlerStatus(err)
				require.True(t, ok)
				require.Equal(t, codes.InvalidArgument, code)
			}
			request.ColumnKey = stage.Key
			created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), request)
			require.NoError(t, err)
			id := created.GetCustomAutomation().GetAutomation().GetId()
			settings.Steps[0].Prompt = "Review the changes."
			updated, err := UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id, Name: "QA automation", Settings: settings})
			require.NoError(t, err)
			require.Equal(t, id, updated.GetCustomAutomation().GetAutomation().GetId())
			require.Equal(t, stage.Key, updated.GetCustomAutomation().GetAutomation().GetColumnKey())
			require.True(t, proto.Equal(customAutomationSettingsWithResolvedTriggers(settings), updated.GetCustomAutomation().GetSettings()))
			version, err := models.FindLiveCanvasVersionInTransaction(db, uuid.MustParse(id))
			require.NoError(t, err)
			gateCount := 0
			for _, node := range version.Nodes {
				if node.ComponentName() == "onRun" {
					gateCount++
				}
			}
			require.Equal(t, 1, gateCount)
			for _, mode := range []pb.FactoryCustomAutomation_StartMode{pb.FactoryCustomAutomation_START_MODE_MANUAL, pb.FactoryCustomAutomation_START_MODE_AUTOMATIC} {
				settings.StartMode = mode
				updated, err = UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id, Name: "QA automation", Settings: settings})
				require.NoError(t, err)
				require.Equal(t, mode, updated.GetCustomAutomation().GetSettings().GetStartMode())
				require.Equal(t, stage.Key, updated.GetCustomAutomation().GetAutomation().GetColumnKey())
				require.True(t, proto.Equal(settings.Agent, updated.GetCustomAutomation().GetSettings().GetAgent()))
			}
			if !test.withVCS {
				request.ColumnKey = models.CanvasColumnKeyVerify
				_, err = CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), request)
				if test.repository == "" {
					require.ErrorContains(t, err, "workspace repository is required")
					return
				}
				require.ErrorContains(t, err, "workspace VCS integration is required")
			}
		})
	}
}

func TestCustomAutomationSkipSetupCommandsPersistence(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	ctx, deps, orgID := onboardingContext(r), onboardingDeps(r), r.Organization.ID.String()
	for _, test := range []struct {
		name    string
		initial *bool
	}{
		{name: "absent"},
		{name: "enabled", initial: proto.Bool(true)},
		{name: "disabled", initial: proto.Bool(false)},
	} {
		t.Run(test.name, func(t *testing.T) {
			initial := test.initial
			name := "Docs " + test.name
			settings := &pb.FactoryCustomAutomation_Settings{
				StartMode:              pb.FactoryCustomAutomation_START_MODE_MANUAL,
				Agent:                  &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
				SkipSetupCommands:      initial,
				SkipRepositoryCheckout: initial,
				Steps:                  []*pb.FactoryCustomAutomation_Step{{Name: "Docs", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "make docs"}},
				Triggers: []*pb.FactoryCustomAutomation_StartTrigger{
					{StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL},
					{StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED, Schedule: &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *"}},
				},
			}
			created, err := CreateFactoryCustomAutomation(ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), ColumnKey: models.CanvasColumnKeyImplement, Name: name, Settings: settings,
			})
			require.NoError(t, err)
			id := created.GetCustomAutomation().GetAutomation().GetId()
			assert.Equal(t, initial, created.GetCustomAutomation().GetSettings().SkipSetupCommands)
			assert.Equal(t, initial, created.GetCustomAutomation().GetSettings().SkipRepositoryCheckout)
			expected := initial != nil && *initial
			for _, choice := range []*bool{nil, proto.Bool(true), nil, proto.Bool(false), nil} {
				settings.SkipSetupCommands = choice
				settings.SkipRepositoryCheckout = choice
				if choice != nil {
					expected = *choice
				}
				updated, err := UpdateFactoryCustomAutomation(ctx, deps, orgID, &pb.UpdateFactoryCustomAutomationRequest{
					FactoryId: factory.ID.String(), AutomationId: id, Name: name, Settings: settings,
				})
				require.NoError(t, err)
				assert.Equal(t, expected, updated.GetCustomAutomation().GetSettings().GetSkipSetupCommands())
				assert.Equal(t, expected, updated.GetCustomAutomation().GetSettings().GetSkipRepositoryCheckout())
				described, err := DescribeFactoryCustomAutomation(ctx, orgID, &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id})
				require.NoError(t, err)
				assert.Equal(t, expected, described.GetCustomAutomation().GetSettings().GetSkipSetupCommands())
				assert.Equal(t, expected, described.GetCustomAutomation().GetSettings().GetSkipRepositoryCheckout())
				for _, runnerID := range []string{customAutomationRunnerID, customAutomationScheduleRunnerID} {
					node, err := models.FindCanvasNode(db, uuid.MustParse(id), runnerID)
					require.NoError(t, err)
					configuration := node.Configuration.Data()
					assert.Equal(t, expected, configuration[runner.SkipSetupCommandsField] == true)
					assert.Equal(t, expected, configuration[runner.SkipRepositoryCheckoutField] == true)
				}
			}
		})
	}
}

func TestCustomAutomationSettingsAllowBashOnly(t *testing.T) {
	r := support.Setup(t)
	factory := seedHandOffFactory(t, r, database.DB(t.Context()))

	settings, err := parseCustomAutomationSettings(database.DB(t.Context()), factory, &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
		Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
		Steps: []*pb.FactoryCustomAutomation_Step{
			{Name: "Lint", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "make lint"},
		},
	})
	require.NoError(t, err)
	require.Len(t, settings.Steps, 1)
	assert.Equal(t, runner.AgentStepBash, settings.Steps[0].Type)
	assert.Equal(t, prFeedbackTimeoutSeconds, settings.ExecutionTimeoutSeconds)
}

func TestCustomAutomationExplicitIntegrationPreservesProvider(t *testing.T) {
	for _, test := range []struct{ app, provider, model string }{
		{models.CustomLLMAppName, models.UsageProviderCustom, "local-model"},
		{"openrouter", models.UsageProviderOpenRouter, "openrouter-only"},
	} {
		t.Run(test.app, func(t *testing.T) {
			r := support.Setup(t)
			support.AssignOpenSystemTrial(t, r.Organization.ID)
			for _, feature := range []string{features.FeatureOrganizationBYOK, features.FeatureOrganizationBYOKCustomProvider} {
				require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, feature))
			}
			db := database.DB(t.Context())
			seedAutomationTestFleets(t, "e1-large-amd64")
			factory := seedHandOffFactory(t, r, db)
			vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
			integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, test.app)
			for provider, model := range map[string]string{models.UsageProviderCustom: "local-model", models.UsageProviderOpenRouter: "openrouter-only"} {
				_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, provider, datatypes.JSONSlice[string]{model})
				require.NoError(t, err)
			}
			settings := &pb.FactoryCustomAutomation_Settings{
				StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
				Agent: &pb.FactoryAppTemplateAgent{
					Component: "runnerOpenRouter", Model: test.model, CredentialSource: runner.CredentialsSourceIntegration,
					CredentialIntegrationName: integrationName(t, r.Organization.ID, integrationID),
				},
				Steps: []*pb.FactoryCustomAutomation_Step{{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Inspect the task."}},
			}
			ctx, deps, orgID := onboardingContext(r), onboardingDeps(r), r.Organization.ID.String()
			created, err := CreateFactoryCustomAutomation(ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), Name: "Inspect task", Settings: settings,
			})
			require.NoError(t, err)
			id := created.GetCustomAutomation().GetAutomation().GetId()
			assertRunnable := func() {
				node, err := models.FindCanvasNode(db, uuid.MustParse(id), customAutomationRunnerID)
				require.NoError(t, err)
				configuration := node.Configuration.Data()
				if test.provider == models.UsageProviderCustom {
					assert.Equal(t, models.UsageProviderCustom, configuration["llmProvider"])
				} else {
					assert.NotContains(t, configuration, "llmProvider")
				}
				model, err := models.ResolveBYOKRunnerModel(db, r.Organization.ID, &factory.ID, "runnerOpenRouter", configuration)
				require.NoError(t, err)
				assert.Equal(t, test.model, model)
			}
			assertRunnable()
			described, err := DescribeFactoryCustomAutomation(ctx, orgID, &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id})
			require.NoError(t, err)
			_, err = UpdateFactoryCustomAutomation(ctx, deps, orgID, &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: id, Name: "Inspect task", Settings: described.GetCustomAutomation().GetSettings(),
			})
			require.NoError(t, err)
			assertRunnable()
		})
	}
}

func TestBacklogCustomAutomationLifecycle(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	claudeID := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
	_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{"claude-sonnet-4-6"})
	require.NoError(t, err)
	settings := &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
		Agent: &pb.FactoryAppTemplateAgent{
			Component: "runnerClaudeCode", Model: "claude-sonnet-4-6", CredentialSource: runner.CredentialsSourceIntegration,
			CredentialIntegrationName: integrationName(t, r.Organization.ID, claudeID),
		},
		Steps: []*pb.FactoryCustomAutomation_Step{
			{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Inspect the task."},
			{Name: "Check", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "true"},
		},
	}
	_, err = CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), ColumnKey: "phase-0", Settings: settings,
	})
	require.Error(t, err)
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), Name: "Inspect task", ColumnKey: "backlog", Settings: settings,
	})
	require.NoError(t, err)
	automationID := created.GetCustomAutomation().GetAutomation().GetId()
	assert.Equal(t, "backlog", created.GetCustomAutomation().GetAutomation().GetColumnKey())
	canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, uuid.MustParse(automationID))
	require.NoError(t, err)
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	require.NoError(t, err)
	trigger := customAutomationNode([]models.Node(version.Nodes), customAutomationTaskTriggerID)
	require.NotNil(t, trigger)
	assert.Equal(t, "onWorkOrder", trigger.ComponentName())
	for _, node := range version.Nodes {
		assert.NotEqual(t, "github.onPullRequest", node.ComponentName())
	}
	order, err := factory.CreateWorkOrder(db, "Inspect this task", "Task context", &r.User, nil, nil)
	require.NoError(t, err)
	order.Repository = github.Ptr("acme/task-repo")
	order.DefaultBranch = github.Ptr("task-branch")
	require.NoError(t, db.Save(order).Error)
	contexts.EmitWorkOrderCreated(db, factory, order)
	runs, err := order.ListRuns(db)
	require.NoError(t, err)
	require.Empty(t, runs)
	started, err := RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	require.NotEmpty(t, started.GetRunId())
	event, err := models.FindCanvasEventForCanvas(db, canvas.ID, uuid.MustParse(started.GetEventId()))
	require.NoError(t, err)
	payload := models.RootEventSourcePayload(event.Data.Data()).(map[string]any)
	assert.Equal(t, order.ID.String(), payload["workOrder"].(map[string]any)["id"])
	assertCheckout := func() {
		t.Helper()
		published, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
		require.NoError(t, err)
		require.Empty(t, expressionvalidation.ValidateCanvasExpressions(r.Registry, published.Nodes))
		agent := findComponentNode(t, published.Nodes, "runnerClaudeCode")
		if agent.ErrorMessage != nil {
			t.Fatal(*agent.ErrorMessage)
		}
		action, err := r.Registry.GetAction(agent.ComponentName())
		require.NoError(t, err)
		resolved, err := contexts.NewNodeConfigurationBuilder(db, canvas.ID).
			WithRunID(uuid.MustParse(started.GetRunId())).WithNodeID(agent.ID).
			WithRootEvent(&event.ID).WithIncomingEventID(&event.ID).
			WithConfigurationFields(action.Configuration()).Build(agent.Configuration)
		require.NoError(t, err)
		env := environmentVars(t, resolved["environment"])
		assert.Equal(t, "acme/task-repo", env["REPO"])
		assert.Equal(t, "https://github.com/acme/task-repo.git", env["REPO_URL"])
		assert.Equal(t, "task-branch", env["BASE"])
	}
	assertCheckout()
	runs, err = order.ListRuns(db)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	labels, err := models.ResolveCanvasRunTasks(db, canvas, runs)
	require.NoError(t, err)
	assert.Equal(t, order.ID, labels[runs[0].ID].ID)
	settings.StartMode = pb.FactoryCustomAutomation_START_MODE_AUTOMATIC
	settings.Steps[1].Command = "make lint"
	updated, err := UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, Name: "Inspect task", Settings: settings,
	})
	require.NoError(t, err)
	assert.Equal(t, "backlog", updated.GetCustomAutomation().GetAutomation().GetColumnKey())
	assert.Equal(t, "make lint", updated.GetCustomAutomation().GetSettings().GetSteps()[1].GetCommand())
	assertCheckout()
	runs, err = order.ListRuns(db)
	require.NoError(t, err)
	require.Len(t, runs, 1, "saving must not start a run")
	second, err := factory.CreateWorkOrder(db, "New task", "Automatic context", &r.User, nil, nil)
	require.NoError(t, err)
	contexts.EmitWorkOrderCreated(db, factory, second)
	contexts.EmitWorkOrderCreated(db, factory, second)
	runs, err = second.ListRuns(db)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	_, err = second.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultArchived, Actor: &r.User})
	require.NoError(t, err)
	_, err = SendWorkOrderToBacklog(ctx, deps, r.Organization.ID.String(), &pb.SendWorkOrderToBacklogRequest{FactoryId: factory.ID.String(), OrderId: second.ID.String()})
	require.NoError(t, err)
	second, err = factory.FindWorkOrder(db, second.ID)
	require.NoError(t, err)
	contexts.EmitBacklogCustomAutomations(db, factory, second)
	runs, err = second.ListRuns(db)
	require.NoError(t, err)
	assert.Len(t, runs, 2)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, second.State)
	for i, state := range []pb.WorkOrder_State{pb.WorkOrder_STATE_OPEN, pb.WorkOrder_STATE_CLOSED} {
		_, err = UpdateWorkOrderStatus(ctx, r.Organization.ID.String(), &pb.UpdateWorkOrderStatusRequest{
			FactoryId: factory.ID.String(), OrderId: second.ID.String(), State: state, Result: pb.WorkOrder_RESULT_ARCHIVED,
		})
		require.NoError(t, err)
		_, err = UpdateWorkOrderStatus(ctx, r.Organization.ID.String(), &pb.UpdateWorkOrderStatusRequest{
			FactoryId: factory.ID.String(), OrderId: second.ID.String(), State: pb.WorkOrder_STATE_DRAFT,
		})
		require.NoError(t, err)
		second, err = factory.FindWorkOrder(db, second.ID)
		require.NoError(t, err)
		runs, err = second.ListRuns(db)
		require.NoError(t, err)
		expectedRuns := 3 + i
		require.Len(t, runs, expectedRuns, "the status API must start a run for each Backlog entry")
		contexts.EmitBacklogCustomAutomations(db, factory, second)
		runs, err = second.ListRuns(db)
		require.NoError(t, err)
		assert.Len(t, runs, expectedRuns, "repeated delivery must not start another run")
	}
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultArchived, Actor: &r.User})
	require.NoError(t, err)
	settings.StartMode = pb.FactoryCustomAutomation_START_MODE_MANUAL
	_, err = UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, Name: "Inspect task", Settings: settings,
	})
	require.NoError(t, err)
	_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: order.ID.String(),
	})
	require.Error(t, err, "closed tasks are not eligible")
	otherFactory, err := models.CreateFactory(db, r.Organization.ID, "Other factory", "", "")
	require.NoError(t, err)
	otherOrder, err := otherFactory.CreateWorkOrder(db, "Other task", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: otherOrder.ID.String(),
	})
	require.Error(t, err, "tasks from another factory are not eligible")
}

func TestCustomAutomationReviewerUpdatesCustomStage(t *testing.T) {
	agent := &intakeAgent{Component: "runnerClaudeCode"}
	extra := checkoutEnvironmentVar("EXTRA", "keep")
	saved := models.Node{
		ID:  customAutomationPRUpdatedRunnerID,
		Ref: models.NodeRef{Component: &models.ComponentRef{Name: agent.component()}},
		Configuration: map[string]any{
			models.EnableReviewerField: true,
			"environment":              []any{extra, checkoutEnvironmentVar(" REVIEW_MIN_SEVERITY ", automationInputLiteral("P2"))},
		},
	}
	settings := &customAutomationSettings{
		Agent: agent, EnableReviewer: true,
		reviewInputs: map[string]string{"minimum_severity": "P3"},
	}
	edited := editCustomStagePRBranchNode(saved, []models.Node{saved}, settings)
	require.ElementsMatch(t, []any{extra, checkoutEnvironmentVar("REVIEW_MIN_SEVERITY", automationInputLiteral("P3"))}, edited.Configuration["environment"])
	form := &customAutomationSettings{Agent: agent}
	retained := editCustomStagePRBranchNode(edited, []models.Node{edited}, form)
	require.Equal(t, true, retained.Configuration[models.EnableReviewerField])
	require.Equal(t, edited.Configuration["environment"], retained.Configuration["environment"])

	settings.previousReviewInputs = []string{"minimum_severity"}
	settings.reviewInputs = map[string]string{}
	removed := editCustomStagePRBranchNode(edited, []models.Node{edited}, settings)
	require.Equal(t, []any{extra}, removed.Configuration["environment"])

	settings.EnableReviewer = false
	disabled := editCustomStagePRBranchNode(edited, []models.Node{edited}, settings)
	require.NotContains(t, disabled.Configuration, models.EnableReviewerField)
	require.Equal(t, []any{extra}, disabled.Configuration["environment"])
}

func TestCustomAutomationReviewerPreservesCanvasSeverity(t *testing.T) {
	agent := &intakeAgent{Component: "runnerClaudeCode"}
	threshold := checkoutEnvironmentVar("REVIEW_MIN_SEVERITY", "low")
	saved := models.Node{
		ID:  customAutomationPRUpdatedRunnerID,
		Ref: models.NodeRef{Component: &models.ComponentRef{Name: agent.component()}},
		Configuration: map[string]any{
			models.EnableReviewerField: true,
			"environment":              []any{threshold},
		},
	}
	settings := &customAutomationSettings{
		Agent: agent, EnableReviewer: true,
		reviewInputs: map[string]string{"review_instructions": "Check for regressions."},
	}
	edited := editCustomStagePRBranchNode(saved, []models.Node{saved}, settings)
	require.Contains(t, edited.Configuration["environment"], threshold)
}

func TestCustomAutomationImplementReviewerKeepsInputs(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	settings, err := parseCustomAutomationSettings(db, factory, &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC,
		Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
		Steps:     []*pb.FactoryCustomAutomation_Step{{Name: "Check", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "superplane task review collect"}},
	})
	require.NoError(t, err)
	settings.ColumnKey = models.CanvasColumnKeyImplement
	settings.EnableReviewer = true
	settings.reviewInputs = map[string]string{"minimum_severity": "P1"}
	doc, err := buildCustomAutomationCanvas(db, factory, "Check task", settings)
	require.NoError(t, err)
	require.Contains(t, doc.Spec.Nodes[1].Configuration["environment"], checkoutEnvironmentVar("REVIEW_MIN_SEVERITY", automationInputLiteral("P1")))
}

func TestTaskCustomAutomationCheckoutExpressions(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	for _, column := range []string{models.CanvasColumnKeyBacklog, models.CanvasColumnKeyImplement, models.CanvasColumnKeyDone} {
		for _, multiple := range []bool{false, true} {
			name := column + "/single"
			if multiple {
				name = column + "/multiple"
			}
			t.Run(name, func(t *testing.T) {
				input := &pb.FactoryCustomAutomation_Settings{
					StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
					Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
					Steps:     []*pb.FactoryCustomAutomation_Step{{Name: "Check", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "true"}},
				}
				if multiple {
					input.Triggers = []*pb.FactoryCustomAutomation_StartTrigger{
						{StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL},
						{StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC},
					}
				}
				settings, err := parseCustomAutomationSettings(db, factory, input)
				require.NoError(t, err)
				settings.ColumnKey = column
				doc, err := buildCustomAutomationCanvas(db, factory, "Check task", settings)
				require.NoError(t, err)
				require.Empty(t, expressionvalidation.ValidateCanvasExpressions(r.Registry, doc.Nodes()))
			})
		}
	}
}

func TestBacklogScheduledCustomAutomationCreatesATask(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	prompt := "Look up broken ESLint rules and create a task for the simplest one."
	settings := &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED,
		Schedule:  &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 1},
		Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
		Steps: []*pb.FactoryCustomAutomation_Step{
			{Name: "Find a rule", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: prompt},
		},
	}
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), Name: "ESLint tasks", ColumnKey: "backlog", Settings: settings,
	})
	require.NoError(t, err)
	described := created.GetCustomAutomation().GetSettings()
	require.Len(t, described.GetSteps(), 1)
	assert.Equal(t, prompt, described.GetSteps()[0].GetPrompt())
	assert.NotContains(t, described.GetSteps()[0].GetPrompt(), "/tmp/proposal.json")

	canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId()))
	require.NoError(t, err)
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	require.NoError(t, err)
	trigger := findComponentNode(t, version.Nodes, "schedule")
	assert.Equal(t, "cron", trigger.Configuration["type"])
	now := time.Now()
	require.NoError(t, db.Create(&models.CanvasNode{
		WorkflowID: canvas.ID, NodeID: "schedule-orphan", Name: "Schedule", Type: models.NodeTypeTrigger,
		State: models.CanvasNodeStateReady, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "schedule"}}),
		Configuration: datatypes.NewJSONType(map[string]any{}), Metadata: datatypes.NewJSONType(map[string]any{}),
		Position: datatypes.NewJSONType(models.Position{}), CreatedAt: &now, UpdatedAt: &now,
	}).Error)
	started, err := RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: canvas.ID.String(),
	})
	require.NoError(t, err)
	require.NotEmpty(t, started.GetRunId())
	run, err := models.FindCanvasRunInTransaction(db, canvas.ID, uuid.MustParse(started.GetRunId()))
	require.NoError(t, err)
	assert.Equal(t, trigger.ID, run.NodeID)
	assert.Equal(t, "0 9 * * *", trigger.Configuration["cronExpression"])
	agent := findComponentNode(t, version.Nodes, "runnerClaudeCode")
	assert.Equal(t, backlogTaskRunnerName, agent.Name)
	env := environmentVars(t, agent.Configuration["environment"])
	assert.Equal(t, "main", env["BASE"])
	assert.NotContains(t, env, "PR_NUMBER")
	steps, _ := agent.Configuration["steps"].([]any)
	require.Len(t, steps, 1)
	publishedPrompt, _ := steps[0].(map[string]any)["prompt"].(string)
	assert.Contains(t, publishedPrompt, prompt)
	assert.Contains(t, publishedPrompt, "create_task")
	assert.NotContains(t, publishedPrompt, "/tmp/proposal.json")
	for _, node := range version.Nodes {
		assert.NotEqual(t, "if", node.ComponentName())
		assert.NotEqual(t, "createWorkOrder", node.ComponentName())
		assert.NotEqual(t, "addRunError", node.ComponentName())
		assert.NotEqual(t, "onWorkOrder", node.ComponentName())
	}
	for _, edge := range version.Edges {
		assert.Equal(t, customAutomationRunnerID, edge.TargetID)
	}

	settings.Steps[0].Prompt = "Find the next ESLint rule."
	updated, err := UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: canvas.ID.String(), Name: "ESLint tasks", Settings: settings,
	})
	require.NoError(t, err)
	assert.Equal(t, "Find the next ESLint rule.", updated.GetCustomAutomation().GetSettings().GetSteps()[0].GetPrompt())
	version, err = models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	require.NoError(t, err)
	agent = findComponentNode(t, version.Nodes, "runnerClaudeCode")
	steps, _ = agent.Configuration["steps"].([]any)
	require.Len(t, steps, 1)
	publishedPrompt, _ = steps[0].(map[string]any)["prompt"].(string)
	assert.Equal(t, 1, strings.Count(publishedPrompt, "call the create_task tool."))
}

func TestCustomAutomationMultipleTriggers(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	settings := &pb.FactoryCustomAutomation_Settings{
		Agent: &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
		Steps: []*pb.FactoryCustomAutomation_Step{
			{Name: "Find a rule", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Find a task."},
		},
		Triggers: []*pb.FactoryCustomAutomation_StartTrigger{
			{StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED, Schedule: &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 1}},
			{StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC},
			{StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED, Schedule: &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 18 * * *", UtcOffset: 1}},
		},
	}
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), Name: "ESLint tasks", ColumnKey: "backlog", Settings: settings,
	})
	require.NoError(t, err)
	automationID := created.GetCustomAutomation().GetAutomation().GetId()
	assertCustomAutomationTriggers(t, created.GetCustomAutomation().GetSettings(), settings.GetTriggers())
	assert.Equal(t, "Find a task.", created.GetCustomAutomation().GetSettings().GetSteps()[0].GetPrompt())
	assert.NotContains(t, created.GetCustomAutomation().GetSettings().GetSteps()[0].GetPrompt(), "/tmp/proposal.json")

	canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, uuid.MustParse(automationID))
	require.NoError(t, err)
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	require.NoError(t, err)
	schedules := 0
	var runner *models.Node
	for i := range version.Nodes {
		node := &version.Nodes[i]
		if node.ComponentName() == "schedule" {
			schedules++
		}
		if node.ComponentName() != "runnerClaudeCode" {
			continue
		}
		require.Nil(t, runner)
		runner = node
	}
	assert.Equal(t, 2, schedules)
	require.NotNil(t, runner)
	assert.Equal(t, backlogTaskRunnerName, runner.Name)
	assert.Equal(t, customAutomationRunnerID, runner.ID)
	env := environmentVars(t, runner.Configuration["environment"])
	assert.Contains(t, env["REPO"], "workOrder?.repository")
	assert.Contains(t, env["BASE"], "main")
	assert.NotContains(t, env, "PR_NUMBER")
	steps, _ := runner.Configuration["steps"].([]any)
	require.Len(t, steps, 1)
	assert.Contains(t, steps[0].(map[string]any)["prompt"], "create_task")
	assert.NotContains(t, steps[0].(map[string]any)["prompt"], "/tmp/proposal.json")
	for _, node := range version.Nodes {
		assert.NotEqual(t, "if", node.ComponentName())
		assert.NotEqual(t, "createWorkOrder", node.ComponentName())
		assert.NotEqual(t, "addRunError", node.ComponentName())
	}
	for _, edge := range version.Edges {
		assert.Equal(t, runner.ID, edge.TargetID)
	}
	trigger := customAutomationNode([]models.Node(version.Nodes), customAutomationTaskTriggerID)
	require.NotNil(t, trigger)
	template, _ := trigger.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
	assert.Equal(t, "automatic", template["startMode"])

	order, err := factory.CreateWorkOrder(db, "Inspect this task", "Task context", &r.User, nil, nil)
	require.NoError(t, err)
	contexts.EmitWorkOrderCreated(db, factory, order)
	runs, err := order.ListRuns(db)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: order.ID.String(),
	})
	require.Error(t, err, "a task event does not allow a manual start")

	settings.Triggers = append([]*pb.FactoryCustomAutomation_StartTrigger{
		{StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL},
	}, settings.GetTriggers()...)
	updated, err := UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, Name: "ESLint tasks", Settings: settings,
	})
	require.NoError(t, err)
	assertCustomAutomationTriggers(t, updated.GetCustomAutomation().GetSettings(), settings.GetTriggers())

	canvas, err = models.FindCanvasInTransaction(db, r.Organization.ID, canvas.ID)
	require.NoError(t, err)
	version, err = models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	require.NoError(t, err)
	renamed, err := UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, Name: "ESLint Error Fixer", Settings: settings,
	})
	require.NoError(t, err)
	assert.Equal(t, "ESLint Error Fixer", renamed.GetCustomAutomation().GetAutomation().GetName())
	assertCustomAutomationTriggers(t, renamed.GetCustomAutomation().GetSettings(), settings.GetTriggers())
	started, err := RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	require.NotEmpty(t, started.GetRunId())

	duplicate := proto.Clone(settings).(*pb.FactoryCustomAutomation_Settings)
	duplicate.Triggers = append(duplicate.Triggers, &pb.FactoryCustomAutomation_StartTrigger{StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC})
	_, err = UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, Name: "ESLint tasks", Settings: duplicate,
	})
	code, _, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	require.Equal(t, codes.InvalidArgument, code)
	described, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID,
	})
	require.NoError(t, err)
	assertCustomAutomationTriggers(t, described.GetCustomAutomation().GetSettings(), settings.GetTriggers())

	_, err = ResetOrganizationBuiltInAutomations(ctx, r.Organization.ID, deps)
	require.NoError(t, err)
	described, err = DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID,
	})
	require.NoError(t, err)
	assertCustomAutomationTriggers(t, described.GetCustomAutomation().GetSettings(), settings.GetTriggers())

	previous := factory.OnboardingConfigValue()
	repository := "acme/new-app"
	branch := "develop"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		AppRepository: &repository, BacklogRepository: &repository, DefaultBranch: &branch,
	}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return reconcileFactoryRepository(ctx, tx, deps, factory, r.User,
			previous.VCSIntegrationID, previous.VCSIntegrationID, previous.AppRepository,
			previous.BacklogRepository, previous.DefaultBranch, repository, true)
	}))
	canvas, err = models.FindCanvasInTransaction(db, r.Organization.ID, canvas.ID)
	require.NoError(t, err)
	version, err = models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	require.NoError(t, err)
	runner = nil
	for i := range version.Nodes {
		node := &version.Nodes[i]
		if node.ComponentName() != "runnerClaudeCode" {
			continue
		}
		require.Nil(t, runner)
		runner = node
	}
	require.NotNil(t, runner)
	env = environmentVars(t, runner.Configuration["environment"])
	assert.Contains(t, env["REPO"], "workOrder?.repository")
	assert.Contains(t, env["REPO"], repository)
	assert.Contains(t, env["BASE"], branch)
}

func customAutomationSettingsWithResolvedTriggers(settings *pb.FactoryCustomAutomation_Settings) *pb.FactoryCustomAutomation_Settings {
	expected := proto.Clone(settings).(*pb.FactoryCustomAutomation_Settings)
	if len(expected.Triggers) == 0 {
		expected.Triggers = []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: expected.StartMode, Schedule: expected.Schedule}}
	}
	for _, trigger := range expected.Triggers {
		if len(trigger.RunContext) > 0 {
			continue
		}
		context := "task"
		if trigger.StartMode == pb.FactoryCustomAutomation_START_MODE_SCHEDULED || trigger.StartMode == pb.FactoryCustomAutomation_START_MODE_WEBHOOK || (expected.RunsOnTask != nil && !*expected.RunsOnTask) {
			context = "workspace"
		}
		trigger.RunContext = []string{context}
	}
	return expected
}

func assertCustomAutomationTriggers(t *testing.T, settings *pb.FactoryCustomAutomation_Settings, want []*pb.FactoryCustomAutomation_StartTrigger) {
	t.Helper()
	require.Len(t, settings.GetTriggers(), len(want))
	for i, trigger := range want {
		assert.Equal(t, trigger.GetStartMode(), settings.GetTriggers()[i].GetStartMode())
		assert.Equal(t, trigger.GetSchedule().GetCronExpression(), settings.GetTriggers()[i].GetSchedule().GetCronExpression())
		assert.Equal(t, trigger.GetSchedule().GetUtcOffset(), settings.GetTriggers()[i].GetSchedule().GetUtcOffset())
	}
}

func findComponentNode(t *testing.T, nodes []models.Node, name string) *models.Node {
	t.Helper()
	for i := range nodes {
		if nodes[i].ComponentName() == name {
			return &nodes[i]
		}
	}
	t.Fatalf("component %s not found", name)
	return nil
}

func TestVerifyCustomAutomationRunsOncePerWorkspaceRepositoryPullRequest(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	_, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
		Repository: "acme/web",
		Access:     models.FactoryContextRepoAccessWrite,
	})
	require.NoError(t, err)
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "review", "start-review")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry},
	})
	require.NoError(t, err)
	api := openHandOffPullRequest("acme/app", 42, "feat/api")
	api.Head.SHA = github.Ptr("api-sha")
	web := openHandOffPullRequest("acme/web", 7, "feat/web")
	web.Head.SHA = github.Ptr("web-sha")
	original := newFactoryGitHubAPI
	newFactoryGitHubAPI = func(*gorm.DB, IntakeDependencies, *models.Factory) (factoryGitHubAPI, error) {
		return &fakeFactoryGitHub{pullRequests: map[string]*github.PullRequest{"acme/app#42": api, "acme/web#7": web}}, nil
	}
	t.Cleanup(func() { newFactoryGitHubAPI = original })
	handOff, err := HandOffWorkOrder(ctx, IntakeDependencies{}, r.Organization.ID.String(), HandOffWorkOrderRequest{
		FactoryID:       factory.ID.String(),
		Title:           "Ship refunds in API and web",
		Plan:            "# Plan",
		Column:          HandOffColumnVerify,
		PullRequestURL:  "https://github.com/acme/app/pull/42",
		PullRequestURLs: []string{"https://github.com/acme/web/pull/7"},
	})
	require.NoError(t, err)
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), Name: "Verify changes", ColumnKey: "verify",
		Settings: &pb.FactoryCustomAutomation_Settings{
			StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
			Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
			Steps: []*pb.FactoryCustomAutomation_Step{
				{Name: "Test", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "make test"},
			},
		},
	})
	require.NoError(t, err)
	automationID := created.GetCustomAutomation().GetAutomation().GetId()

	started, err := RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: handOff.Order.GetId(),
	})
	require.NoError(t, err)
	var events []models.CanvasEvent
	require.NoError(t, db.Where("workflow_id = ?", automationID).Find(&events).Error)
	require.Len(t, events, 2)
	// Read the response as JSON to verify the API field and its legacy counterpart.
	receipt, err := protojson.Marshal(started)
	require.NoError(t, err)
	var runIDs struct {
		RunID  string   `json:"runId"`
		RunIDs []string `json:"runIds"`
	}
	require.NoError(t, json.Unmarshal(receipt, &runIDs))
	require.ElementsMatch(t, []string{events[0].RunID.String(), events[1].RunID.String()}, runIDs.RunIDs)
	require.Equal(t, runIDs.RunIDs[0], runIDs.RunID)

	startedRepositories := func() []string {
		var events []models.CanvasEvent
		require.NoError(t, db.Where("workflow_id = ?", automationID).Find(&events).Error)
		repositories := make([]string, 0, len(events))
		for _, event := range events {
			payload := models.RootEventSourcePayload(event.Data.Data()).(map[string]any)
			repositories = append(repositories, payload["repository"].(map[string]any)["full_name"].(string))
		}
		return repositories
	}
	assert.ElementsMatch(t, []string{"acme/app", "acme/web"}, startedRepositories(), "each pull request must start a run on its own repository")

	trigger, err := models.FindCanvasNode(db, uuid.MustParse(automationID), customAutomationTriggerID)
	require.NoError(t, err)
	configuration := trigger.Configuration.Data()
	configuration["repository"] = "acme/app"
	require.NoError(t, db.Model(&models.CanvasNode{}).
		Where("workflow_id = ? AND node_id = ?", trigger.WorkflowID, trigger.NodeID).
		Update("configuration", datatypes.NewJSONType(configuration)).Error)
	_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: handOff.Order.GetId(),
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"acme/app", "acme/web", "acme/app"}, startedRepositories(), "an automation saved for one repository must not check out another repository's pull request")
	api.Draft = github.Ptr(true)
	_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: handOff.Order.GetId(),
	})
	require.NoError(t, err)
	require.Len(t, startedRepositories(), 4, "ordinary Verify tasks may run on drafts")

	// A link from another automation cannot select a PR for this review.
	foreignID := events[0].RunID.String()
	automationID = createReviewCheckAutomation(t, r, db, factory).String()
	web.Draft = github.Ptr(true)
	_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: handOff.Order.GetId(),
	})
	require.ErrorContains(t, err, "draft")
	require.Empty(t, startedRepositories())
	api.Draft = github.Ptr(false)
	web.Draft = github.Ptr(false)
	started, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, WorkOrderId: handOff.Order.GetId(),
	})
	require.NoError(t, err)
	require.Len(t, started.RunIds, 2)
	require.NoError(t, db.Where("workflow_id = ?", automationID).Find(&events).Error)
	require.Len(t, events, 2)
	// A review link identifies one PR, even when its task has several.
	req := &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: automationID, ReviewRunId: foreignID,
	}
	_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), req)
	require.Error(t, err)
	// The check URL is available once its node executes. A webhook run
	// can have a root event without a pull request activity record.
	check := support.CreateCanvasNodeExecution(t, uuid.MustParse(automationID), reviewCheckNodeID, events[0].ID, events[0].ID)
	req.ReviewRunId = check.RunID.String()
	req.WorkOrderId = handOff.Order.GetId()
	_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), req)
	require.Error(t, err)
	req.WorkOrderId = ""

	// Restoring the publisher creates a new node. The link on the earlier
	// GitHub check must still point to exactly one pull request.
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	id := uuid.MustParse(automationID)
	saved, err := service.Read(ctx, r.Organization.ID, id)
	require.NoError(t, err)
	disabled := strings.Replace(saved.YAML, "publish_review_check: true", "publish_review_check: false", 1)
	_, err = service.Update(ctx, r.Organization.ID, id, r.User, disabled, nil)
	require.NoError(t, err)
	_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), req)
	require.ErrorContains(t, err, "no longer publishes")
	_, err = service.Update(ctx, r.Organization.ID, id, r.User, saved.YAML, nil)
	require.NoError(t, err)

	api.Head.SHA = github.Ptr("updated-api")
	web.Head.SHA = github.Ptr("updated-web")
	retried, err := RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), req)
	require.NoError(t, err)
	require.Len(t, retried.RunIds, 1)
	require.Len(t, startedRepositories(), 3)
	var retry models.CanvasEvent
	require.NoError(t, db.First(&retry, "id = ?", retried.EventId).Error)
	payload := models.RootEventSourcePayload(retry.Data.Data()).(map[string]any)
	prior := models.RootEventSourcePayload(events[0].Data.Data()).(map[string]any)
	require.Equal(t, prior["repository"], payload["repository"])
	trigger, err = models.FindCanvasNode(db, uuid.MustParse(automationID), customAutomationTriggerID)
	require.NoError(t, err)
	// A force-push can restore a head that was reviewed against another base.
	payload["action"] = "synchronize"
	for _, base := range []string{"old-base", "new-base"} {
		payload["pull_request"].(map[string]any)["base"] = map[string]any{"sha": base}
		for _, want := range []bool{true, false} {
			_, created, err := contexts.CreateFactoryPullRequestEvent(db, trigger, "github.pullRequest", payload)
			require.NoError(t, err)
			require.Equal(t, want, created)
		}
	}
	// Attaching a second PR to the task replays the first PR as an opened snapshot.
	payload["action"] = "opened"
	pull := payload["pull_request"].(map[string]any)
	pull["updated_at"] = time.Now().UTC().Format(time.RFC3339)
	canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, trigger.WorkflowID)
	require.NoError(t, err)
	snapshot := customAutomationStart{payloadType: "github.pullRequest", payload: payload}
	duplicate, err := emitCustomAutomationStart(db, canvas, trigger, snapshot, true)
	require.NoError(t, err)
	require.Nil(t, duplicate)
	// A real push to another commit and back must produce both events.
	payload["action"] = "synchronize"
	head := pull["head"].(map[string]any)
	for _, sha := range []any{"next", head["sha"]} {
		head["sha"] = sha
		_, created, err := contexts.CreateFactoryPullRequestEvent(db, trigger, "github.pullRequest", payload)
		require.NoError(t, err)
		require.True(t, created)
	}
	for _, action := range []string{"ready_for_review", "edited"} {
		payload["action"] = action
		if action == "edited" {
			payload["changes"] = map[string]any{"title": map[string]any{"from": "old title"}}
			_, created, err := contexts.CreateFactoryPullRequestEvent(db, trigger, "github.pullRequest", payload)
			require.NoError(t, err)
			require.False(t, created)
			payload["changes"] = map[string]any{"base": map[string]any{"ref": map[string]any{"from": "main"}}}
		}
		for _, want := range []bool{true, false} {
			_, created, err := contexts.CreateFactoryPullRequestEvent(db, trigger, "github.pullRequest", payload)
			require.NoError(t, err)
			require.Equal(t, want, created)
		}
	}
	repo := payload["repository"].(map[string]any)["full_name"].(string)
	require.Equal(t, map[string]string{"acme/app": "updated-api", "acme/web": "updated-web"}[repo],
		payload["pull_request"].(map[string]any)["head"].(map[string]any)["sha"])
}

func TestCustomAutomationGraphUsesProviderAndFocusedSettings(t *testing.T) {
	for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
		t.Run(provider, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			factory := seedHandOffFactory(t, r, db)
			integrationID := uuid.NewString()
			branch := "develop"
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
				VCSProvider:      &provider,
				VCSIntegrationID: &integrationID,
				DefaultBranch:    &branch,
			}))
			prompt := "Review the pull request."
			command := "make test"
			settings, err := parseCustomAutomationSettings(db, factory, &pb.FactoryCustomAutomation_Settings{
				StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC,
				Agent: &pb.FactoryAppTemplateAgent{
					Component:                 "runnerClaudeCode",
					Model:                     "claude-sonnet-4-6",
					CredentialSource:          runner.CredentialsSourceIntegration,
					CredentialIntegrationName: "Claude",
				},
				ExecutionTimeoutSeconds: 7200,
				Steps: []*pb.FactoryCustomAutomation_Step{
					{Name: "Review", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: prompt},
					{
						Name:    "Test",
						Type:    pb.FactoryCustomAutomation_Step_TYPE_BASH,
						Command: command,
						Secrets: []string{"deploy-credentials"},
					},
				},
			})
			require.NoError(t, err)

			doc, err := buildCustomAutomationCanvas(db, factory, "Verify changes", settings)
			require.NoError(t, err)
			require.Len(t, doc.Spec.Nodes, 2)
			trigger := doc.Spec.Nodes[0]
			agent := doc.Spec.Nodes[1]

			assert.Equal(t, prFeedbackTriggerComponent(provider), trigger.Component)
			assert.Equal(t, prFeedbackTriggerActions(provider), trigger.Configuration["actions"])
			assert.Equal(t, integrationID, trigger.Integration.ID)
			template := trigger.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
			assert.Equal(t, models.FactoryAppTemplateCustomAutomationID, template["id"])
			assert.Equal(t, "automatic", template["startMode"])
			assert.Equal(t, "runnerClaudeCode", agent.Component)
			assert.Equal(t, "claude-sonnet-4-6", agent.Configuration["model"])
			assert.Equal(t, 7200, agent.Configuration["executionTimeoutSeconds"])
			assert.Equal(t, []any{
				map[string]any{"name": "Review", "type": runner.AgentStepPrompt, "prompt": prompt},
				map[string]any{"name": "Test", "type": runner.AgentStepBash, "command": command, "secrets": []any{"deploy-credentials"}},
			}, agent.Configuration["steps"])
			environmentFrom := agent.Configuration["environmentFrom"].([]any)
			require.Len(t, environmentFrom, 2)
			secretSource := environmentFrom[1].(map[string]any)
			assert.Equal(t, runner.EnvironmentFromSourceSecret, secretSource["source"])
			assert.Equal(t, "deploy-credentials", secretSource["secret"].(map[string]any)["secret"])
			got := environmentVars(t, agent.Configuration["environment"])
			assert.Equal(t, models.WorkspaceRepositoriesExpression, trigger.Configuration["repository"])
			assert.Equal(t, prFeedbackEventRepositoryExpression, got["REPO"], "the run must check out the repository of its pull request")
			assert.Equal(t, prFeedbackEventRepositoryExpression, got["SOURCE_REPO"])
			assert.Equal(t, runner.WorkspaceContextRepoURL(provider, prFeedbackEventRepositoryExpression, ""), got["REPO_URL"])
			assert.NotContains(t, got, "BASE")
			assert.Equal(t, prFeedbackPRNumberExpression(), got["PR_NUMBER"])
			assert.Equal(t, prFeedbackPRHeadExpression(), got["PR_HEAD"])
			_, err = structpb.NewStruct(agent.Configuration)
			require.NoError(t, err)
		})
	}
}

func TestBitbucketCustomAutomationListensOnEveryRepositoryWithMultiRepoTasks(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	provider := models.ProviderBitbucket
	integrationID := uuid.NewString()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSProvider: &provider, VCSIntegrationID: &integrationID}))
	settings, err := parseCustomAutomationSettings(db, factory, &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC,
		Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
		Steps: []*pb.FactoryCustomAutomation_Step{
			{Name: "Test", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "make test"},
		},
	})
	require.NoError(t, err)

	doc, err := buildCustomAutomationCanvas(db, factory, "Verify changes", settings)
	require.NoError(t, err)

	assert.Equal(t, models.WorkspaceRepositoriesExpression, doc.Spec.Nodes[0].Configuration["repository"])
	got := environmentVars(t, doc.Spec.Nodes[1].Configuration["environment"])
	assert.Equal(t, prFeedbackEventRepositoryExpression, got["REPO"], "the run must check out the repository of its pull request")
	assert.Equal(t, runner.WorkspaceContextRepoURL(provider, prFeedbackEventRepositoryExpression, ""), got["REPO_URL"])
	assert.NotContains(t, got, "BASE")
}

func TestCustomAutomationOmitsBaseWhenWorkspaceBranchIsEmpty(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := uuid.NewString()
	empty := ""
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &integrationID,
		DefaultBranch:    &empty,
	}))

	settings, err := parseCustomAutomationSettings(db, factory, &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
		Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
		Steps: []*pb.FactoryCustomAutomation_Step{
			{Name: "Lint", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "make lint"},
		},
	})
	require.NoError(t, err)
	doc, err := buildCustomAutomationCanvas(db, factory, "Verify changes", settings)
	require.NoError(t, err)

	_, hasBase := environmentVars(t, doc.Spec.Nodes[1].Configuration["environment"])["BASE"]
	assert.False(t, hasBase)
}

func TestCreateCustomAutomationRejectsOtherWorkspaceSubscription(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	subscription := true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))

	_, err := CreateFactoryCustomAutomation(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(),
		Settings: &pb.FactoryCustomAutomation_Settings{
			StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
			Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode", CredentialSource: runner.CredentialsSourceSubscription},
			Steps:     []*pb.FactoryCustomAutomation_Step{{Name: "Review", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Review the changes."}},
		},
	})
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	require.ErrorContains(t, err, "matching subscription")
}

func TestCursorCustomAutomationValidatesAndRestoresOwnerVariant(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	orgID := r.Organization.ID
	owner := support.CreateUser(t, r, orgID)
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	connectCursorForTest(t, db, orgID, owner.ID, cursor.Model{ID: "composer", Variants: []cursor.Variant{{Name: "Fast", Params: []cursor.Parameter{{ID: "fast", Value: "true"}}}}})
	integrationID := createReadyOnboardingIntegration(t, orgID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID, AgentHarness: proto.String(models.FactoryOnboardingAgentHarnessCursor),
		CodexSubscription: proto.Bool(true), MemberSubscriptionProvider: proto.String("cursor"), CodexDefaultOwnerID: proto.String(owner.ID.String())}))
	r.Registry.Integrations["github"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{Triggers: []core.Trigger{impl.NewDummyIntegrationTrigger(impl.DummyIntegrationTriggerOptions{Name: "github.onPullRequest"})}})
	deps := onboardingDeps(r)
	agent := &pb.FactoryAppTemplateAgent{Component: models.CursorRunnerComponent, CredentialSource: runner.CredentialsSourceSubscription, Model: "composer", CursorVariant: "fast=true"}
	created, err := CreateFactoryCustomAutomation(ctx, deps, orgID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), Name: "Review changes", Settings: &pb.FactoryCustomAutomation_Settings{StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
			Agent: agent, Steps: []*pb.FactoryCustomAutomation_Step{{Name: "Review", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Review the pull request."}}}})
	require.NoError(t, err)
	id := created.GetCustomAutomation().GetAutomation().GetId()
	describe := func() *pb.FactoryCustomAutomation_Settings {
		result, err := DescribeFactoryCustomAutomation(ctx, orgID.String(), &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id})
		require.NoError(t, err)
		return result.CustomAutomation.Settings
	}
	settings := describe()
	require.Equal(t, "fast=true", settings.Agent.CursorVariant)
	settings.Agent.CursorVariant = "fast=false"
	update := &pb.UpdateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id, Name: "Review", Settings: settings}
	_, err = UpdateFactoryCustomAutomation(ctx, deps, orgID.String(), update)
	require.Error(t, err)
	update.Settings = describe()
	require.Equal(t, "fast=true", update.Settings.Agent.CursorVariant)
	update.Settings.Steps[0].Prompt = "Review the updated files."
	_, err = UpdateFactoryCustomAutomation(ctx, deps, orgID.String(), update)
	require.NoError(t, err)
	require.Equal(t, "fast=true", describe().Agent.CursorVariant)
	require.Nil(t, r.Registry.Actions[models.CursorRunnerComponent])

	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	exported, err := service.Read(ctx, orgID, uuid.MustParse(id))
	require.NoError(t, err)
	placement := automations.Placement{OrganizationID: orgID, FactoryID: factory.ID, Stage: exported.Stage}
	doc, err := service.Validate(ctx, placement, exported.YAML)
	require.NoError(t, err)
	require.NotNil(t, doc.Agent)
	require.Equal(t, "fast=true", doc.Agent.CursorVariant)
	support.SetHostedDefaultModel(t, "hosted-model")
	require.NoError(t, models.DisableExperimentalFeature(orgID, features.FeatureCursor))
	_, err = service.Validate(ctx, placement, exported.YAML)
	require.ErrorIs(t, err, models.ErrCursorFeatureDisabled)
}

func TestCustomAutomationPreservesSubscriptionAgentOnUpdate(t *testing.T) {
	for _, model := range []string{"", "gpt-5.4"} {
		t.Run("model="+model, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			seedAutomationTestFleets(t, "e1-large-amd64")
			factory := seedHandOffFactory(t, r, db)
			integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
			subscription := true
			harness := models.FactoryOnboardingAgentHarnessCodex
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
				VCSIntegrationID:  &integrationID,
				AgentHarness:      &harness,
				CodexSubscription: &subscription,
			}))
			// GitHub setup is external to saving the agent configuration.
			r.Registry.Integrations["github"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
				Triggers: []core.Trigger{impl.NewDummyIntegrationTrigger(impl.DummyIntegrationTriggerOptions{Name: "github.onPullRequest"})},
			})
			ctx := onboardingContext(r)
			deps := onboardingDeps(r)
			organizationID := r.Organization.ID.String()
			connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
			require.NoError(t, err)
			require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{
				{Model: "gpt-5.4"}, {Model: "gpt-5.5"},
			}, time.Now()))
			require.NoError(t, db.Model(connection).Updates(map[string]any{
				"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("test-bundle"),
			}).Error)

			var agent *pb.FactoryAppTemplateAgent
			if model != "" {
				agent = &pb.FactoryAppTemplateAgent{
					Component: "runnerCodex", Model: model, CredentialSource: runner.CredentialsSourceSubscription,
				}
			}
			created, err := CreateFactoryCustomAutomation(ctx, deps, organizationID, &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(),
				Name:      "Review changes",
				Settings: &pb.FactoryCustomAutomation_Settings{
					StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
					Agent:     agent,
					Steps:     []*pb.FactoryCustomAutomation_Step{{Name: "Review", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Review the pull request."}},
				},
			})
			require.NoError(t, err)
			automationID := created.GetCustomAutomation().GetAutomation().GetId()
			described, err := DescribeFactoryCustomAutomation(ctx, organizationID, &pb.DescribeFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: automationID,
			})
			require.NoError(t, err)
			settings := described.GetCustomAutomation().GetSettings()
			require.Equal(t, "runnerCodex", settings.GetAgent().GetComponent())
			require.Equal(t, runner.CredentialsSourceSubscription, settings.GetAgent().GetCredentialSource())
			require.Equal(t, model, settings.GetAgent().GetModel())
			settings.Agent.Model = "gpt-5.5"
			settings.Steps[0].Prompt = "Review the changed files."
			_, err = UpdateFactoryCustomAutomation(ctx, deps, organizationID, &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: automationID, Name: "Review changed files", Settings: settings,
			})
			require.NoError(t, err)
			saved, err := DescribeFactoryCustomAutomation(ctx, organizationID, &pb.DescribeFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: automationID,
			})
			require.NoError(t, err)
			assert.Equal(t, "Review changed files", saved.GetCustomAutomation().GetAutomation().GetName())
			assert.Equal(t, "Review the changed files.", saved.GetCustomAutomation().GetSettings().GetSteps()[0].GetPrompt())
			assert.Equal(t, "runnerCodex", saved.GetCustomAutomation().GetSettings().GetAgent().GetComponent())
			assert.Equal(t, runner.CredentialsSourceSubscription, saved.GetCustomAutomation().GetSettings().GetAgent().GetCredentialSource())
			assert.Equal(t, "gpt-5.5", saved.GetCustomAutomation().GetSettings().GetAgent().GetModel())
			node, err := models.FindCanvasNode(db, uuid.MustParse(automationID), customAutomationRunnerID)
			require.NoError(t, err)
			assert.Equal(t, "gpt-5.5", node.Configuration.Data()["model"])

			settings.Agent.Model = "outside-the-subscription"
			_, err = UpdateFactoryCustomAutomation(ctx, deps, organizationID, &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: automationID, Name: "Review changed files", Settings: settings,
			})
			require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))

			settings.Agent.Model = ""
			_, err = UpdateFactoryCustomAutomation(ctx, deps, organizationID, &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: automationID, Name: "Review changed files", Settings: settings,
			})
			require.NoError(t, err)
			node, err = models.FindCanvasNode(db, uuid.MustParse(automationID), customAutomationRunnerID)
			require.NoError(t, err)
			assert.NotContains(t, node.Configuration.Data(), "model", "Default must not apply a BYOK model")
		})
	}
}

func TestCustomAutomationUsesTheWorkspaceAgentWhenTheHarnessDiffers(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	customID := createReadyOnboardingIntegration(t, r.Organization.ID, models.CustomLLMAppName)
	claudeID := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID:   &vcsID,
		AgentIntegrationID: &customID,
	}))
	custom, err := models.FindIntegrationInTransaction(db, r.Organization.ID, uuid.MustParse(customID))
	require.NoError(t, err)
	claude, err := models.FindIntegrationInTransaction(db, r.Organization.ID, uuid.MustParse(claudeID))
	require.NoError(t, err)
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	settings := &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED,
		Schedule:  &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 1},
		Agent: &pb.FactoryAppTemplateAgent{
			Component:                 "runnerClaudeCode",
			Model:                     "claude-sonnet-5",
			CredentialSource:          runner.CredentialsSourceIntegration,
			CredentialIntegrationName: claude.InstallationName,
		},
		Steps: []*pb.FactoryCustomAutomation_Step{
			{Name: "Find a rule", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Find a task."},
		},
	}
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), Name: "ESLint tasks", ColumnKey: models.CanvasColumnKeyBacklog, Settings: settings,
	})
	require.NoError(t, err)
	agent := created.GetCustomAutomation().GetSettings().GetAgent()
	assert.Equal(t, "runnerClaudeCode", agent.GetComponent())
	assert.Equal(t, "claude-sonnet-5", agent.GetModel())
	assert.Equal(t, claude.InstallationName, agent.GetCredentialIntegrationName())
	assert.NotEqual(t, custom.InstallationName, agent.GetCredentialIntegrationName())
}

func TestCustomAutomationSuperPlaneAgentOmitsCredentials(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &integrationID,
	}))
	r.Registry.Integrations["github"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		Triggers: []core.Trigger{impl.NewDummyIntegrationTrigger(impl.DummyIntegrationTriggerOptions{Name: "github.onPullRequest"})},
	})
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	provider := models.UsageProviderOpenRouter
	modelName := "claude-sonnet-4-6"
	const selectedModel = "claude-opus-4-6"
	_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      provider,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		ManagementKey: []byte("test-provisioning-key"),
		AllowedModels: datatypes.JSONSlice[string]{modelName, selectedModel},
	})
	require.NoError(t, err)
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
		DefaultHostedProvider: &provider,
		DefaultHostedModel:    &modelName,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		db := database.DB(context.Background())
		_, _ = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{})
		_ = db.Where("provider = ?", provider).Delete(&models.HostedLLMProvider{}).Error
	})
	ctx := onboardingContext(r)
	deps := onboardingDeps(r)
	organizationID := r.Organization.ID.String()
	settings := &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC,
		Agent: &pb.FactoryAppTemplateAgent{
			Component:        models.SuperPlaneRunnerComponent,
			CredentialSource: runner.CredentialsSourceHosted,
		},
		Steps: []*pb.FactoryCustomAutomation_Step{
			{Name: "Deploy", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "true"},
		},
	}
	created, err := CreateFactoryCustomAutomation(ctx, deps, organizationID, &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(),
		Name:      "Preview Environment",
		Settings:  settings,
	})
	require.NoError(t, err)
	automationID := created.GetCustomAutomation().GetAutomation().GetId()
	canvasID := uuid.MustParse(automationID)

	node := requireSuperPlaneAutomationNode(t, db, canvasID)
	assert.Equal(t, models.CanvasNodeStateReady, node.State)
	assert.Nil(t, node.StateReason)
	assert.NotContains(t, node.Configuration.Data(), "credentials")
	assert.NotContains(t, node.Configuration.Data(), "model")

	reason := "credentials is not supported on Run SuperPlane Agent"
	broken := node.Configuration.Data()
	broken["credentials"] = map[string]any{"source": runner.CredentialsSourceHosted}
	node.Configuration = datatypes.NewJSONType(broken)
	node.State = models.CanvasNodeStateError
	node.StateReason = &reason
	require.NoError(t, db.Save(node).Error)

	settings.Agent.Model = models.FormatSelectableLLMModelKey(models.UsageFundingSourceHosted, provider, selectedModel)
	_, err = UpdateFactoryCustomAutomation(ctx, deps, organizationID, &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId:    factory.ID.String(),
		AutomationId: automationID,
		Name:         "Preview Environment",
		Settings:     settings,
	})
	require.NoError(t, err)

	repaired := requireSuperPlaneAutomationNode(t, db, canvasID)
	assert.Equal(t, models.CanvasNodeStateReady, repaired.State)
	assert.Nil(t, repaired.StateReason)
	assert.NotContains(t, repaired.Configuration.Data(), "credentials")
	assert.Equal(t, settings.Agent.Model, repaired.Configuration.Data()["model"])
}

func TestTaskCustomAutomationTriggerSkipsTheSchedule(t *testing.T) {
	version := &models.CanvasVersion{Nodes: []models.Node{
		{ID: "schedule-1", Type: models.NodeTypeTrigger, Ref: models.NodeRef{Trigger: &models.TriggerRef{Name: "schedule"}}},
		{ID: "disconnected", Type: models.NodeTypeTrigger, Ref: models.NodeRef{Trigger: &models.TriggerRef{Name: "onWorkOrder"}}},
		{ID: "on-pull-request", Type: models.NodeTypeTrigger, Ref: models.NodeRef{Trigger: &models.TriggerRef{Name: "github.onPullRequest"}}, Metadata: map[string]any{models.FactoryAppTemplateMetadataKey: map[string]any{"startMode": "manual"}}},
		{ID: "verify", Type: models.NodeTypeComponent, Ref: models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}}},
	}, Edges: []models.Edge{
		{SourceID: "schedule-1", TargetID: "verify", Channel: "default"},
		{SourceID: "on-pull-request", TargetID: "verify", Channel: "default"},
	}}
	assert.Equal(t, "on-pull-request", taskCustomAutomationEntryID(version, "manual"))
}

func TestCustomAutomationKeepsAUserStepNamedWriteTaskResult(t *testing.T) {
	for _, column := range []string{models.CanvasColumnKeyVerify, models.CanvasColumnKeyBacklog} {
		t.Run(column, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			seedAutomationTestFleets(t, "e1-large-amd64")
			factory := seedHandOffFactory(t, r, db)
			integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
			ctx, deps, orgID := onboardingContext(r), onboardingDeps(r), r.Organization.ID.String()
			settings := &pb.FactoryCustomAutomation_Settings{
				StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED,
				Schedule:  &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *"},
				Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
				Steps: []*pb.FactoryCustomAutomation_Step{
					{Name: "Write task result", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Write the task result in the pull request."},
					{Name: "Write task result", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "cat /tmp/proposal.json"},
				},
			}
			created, err := CreateFactoryCustomAutomation(ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), Name: "Task results", ColumnKey: column, Settings: settings,
			})
			require.NoError(t, err)
			id := created.GetCustomAutomation().GetAutomation().GetId()
			described, err := DescribeFactoryCustomAutomation(ctx, orgID, &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id})
			require.NoError(t, err)
			require.Equal(t, settings.GetSteps(), described.GetCustomAutomation().GetSettings().GetSteps())
			_, err = UpdateFactoryCustomAutomation(ctx, deps, orgID, &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: id, Name: "Task results", Settings: described.GetCustomAutomation().GetSettings(),
			})
			require.NoError(t, err)
			canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, uuid.MustParse(id))
			require.NoError(t, err)
			version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
			require.NoError(t, err)
			agent := findComponentNode(t, version.Nodes, "runnerClaudeCode")
			steps := agent.Configuration["steps"].([]any)
			require.Len(t, steps, 2)
			assert.Equal(t, "cat /tmp/proposal.json", steps[1].(map[string]any)["command"])
		})
	}
}

func customAutomationNode(nodes []models.Node, id string) *models.Node {
	for i := range nodes {
		if nodes[i].ID == id {
			return &nodes[i]
		}
	}
	return nil
}

func requireSuperPlaneAutomationNode(t *testing.T, db *gorm.DB, canvasID uuid.UUID) *models.CanvasNode {
	t.Helper()
	node, err := models.FindCanvasNode(db, canvasID, customAutomationRunnerID)
	require.NoError(t, err)
	assert.Equal(t, models.SuperPlaneRunnerComponent, node.ComponentName())
	return node
}

func environmentVars(t *testing.T, raw any) map[string]string {
	t.Helper()
	entries, ok := raw.([]any)
	require.True(t, ok)
	got := make(map[string]string, len(entries))
	for _, entry := range entries {
		item, ok := entry.(map[string]any)
		require.True(t, ok)
		name, _ := item["name"].(string)
		value, _ := item["value"].(string)
		require.NotEmpty(t, name)
		got[name] = value
	}
	return got
}

func TestImplementAndDoneCustomAutomationsStartFromTheTask(t *testing.T) {
	for _, column := range []string{models.CanvasColumnKeyImplement, models.CanvasColumnKeyDone} {
		t.Run(column, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			factory := seedHandOffFactory(t, r, db)
			integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
			ctx, deps := onboardingContext(r), onboardingDeps(r)
			settings := &pb.FactoryCustomAutomation_Settings{
				StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
				Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
				Steps: []*pb.FactoryCustomAutomation_Step{
					{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Inspect the task."},
				},
			}
			created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), Name: column + " automation", ColumnKey: column, Settings: settings,
			})
			require.NoError(t, err)
			assert.Equal(t, column, created.GetCustomAutomation().GetAutomation().GetColumnKey())
			canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId()))
			require.NoError(t, err)
			version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
			require.NoError(t, err)
			trigger := customAutomationNode([]models.Node(version.Nodes), customAutomationTaskTriggerID)
			require.NotNil(t, trigger)
			assert.Equal(t, "onWorkOrder", trigger.ComponentName())
			order, err := factory.CreateWorkOrder(db, "Inspect this task", "Task context", &r.User, nil, nil)
			require.NoError(t, err)
			_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: canvas.ID.String(), WorkOrderId: order.ID.String(),
			})
			require.Error(t, err)
			assert.ErrorContains(t, err, "The task is not in")
		})
	}
}

func TestCustomAutomationWithoutTaskStartsFromTheColumn(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	steps := []*pb.FactoryCustomAutomation_Step{{Name: "Check", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "true"}}
	agent := &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"}
	runsOnTask := true
	_, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(),
		Name:      "Mixed",
		ColumnKey: "backlog",
		Settings: &pb.FactoryCustomAutomation_Settings{
			RunsOnTask: &runsOnTask,
			Agent:      agent,
			Steps:      steps,
			Triggers: []*pb.FactoryCustomAutomation_StartTrigger{
				{StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL},
				{StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED, Schedule: &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 0}},
			},
		},
	})
	require.Error(t, err)
	assert.ErrorContains(t, err, "schedule runs with no task")

	runsOnTask = false
	for _, tc := range []struct {
		column string
		mixed  bool
	}{{"backlog", false}, {"verify", false}, {"verify", true}, {"implement", false}} {
		t.Run(fmt.Sprintf("%s/mixed=%t", tc.column, tc.mixed), func(t *testing.T) {
			column := tc.column
			triggers := []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL}}
			if tc.mixed {
				triggers = append(triggers, &pb.FactoryCustomAutomation_StartTrigger{StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED, Schedule: &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *"}})
			}
			created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(),
				Name:      "Column run",
				ColumnKey: column,
				Settings: &pb.FactoryCustomAutomation_Settings{
					RunsOnTask: &runsOnTask,
					StartMode:  pb.FactoryCustomAutomation_START_MODE_MANUAL,
					Triggers:   triggers,
					Agent:      agent,
					Steps:      steps,
				},
			})
			require.NoError(t, err)
			assert.False(t, created.GetCustomAutomation().GetSettings().GetRunsOnTask())
			require.NotNil(t, created.GetCustomAutomation().GetSettings().RunsOnTask)

			canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId()))
			require.NoError(t, err)
			version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
			require.NoError(t, err)
			trigger := customAutomationNode([]models.Node(version.Nodes), customAutomationColumnStartID)
			require.NotNil(t, trigger)
			assert.Equal(t, "start", trigger.ComponentName())
			assert.Nil(t, customAutomationNode([]models.Node(version.Nodes), customAutomationTaskTriggerID))

			order, err := factory.CreateWorkOrder(db, "Inspect this task", "", &r.User, nil, nil)
			require.NoError(t, err)
			_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: canvas.ID.String(), WorkOrderId: order.ID.String(),
			})
			require.Error(t, err)
			assert.ErrorContains(t, err, "does not use manual start")

			started, err := RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: canvas.ID.String(),
			})
			require.NoError(t, err)
			require.NotEmpty(t, started.GetRunId())
			run, err := models.FindCanvasRunInTransaction(db, canvas.ID, uuid.MustParse(started.GetRunId()))
			require.NoError(t, err)
			assert.Equal(t, canvas.ID, run.WorkflowID)
			require.NotNil(t, run.FactoryContext)
			assert.Equal(t, r.User.String(), run.FactoryContext.Data().InitiatorID)
			assert.Empty(t, run.FactoryContext.Data().WorkOrderID)
			if column == models.CanvasColumnKeyImplement {
				assert.Equal(t, "phase-0", run.FactoryContext.Data().StageKey)
			}
			if tc.mixed {
				return
			}
			onTask := true
			taskAutomation, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), Name: "Task run", ColumnKey: column,
				Settings: &pb.FactoryCustomAutomation_Settings{RunsOnTask: &onTask, StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL, Agent: agent, Steps: steps},
			})
			require.NoError(t, err)
			_, err = RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: taskAutomation.GetCustomAutomation().GetAutomation().GetId(),
			})
			require.ErrorContains(t, err, "starts from a task")
		})
	}
}

func TestColumnLeaveAutomationListensForTheTaskOnEveryColumn(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	for _, column := range []string{models.CanvasColumnKeyBacklog, models.CanvasColumnKeyImplement, models.CanvasColumnKeyVerify, models.CanvasColumnKeyDone} {
		t.Run(column, func(t *testing.T) {
			created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(),
				Name:      column + " leave",
				ColumnKey: column,
				Settings: &pb.FactoryCustomAutomation_Settings{
					StartMode: pb.FactoryCustomAutomation_START_MODE_ON_LEAVE,
					Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
					Steps: []*pb.FactoryCustomAutomation_Step{
						{Name: "Note", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Note the task."},
					},
				},
			})
			require.NoError(t, err)
			assert.Equal(t, pb.FactoryCustomAutomation_START_MODE_ON_LEAVE, created.GetCustomAutomation().GetSettings().GetStartMode())
			canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId()))
			require.NoError(t, err)
			version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
			require.NoError(t, err)
			trigger := customAutomationNode([]models.Node(version.Nodes), customAutomationTaskTriggerID)
			require.NotNil(t, trigger)
			assert.Equal(t, "onWorkOrder", trigger.ComponentName())
		})
	}
}

func TestColumnLeaveAutomationStartsWhenTheTaskLeavesBacklog(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "ship-step", "start-ship")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry},
	})
	require.NoError(t, err)
	created, err := CreateFactoryCustomAutomation(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(),
		Name:      "Note leaving Backlog",
		ColumnKey: models.CanvasColumnKeyBacklog,
		Settings: &pb.FactoryCustomAutomation_Settings{
			StartMode: pb.FactoryCustomAutomation_START_MODE_ON_LEAVE,
			Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
			Steps: []*pb.FactoryCustomAutomation_Step{
				{Name: "Note", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "The task left Backlog."},
			},
		},
	})
	require.NoError(t, err)
	canvasID := created.GetCustomAutomation().GetAutomation().GetId()
	order, err := factory.CreateWorkOrder(db, "Leave Backlog", "Task context", &r.User, nil, nil)
	require.NoError(t, err)

	var events []models.CanvasEvent
	require.NoError(t, db.Where("workflow_id = ?", canvasID).Find(&events).Error)
	require.Empty(t, events)

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factory.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)
	require.NoError(t, db.Where("workflow_id = ?", canvasID).Find(&events).Error)
	require.Len(t, events, 1)

	reloaded, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	grouped, err := models.ListWorkOrderLineDispatchesByWorkOrderIDs(db, []uuid.UUID{reloaded.ID})
	require.NoError(t, err)
	records := grouped[reloaded.ID]
	require.NotEmpty(t, records)
	require.NotEmpty(t, records[len(records)-1].Executions)
	attempt := records[len(records)-1].Executions[0].ID.String()
	require.NotNil(t, events[0].DedupKey)
	assert.Contains(t, *events[0].DedupKey, attempt)
	require.NoError(t, StartColumnLeaveCustomAutomations(db, factory, reloaded, models.CanvasColumnKeyBacklog, attempt))
	require.NoError(t, db.Where("workflow_id = ?", canvasID).Find(&events).Error)
	require.Len(t, events, 1)
	require.NoError(t, StartColumnLeaveCustomAutomations(db, factory, reloaded, models.CanvasColumnKeyBacklog, uuid.NewString()))
	require.NoError(t, db.Where("workflow_id = ?", canvasID).Find(&events).Error)
	require.Len(t, events, 2)
}
