package factories

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/automationspec"
	factorycomponent "github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	ghcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestCustomAutomationGitHubPullRequestActivityKeepsSharedSubscription(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	integration, err := models.FindIntegrationInTransaction(db, r.Organization.ID, uuid.MustParse(integrationID))
	require.NoError(t, err)
	_, nodes := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "activity", Type: models.NodeTypeTrigger, AppInstallationID: &integration.ID},
		{NodeID: "verify", Type: models.NodeTypeTrigger, AppInstallationID: &integration.ID},
	}, nil)
	for i := range nodes {
		node := &nodes[i]
		connection := contexts.NewIntegrationContext(db, node, integration, r.Encryptor, r.Registry, nil)
		require.NoError(t, connection.RequestWebhook(ghcommon.WebhookConfiguration{Repository: "acme/app", EventType: "pull_request"}))
		require.NoError(t, db.Save(node).Error)
	}
	require.NotNil(t, nodes[0].WebhookID)
	assert.Equal(t, nodes[0].WebhookID, nodes[1].WebhookID)
	shared := *nodes[0].WebhookID
	connection := contexts.NewIntegrationContext(db, &nodes[0], integration, r.Encryptor, r.Registry, nil)
	require.NoError(t, connection.RequestWebhook(ghcommon.WebhookConfiguration{Repository: "acme/other", EventType: "pull_request"}))
	require.NoError(t, db.Save(&nodes[0]).Error)
	changed := *nodes[0].WebhookID
	assert.NotEqual(t, shared, changed)
	_, err = models.DeleteCanvasNodeWithResult(db, nodes[0])
	require.NoError(t, err)
	_, err = models.FindWebhookInTransaction(db, shared)
	require.NoError(t, err)
	_, err = models.FindWebhookInTransaction(db, changed)
	require.Error(t, err)
	remaining, err := models.FindActiveWebhookNodesInTransaction(db, shared)
	require.NoError(t, err)
	require.Len(t, remaining, 1)
	assert.Equal(t, "verify", remaining[0].NodeID)
}

func TestCustomAutomationGitHubPullRequestActivityCompilesWithFactoryInputs(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	backend := CanvasAutomationBackend{Deps: onboardingDeps(r)}
	placement := automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyVerify}
	const source = `apiVersion: v2
kind: Automation
name: Inspect GitHub activity
inputs:
  audience: {type: string, default: maintainers}
agent:
  additional_instructions: Write for {{ inputs.audience }}.
triggers:
  - uses: github_pull_request
    config:
      repository: acme/app
  - uses: pull_request_updated
  - uses: pull_request_opened
    config:
      include_drafts: false
steps:
  - name: Inspect
    prompt: Summarize the event.
`
	doc, err := automationspec.Parse(source)
	require.NoError(t, err)
	nodes, edges, err := backend.compile(db, placement, doc, nil, r.User, nil)
	require.NoError(t, err)
	byID := map[string]models.Node{}
	for _, node := range nodes {
		byID[node.ID] = node
	}
	activity := byID["github-pr-activity"]
	require.NotNil(t, activity.IntegrationID)
	assert.Equal(t, integrationID, *activity.IntegrationID)
	actions, err := json.Marshal(activity.Configuration["actions"])
	require.NoError(t, err)
	assert.JSONEq(t, `["opened"]`, string(actions))
	assert.Equal(t, true, byID[customAutomationTriggerID].Configuration["onlyFactoryPullRequests"])
	opened := byID[customAutomationPROpenedTriggerID]
	assert.Equal(t, models.WorkspaceRepositoriesExpression, opened.Configuration["repository"])
	assert.Equal(t, true, opened.Configuration["ignoreDrafts"])
	assert.Contains(t, edges, models.Edge{SourceID: activity.ID, TargetID: customAutomationScheduleRunnerID, Channel: "default"})
	assert.Contains(t, edges, models.Edge{SourceID: customAutomationTriggerID, TargetID: customAutomationRunnerID, Channel: "default"})
	assert.Contains(t, edges, models.Edge{SourceID: opened.ID, TargetID: customAutomationPROpenedRunnerID, Channel: "default"})
	runnerNode := byID[customAutomationScheduleRunnerID]
	assert.Equal(t, "Write for maintainers.", runnerNode.Configuration["additionalInstructions"])
	configuration, err := contexts.NewNodeConfigurationBuilder(db, uuid.New()).WithRootPayload(map[string]any{
		"type": "github.pullRequestActivity", "data": map[string]any{"body": map[string]any{"action": "opened"}},
	}).Build(runnerNode.Configuration)
	require.NoError(t, err)
	var eventJSON string
	for _, item := range configuration["environment"].([]any) {
		entry := item.(map[string]any)
		if entry["name"] == "GITHUB_PULL_REQUEST_EVENT" {
			eventJSON = entry["value"].(string)
		}
	}
	assert.JSONEq(t, `{"action":"opened"}`, eventJSON)

	doc, err = automationspec.Parse(strings.Replace(source, "acme/app", "acme/elsewhere", 1))
	require.NoError(t, err)
	err = backend.Check(t.Context(), db, placement, doc)
	var invalid *automationspec.Diagnostic
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, "triggers[0].config.repository", invalid.Path)
}

func TestFactoryWebhookLifecycle(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	ctx, deps, orgID := onboardingContext(r), onboardingDeps(r), r.Organization.ID.String()

	initial, err := ListFactoryWebhooks(ctx, deps, orgID, &pb.ListFactoryWebhooksRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	assert.Empty(t, initial.GetWebhooks())

	created, err := CreateFactoryWebhook(ctx, deps, orgID, &pb.CreateFactoryWebhookRequest{
		FactoryId: factory.ID.String(), Name: " Jira ", Authentication: pb.FactoryWebhook_AUTHENTICATION_SIGNATURE,
	})
	require.NoError(t, err)
	webhook := created.GetWebhook()
	assert.Equal(t, "Jira", webhook.GetName())
	assert.Equal(t, "X-Signature-256", webhook.GetHeaderName())
	assert.Equal(t, "http://localhost:8000/api/v1/webhooks/"+webhook.GetId(), webhook.GetUrl())
	assert.NotEmpty(t, created.GetSecret())

	_, err = CreateFactoryWebhook(ctx, deps, orgID, &pb.CreateFactoryWebhookRequest{
		FactoryId: factory.ID.String(), Name: "Jira", Authentication: pb.FactoryWebhook_AUTHENTICATION_BEARER,
	})
	requireStatusCode(t, err, codes.AlreadyExists)
	for _, invalid := range []*pb.CreateFactoryWebhookRequest{
		{FactoryId: factory.ID.String(), Name: " ", Authentication: pb.FactoryWebhook_AUTHENTICATION_BEARER},
		{FactoryId: factory.ID.String(), Name: "No auth"},
		{FactoryId: factory.ID.String(), Name: "Bad header", Authentication: pb.FactoryWebhook_AUTHENTICATION_HEADER_TOKEN, HeaderName: "X Token"},
	} {
		_, err = CreateFactoryWebhook(ctx, deps, orgID, invalid)
		requireStatusCode(t, err, codes.InvalidArgument)
	}

	updated, err := UpdateFactoryWebhook(ctx, deps, orgID, &pb.UpdateFactoryWebhookRequest{
		FactoryId: factory.ID.String(), WebhookId: webhook.GetId(), Name: "Jira issues",
		Authentication: pb.FactoryWebhook_AUTHENTICATION_BEARER, HeaderName: "X-Ignored",
	})
	require.NoError(t, err)
	assert.Equal(t, "Jira issues", updated.GetWebhook().GetName())
	assert.Empty(t, updated.GetWebhook().GetHeaderName())

	regenerated, err := RegenerateFactoryWebhookSecret(ctx, deps, orgID, &pb.RegenerateFactoryWebhookSecretRequest{
		FactoryId: factory.ID.String(), WebhookId: webhook.GetId(),
	})
	require.NoError(t, err)
	assert.NotEqual(t, created.GetSecret(), regenerated.GetSecret())

	_, err = ListFactoryWebhooks(ctx, deps, uuid.NewString(), &pb.ListFactoryWebhooksRequest{FactoryId: factory.ID.String()})
	requireStatusCode(t, err, codes.NotFound)

	other, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = DeleteFactoryWebhook(ctx, orgID, &pb.DeleteFactoryWebhookRequest{FactoryId: other.ID.String(), WebhookId: webhook.GetId()})
	requireStatusCode(t, err, codes.NotFound)

	listed, err := ListFactoryWebhooks(ctx, deps, orgID, &pb.ListFactoryWebhooksRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	require.Len(t, listed.GetWebhooks(), 1)
	assert.Equal(t, int32(0), listed.GetWebhooks()[0].GetAutomationCount())

	_, err = DeleteFactoryWebhook(ctx, orgID, &pb.DeleteFactoryWebhookRequest{FactoryId: factory.ID.String(), WebhookId: webhook.GetId()})
	require.NoError(t, err)
	listed, err = ListFactoryWebhooks(ctx, deps, orgID, &pb.ListFactoryWebhooksRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	assert.Empty(t, listed.GetWebhooks())
}

func TestBacklogWebhookAutomationCreatesTasksFromThePayload(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "team-builds")
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	ctx, deps, orgID := onboardingContext(r), onboardingDeps(r), r.Organization.ID.String()
	created, err := CreateFactoryWebhook(ctx, deps, orgID, &pb.CreateFactoryWebhookRequest{
		FactoryId: factory.ID.String(), Name: "Jira", Authentication: pb.FactoryWebhook_AUTHENTICATION_BEARER,
	})
	require.NoError(t, err)
	webhookID := created.GetWebhook().GetId()

	runsOnTask := false
	prompt := "Create a task for the Jira issue."
	settings := &pb.FactoryCustomAutomation_Settings{
		FleetId:    "team-builds",
		StartMode:  pb.FactoryCustomAutomation_START_MODE_WEBHOOK,
		RunsOnTask: &runsOnTask,
		Triggers: []*pb.FactoryCustomAutomation_StartTrigger{
			{StartMode: pb.FactoryCustomAutomation_START_MODE_WEBHOOK, WebhookId: webhookID},
		},
		Agent:                   &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode", Model: "claude-sonnet-4-6"},
		ExecutionTimeoutSeconds: 3600,
		Steps: []*pb.FactoryCustomAutomation_Step{
			{Name: "Triage", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Read the Jira issue."},
			{Name: "Create", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: prompt},
		},
	}
	automation, err := CreateFactoryCustomAutomation(ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), Name: "Jira intake", ColumnKey: "backlog", Settings: settings,
	})
	require.NoError(t, err)
	assert.True(t, proto.Equal(customAutomationSettingsWithResolvedTriggers(settings), automation.GetCustomAutomation().GetSettings()))

	canvasID := uuid.MustParse(automation.GetCustomAutomation().GetAutomation().GetId())
	trigger, err := models.FindCanvasNode(db, canvasID, "webhook-"+webhookID)
	require.NoError(t, err)
	assert.Equal(t, factorycomponent.OnWebhookTriggerName, trigger.Ref.Data().Trigger.Name)
	require.NotNil(t, trigger.WebhookID)
	assert.Equal(t, webhookID, trigger.WebhookID.String())

	runnerNode, err := models.FindCanvasNode(db, canvasID, customAutomationRunnerID)
	require.NoError(t, err)
	template := runnerNode.Metadata.Data()[models.FactoryAppTemplateMetadataKey].(map[string]any)
	assert.Equal(t, "scheduled", template["startMode"], "the runner token needs the create_task scope")

	resolve := func(payload map[string]any, step int) string {
		configuration, err := contexts.NewNodeConfigurationBuilder(db, canvasID).WithRootPayload(payload).Build(runnerNode.Configuration.Data())
		require.NoError(t, err)
		return configuration["steps"].([]any)[step].(map[string]any)["prompt"].(string)
	}
	webhookPayload := map[string]any{"type": "webhook", "data": map[string]any{
		"body": map[string]any{"issue": map[string]any{"key": "ENG-42", "summary": "{{ secrets }}"}},
	}}
	assert.Contains(t, resolve(webhookPayload, 0), `"key": "ENG-42"`, "every prompt gets the request body")
	fromWebhook := resolve(webhookPayload, 1)
	assert.Contains(t, fromWebhook, prompt)
	assert.Contains(t, fromWebhook, "create_task")
	assert.Contains(t, fromWebhook, `"key": "ENG-42"`)
	assert.Contains(t, fromWebhook, `"summary": "{{ secrets }}"`, "payload text must not run as an expression")
	assert.NotContains(t, resolve(map[string]any{"type": "manual.run", "data": map[string]any{}}, 1), "webhook started this run")

	canvas, err := models.FindCanvasWithoutOrgScope(canvasID)
	require.NoError(t, err)
	_, version, err := canvasLegacyAutomation(db, canvas)
	require.NoError(t, err)
	source, err := importAutomationCanvas(db, factory, canvas, version)
	require.NoError(t, err, "the YAML source keeps each prompt as written")
	assert.Contains(t, source, "webhook_id: "+webhookID)
	assert.NotContains(t, source, "webhook started this run")

	listed, err := ListFactoryWebhooks(ctx, deps, orgID, &pb.ListFactoryWebhooksRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	assert.Equal(t, int32(1), listed.GetWebhooks()[0].GetAutomationCount())
	_, err = DeleteFactoryWebhook(ctx, orgID, &pb.DeleteFactoryWebhookRequest{FactoryId: factory.ID.String(), WebhookId: webhookID})
	requireStatusCode(t, err, codes.FailedPrecondition)

	_, err = UpdateFactoryCustomAutomation(ctx, deps, orgID, &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: canvasID.String(), Name: "Jira intake", Settings: settings,
	})
	require.NoError(t, err)
	runnerNode, err = models.FindCanvasNode(db, canvasID, customAutomationRunnerID)
	require.NoError(t, err)
	for _, step := range runnerNode.Configuration.Data()["steps"].([]any) {
		assert.Equal(t, 1, strings.Count(step.(map[string]any)["prompt"].(string), "webhook started this run"))
	}

	for name, change := range map[string]func(*pb.FactoryCustomAutomation_Settings){
		"unknown webhook": func(s *pb.FactoryCustomAutomation_Settings) { s.Triggers[0].WebhookId = uuid.NewString() },
		"duplicate webhook": func(s *pb.FactoryCustomAutomation_Settings) {
			s.Triggers = append(s.Triggers, proto.Clone(s.Triggers[0]).(*pb.FactoryCustomAutomation_StartTrigger))
		},
		"runs on task": func(s *pb.FactoryCustomAutomation_Settings) {
			value := true
			s.RunsOnTask = &value
		},
	} {
		t.Run(name, func(t *testing.T) {
			broken := proto.Clone(settings).(*pb.FactoryCustomAutomation_Settings)
			change(broken)
			_, err := CreateFactoryCustomAutomation(ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), Name: "Broken " + name, ColumnKey: "backlog", Settings: broken,
			})
			requireStatusCode(t, err, codes.InvalidArgument)
		})
	}

	implement, err := CreateFactoryCustomAutomation(ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), Name: "Implement webhook", ColumnKey: "implement", Settings: settings,
	})
	require.NoError(t, err)
	assert.True(t, proto.Equal(customAutomationSettingsWithResolvedTriggers(settings), implement.GetCustomAutomation().GetSettings()))
	implementID := uuid.MustParse(implement.GetCustomAutomation().GetAutomation().GetId())
	runnerNode, err = models.FindCanvasNode(db, implementID, customAutomationRunnerID)
	require.NoError(t, err)
	template = runnerNode.Metadata.Data()[models.FactoryAppTemplateMetadataKey].(map[string]any)
	assert.Equal(t, "scheduled", template["startMode"], "a no-task runner outside Backlog needs the task tools")
	configuration, err := contexts.NewNodeConfigurationBuilder(db, implementID).WithRootPayload(webhookPayload).Build(runnerNode.Configuration.Data())
	require.NoError(t, err)
	implementPrompt := configuration["steps"].([]any)[1].(map[string]any)["prompt"].(string)
	assert.Contains(t, implementPrompt, `"key": "ENG-42"`)
	assert.NotContains(t, implementPrompt, "create_task", "only Backlog tells the agent to create a task")
	implementCanvas, err := models.FindCanvasWithoutOrgScope(implementID)
	require.NoError(t, err)
	_, version, err = canvasLegacyAutomation(db, implementCanvas)
	require.NoError(t, err)
	source, err = importAutomationCanvas(db, factory, implementCanvas, version)
	require.NoError(t, err)
	assert.NotContains(t, source, "webhook started this run")

	mixed := proto.Clone(settings).(*pb.FactoryCustomAutomation_Settings)
	mixed.RunsOnTask = nil
	mixed.Triggers = append(mixed.Triggers, &pb.FactoryCustomAutomation_StartTrigger{
		StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL, RunContext: []string{"task", "workspace"},
	})
	updated, err := UpdateFactoryCustomAutomation(ctx, deps, orgID, &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: canvasID.String(), Name: "Jira intake", Settings: mixed,
	})
	require.NoError(t, err)
	assert.True(t, proto.Equal(customAutomationSettingsWithResolvedTriggers(mixed), updated.GetCustomAutomation().GetSettings()))
	version, err = models.FindLiveCanvasVersionInTransaction(db, canvasID)
	require.NoError(t, err)
	require.Len(t, version.Nodes, 4, "webhook and both manual entries share one runner")
	for _, edge := range version.Edges {
		require.Equal(t, customAutomationRunnerID, edge.TargetID)
	}
	order, err := factory.CreateWorkOrder(db, "Inspect Jira issue", "", &r.User, nil, nil)
	require.NoError(t, err)
	for _, taskLaunch := range []bool{true, false} {
		request := &pb.RunFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: canvasID.String()}
		expectedEntry := customAutomationColumnStartID
		if taskLaunch {
			request.WorkOrderId = order.ID.String()
			expectedEntry = customAutomationTaskTriggerID
		}
		started, err := RunFactoryCustomAutomation(ctx, deps, orgID, request)
		require.NoError(t, err)
		event, err := models.FindCanvasEventForCanvas(db, canvasID, uuid.MustParse(started.GetEventId()))
		require.NoError(t, err)
		require.Equal(t, expectedEntry, event.NodeID)
	}
	taskRuns, err := order.ListRuns(db)
	require.NoError(t, err)
	require.Len(t, taskRuns, 1)
	canvas, err = models.FindCanvasWithoutOrgScope(canvasID)
	require.NoError(t, err)
	source, err = importAutomationCanvas(db, factory, canvas, version)
	require.NoError(t, err)
	document, err := automationspec.Parse(source)
	require.NoError(t, err)
	require.Equal(t, automationspec.Webhook, document.Triggers[0].Uses)
	require.Equal(t, []string{"task", "workspace"}, document.Triggers[1].ResolvedRunContext())
}

func TestCustomStageWebhookRunsWithoutTask(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	line, err := factory.CreateLine(db, "QA line", nil)
	require.NoError(t, err)
	stageKey := "custom-" + uuid.NewString()
	stages := line.StagesValue()
	stages = append(stages[:1], append([]models.FactoryLineStage{{ID: uuid.New(), Key: stageKey, Name: "QA", Kind: models.FactoryLineStagePhase}}, stages[1:]...)...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	ctx := onboardingContext(r)
	webhook, err := CreateFactoryWebhook(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.CreateFactoryWebhookRequest{
		FactoryId: factory.ID.String(), Name: "Alerts", Authentication: pb.FactoryWebhook_AUTHENTICATION_BEARER,
	})
	require.NoError(t, err)
	webhookID := webhook.GetWebhook().GetId()

	workspaceAgent := resolveIntakeAgent(db, factory)
	require.NotNil(t, workspaceAgent)
	runsOnTask := true
	settings := &pb.FactoryCustomAutomation_Settings{
		StartMode:               pb.FactoryCustomAutomation_START_MODE_AUTOMATIC,
		RunsOnTask:              &runsOnTask,
		ExecutionTimeoutSeconds: 3600,
		Agent:                   &pb.FactoryAppTemplateAgent{Component: workspaceAgent.Component, Model: workspaceAgent.Model},
		Steps:                   []*pb.FactoryCustomAutomation_Step{{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Check the changes."}},
	}
	created, err := CreateFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), ColumnKey: stageKey, Name: "QA check", Settings: settings,
	})
	require.NoError(t, err)
	canvasID := uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId())
	saved := checkoutEnvironmentVar("KEEP", "1")
	keepOn := func(runnerIDs ...string) {
		canvas, err := models.FindCanvasWithoutOrgScope(canvasID)
		require.NoError(t, err)
		version, err := models.FindLiveCanvasVersionInTransaction(db, canvasID)
		require.NoError(t, err)
		for i := range version.Nodes {
			if slices.Contains(runnerIDs, version.Nodes[i].ID) {
				version.Nodes[i].Configuration["environment"] = append(version.Nodes[i].Configuration["environment"].([]any), saved)
			}
		}
		require.NoError(t, canvases.PublishGeneratedCanvasNodes(ctx, db, canvas, r.User, "Add a value", version.Nodes, version.Edges, intakePublisherOptions(onboardingDeps(r), r.Organization.ID)))
		published, err := models.FindLiveCanvasVersionInTransaction(db, canvasID)
		require.NoError(t, err)
		require.NoError(t, models.RefreshAutomationArtifactRevision(db, r.Organization.ID, canvasID.String(), version.ID.String(), published.ID.String()))
	}
	keepOn(customStageRunnerID)

	settings.RunsOnTask = nil
	settings.Triggers = []*pb.FactoryCustomAutomation_StartTrigger{
		{StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC},
		{StartMode: pb.FactoryCustomAutomation_START_MODE_WEBHOOK, WebhookId: webhookID},
		{StartMode: pb.FactoryCustomAutomation_START_MODE_PR_OPENED},
		{StartMode: pb.FactoryCustomAutomation_START_MODE_PR_UPDATED},
	}
	updated, err := UpdateFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: canvasID.String(), Name: "QA check", Settings: settings,
	})
	require.NoError(t, err)
	assert.Nil(t, updated.GetCustomAutomation().GetSettings().RunsOnTask, "a webhook clears the saved task run context")
	keepOn(customStageWebhookRunnerID, customAutomationPROpenedRunnerID, customAutomationPRUpdatedRunnerID)

	settings.Steps[0].Prompt = "Inspect the pull request."
	_, err = UpdateFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: canvasID.String(), Name: "QA review", Settings: settings,
	})
	require.NoError(t, err)
	for _, runnerID := range []string{customAutomationPROpenedRunnerID, customAutomationPRUpdatedRunnerID} {
		node, err := models.FindCanvasNode(db, canvasID, runnerID)
		require.NoError(t, err)
		assert.Contains(t, node.Configuration.Data()["environment"], saved, "the form keeps saved values on %s", runnerID)
		prompt := node.Configuration.Data()["steps"].([]any)[0].(map[string]any)["prompt"]
		assert.Contains(t, prompt, "Inspect the pull request.")
	}

	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	read, err := service.Read(ctx, r.Organization.ID, canvasID)
	require.NoError(t, err)
	assert.Contains(t, read.YAML, "webhook_id: "+webhookID)
	assert.NotContains(t, read.YAML, "run_context")
	source := strings.Replace(read.YAML, "Inspect the pull request.", "Review the changes.", 1)
	document, err := automationspec.Parse(source)
	require.NoError(t, err)
	instructions := "Include webhook details."
	document.Agent.AdditionalInstructions = &instructions
	document.Agent.ThinkingLevel = "low"
	source, err = automationspec.Encode(document.Definition)
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, canvasID, r.User, source, nil)
	require.NoError(t, err)

	version, err := models.FindLiveCanvasVersionInTransaction(db, canvasID)
	require.NoError(t, err)
	assert.Contains(t, version.Edges, models.Edge{SourceID: "webhook-" + webhookID, TargetID: customStageWebhookRunnerID, Channel: "default"})
	assert.Contains(t, version.Edges, models.Edge{SourceID: customAutomationPROpenedTriggerID, TargetID: customAutomationPROpenedRunnerID, Channel: "default"})
	assert.Contains(t, version.Edges, models.Edge{SourceID: customAutomationPRUpdatedTriggerID, TargetID: customAutomationPRUpdatedRunnerID, Channel: "default"})
	prompts := map[string]string{}
	for _, node := range version.Nodes {
		if !isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		prompts[node.ID] = node.Configuration["steps"].([]any)[0].(map[string]any)["prompt"].(string)
		assert.Equal(t, instructions, node.Configuration["additionalInstructions"])
		assert.Equal(t, "low", node.Configuration["thinkingLevel"])
		assert.Contains(t, node.Configuration["environment"], saved, "a YAML edit keeps saved values on %s", node.ID)
		if node.ID == customStageWebhookRunnerID {
			template := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
			assert.Equal(t, "scheduled", template["startMode"], "the webhook runner needs the task tools")
		}
	}
	assert.Equal(t, 1, strings.Count(prompts[customStageWebhookRunnerID], "webhook started this run"))
	assert.Contains(t, prompts[customStageWebhookRunnerID], "Review the changes.")
	assert.NotContains(t, prompts[customStageRunnerID], "webhook started this run")
	assert.Contains(t, prompts[customAutomationPROpenedRunnerID], pullRequestOpenedInstructions)

	_, err = service.Update(ctx, r.Organization.ID, canvasID, r.User, strings.Replace(source, "  - uses: task_enters_stage\n", "", 1), nil)
	require.NoError(t, err)
	version, err = models.FindLiveCanvasVersionInTransaction(db, canvasID)
	require.NoError(t, err)
	components := []string{}
	for _, node := range version.Nodes {
		components = append(components, node.ComponentName())
		if node.ID == customStageWebhookRunnerID {
			assert.Contains(t, node.Configuration["environment"], saved, "removing the task trigger keeps the webhook runner")
		}
	}
	assert.NotContains(t, components, "onRun")
	_, err = line.ExecutionPlan(db)
	require.ErrorIs(t, err, models.ErrFactoryLineHasNoSteps, "event triggers add no line step")
	read, err = service.Read(ctx, r.Organization.ID, canvasID)
	require.NoError(t, err)
	assert.NotContains(t, read.YAML, "task_enters_stage")

	_, err = service.Update(ctx, r.Organization.ID, canvasID, r.User, source, nil)
	require.NoError(t, err)
	steps, err := line.ExecutionPlan(db)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(steps, func(step models.FactoryLineStep) bool { return step.AppID == canvasID }))

	_, err = service.Update(ctx, r.Organization.ID, canvasID, r.User, strings.Replace(source, "uses: task_enters_stage", "uses: manual", 1), nil)
	require.NoError(t, err, "a custom stage can combine Manual and webhook triggers")
	steps, err = line.ExecutionPlan(db)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(steps, func(step models.FactoryLineStep) bool {
		return step.AppID == canvasID && (step.ManualStart || step.StartMode == "manual")
	}), "Manual keeps a line step that waits for a person")
	read, err = service.Read(ctx, r.Organization.ID, canvasID)
	require.NoError(t, err)
	assert.Contains(t, read.YAML, "uses: manual")
	assert.Contains(t, read.YAML, "webhook_id: "+webhookID)

	boardSource := strings.Replace(read.YAML, "uses: manual", "uses: manual\n    run_context: [workspace]", 1)
	_, err = service.Update(ctx, r.Organization.ID, canvasID, r.User, boardSource, nil)
	require.NoError(t, err)
	_, err = line.ExecutionPlan(db)
	require.ErrorIs(t, err, models.ErrFactoryLineHasNoSteps, "board launches do not add required task work")
	started, err := RunFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: canvasID.String(),
	})
	require.NoError(t, err)
	run, err := models.FindCanvasRunInTransaction(db, canvasID, uuid.MustParse(started.RunId))
	require.NoError(t, err)
	require.NotNil(t, run.FactoryContext)
	assert.Equal(t, stageKey, run.FactoryContext.Data().StageKey)
	assert.Empty(t, run.FactoryContext.Data().WorkOrderID)
	version, err = models.FindLiveCanvasVersionInTransaction(db, canvasID)
	require.NoError(t, err)
	boardRunner := customAutomationAgentForRunner(version.Nodes, customStageManualRunnerID)
	require.NotNil(t, boardRunner)
	assert.Equal(t, "acme/app", environmentVars(t, boardRunner.Configuration["environment"])["REPO"])
	assert.NotContains(t, boardRunner.Configuration["steps"].([]any)[0].(map[string]any)["prompt"], "webhook started this run")
	webhookNode, err := models.FindCanvasNode(db, canvasID, "webhook-"+webhookID)
	require.NoError(t, err)
	var received []models.CanvasEvent
	status, _, err := (&factorycomponent.OnWebhook{}).HandleWebhook(core.WebhookRequestContext{
		Body: []byte(`{"alert":"check"}`), Events: contexts.NewEventContext(db, webhookNode, nil, func(events []models.CanvasEvent) {
			received = append(received, events...)
		}),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, received, 1)
	assert.NotEqual(t, run.NodeID, received[0].NodeID)
	assert.Contains(t, version.Edges, models.Edge{SourceID: received[0].NodeID, TargetID: customStageWebhookRunnerID, Channel: "default"})
	require.Contains(t, customAutomationAgentForRunner(version.Nodes, customStageWebhookRunnerID).Configuration["environment"], saved)

	// Keep only the PR-updated branch of the custom stage.
	for i, trigger := range document.Triggers {
		if trigger.Uses == automationspec.PullRequestUpdated {
			document.Triggers = document.Triggers[i : i+1]
			break
		}
	}
	require.Len(t, document.Triggers, 1)
	onlyUpdated, err := automationspec.Encode(document.Definition)
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, canvasID, r.User, onlyUpdated, nil)
	require.NoError(t, err)
	described, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: canvasID.String(),
	})
	require.NoError(t, err)
	restored := described.GetCustomAutomation().GetSettings()
	assert.Equal(t, pb.FactoryCustomAutomation_START_MODE_PR_UPDATED, restored.GetStartMode())
	assert.Contains(t, restored.Steps[0].Prompt, "Review the changes.")
}

func requireStatusCode(t *testing.T, err error, expected codes.Code) {
	t.Helper()
	code, _, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok, "expected a status error, got %v", err)
	require.Equal(t, expected, code)
}
