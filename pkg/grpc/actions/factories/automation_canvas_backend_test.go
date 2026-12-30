package factories

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestIncompleteCustomAutomationRequiresCanvasRepair(t *testing.T) {
	_, err := readCustomAutomationVersion(&models.Factory{}, &models.Canvas{}, &models.CanvasVersion{})
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
}

func TestCanvasAutomationScheduleEditMatchesForm(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)

	ctx, deps := onboardingContext(r), onboardingDeps(r)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	// Keep both cron times away from the test's publication window.
	now := time.Now().UTC()
	zone := time.FixedZone("test schedule", 3600)
	schedules := []string{
		now.In(zone).Add(2*time.Hour).Format("4 15") + " * * *",
		now.In(zone).Add(4*time.Hour).Format("4 15") + " * * *",
	}
	deliveries := func(id uuid.UUID) map[string]*models.CanvasNodeRequest {
		t.Helper()
		live, err := models.FindLiveCanvasVersionInTransaction(db, id)
		require.NoError(t, err)
		pending := map[string]*models.CanvasNodeRequest{}
		for _, node := range live.Nodes {
			if node.ComponentName() != "schedule" {
				continue
			}
			request, err := models.FindPendingRequestForNode(db, id, node.ID)
			require.NoError(t, err)
			require.Equal(t, "1", node.Configuration["timezone"])
			pending[configString(node.Configuration, "cronExpression")] = request
		}
		require.Len(t, pending, len(schedules))
		return pending
	}
	var form map[string]*models.CanvasNodeRequest
	for _, author := range []string{"form", "yaml"} {
		settings := &pb.FactoryCustomAutomation_Settings{
			Agent: &pb.FactoryAppTemplateAgent{Component: models.SuperPlaneRunnerComponent},
			Steps: []*pb.FactoryCustomAutomation_Step{{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Check the changes."}},
		}
		for _, cron := range schedules {
			settings.Triggers = append(settings.Triggers, &pb.FactoryCustomAutomation_StartTrigger{
				StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED,
				Schedule:  &pb.FactoryCustomAutomation_Schedule{CronExpression: cron, UtcOffset: 1},
			})
		}
		name := "Scheduled check via " + author
		created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
			FactoryId: factory.ID.String(), ColumnKey: models.CanvasColumnKeyDone, Name: name, Settings: settings,
		})
		require.NoError(t, err)
		id := uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId())
		// Simulate a pending delivery that was already due before the prompt edit.
		for _, request := range deliveries(id) {
			require.NoError(t, request.Reschedule(db, now.Add(-time.Minute)))
		}
		if author == "form" {
			settings.Steps[0].Prompt = "Review the changes."
			_, err = UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: id.String(), Name: name, Settings: settings,
			})
			require.NoError(t, err)
			form = deliveries(id)
			continue
		}
		source, err := service.Read(ctx, r.Organization.ID, id)
		require.NoError(t, err)
		doc, err := automationspec.Parse(source.YAML)
		require.NoError(t, err)
		require.Nil(t, doc.Agent)
		edited := strings.Replace(source.YAML, "Check the changes.", "Review the changes.", 1)
		require.NotEqual(t, source.YAML, edited)
		_, err = service.Update(ctx, r.Organization.ID, id, r.User, edited, nil)
		require.NoError(t, err)

		yaml := deliveries(id)
		for _, cron := range schedules {
			require.Contains(t, form, cron)
			require.Contains(t, yaml, cron)
			require.WithinDuration(t, form[cron].RunAt, yaml[cron].RunAt, time.Second)
		}
	}
}

func TestCanvasAutomationEditsConfigurationSourceByCanvasID(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "audit", "Audit")
	applyConfigurationBundle(t, f, bundle)
	canvas := configurationCanvasByName(t, f, "Audit")
	stored, err := models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, canvas.ID.String())
	require.NoError(t, err)
	require.NotEqual(t, canvas.ID, stored.ID)

	service := automations.Service{Backend: CanvasAutomationBackend{Deps: testIntakeDependencies(f.r)}}
	edited := strings.Replace(stored.Source, "Inspect the task.", "Review the task.", 1)
	updated, err := service.Update(f.ctx, f.r.Organization.ID, canvas.ID, f.r.User, edited, nil)
	require.NoError(t, err)
	require.Equal(t, stored.ID, updated.ID)
	require.Equal(t, stored.Revision+1, updated.Revision)
	require.Equal(t, edited, updated.YAML)

	for _, id := range []uuid.UUID{stored.ID, canvas.ID} {
		read, err := service.Read(f.ctx, f.r.Organization.ID, id)
		require.NoError(t, err)
		require.Equal(t, updated, read)
	}
	listed, err := service.List(f.ctx, automations.Placement{OrganizationID: f.r.Organization.ID, FactoryID: f.factory.ID})
	require.NoError(t, err)
	require.Equal(t, []automations.Summary{updated.Summary}, listed)
	current, err := models.FindAutomationSource(db, f.r.Organization.ID, stored.ID)
	require.NoError(t, err)
	require.Equal(t, canvas.ID.String(), current.ArtifactID)
	form, err := DescribeFactoryCustomAutomation(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{
		FactoryId: f.factory.ID.String(), AutomationId: canvas.ID.String(),
	})
	require.NoError(t, err)
	require.Equal(t, "Review the task.", form.CustomAutomation.Settings.Steps[0].Prompt)

	require.NoError(t, service.Delete(f.ctx, f.r.Organization.ID, canvas.ID))
	_, err = models.FindAutomationSource(db, f.r.Organization.ID, stored.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = models.FindCanvasInTransaction(db, f.r.Organization.ID, canvas.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestCanvasAutomationReadTranslatesStoredSourceByArtifactIdentity(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "audit", "Audit")
	applyConfigurationBundle(t, f, bundle)
	canvas := configurationCanvasByName(t, f, "Audit")
	stored, err := models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, canvas.ID.String())
	require.NoError(t, err)
	require.NotEqual(t, canvas.ID, stored.ID)
	stored.Source = strings.Replace(stored.Source, "uses: manual", "use: manual", 1)
	require.NoError(t, stored.Save(db))

	service := automations.Service{Backend: CanvasAutomationBackend{Deps: testIntakeDependencies(f.r)}}
	read, err := service.Read(f.ctx, f.r.Organization.ID, stored.ID)
	require.NoError(t, err)
	require.Equal(t, stored.ID, read.ID)
	require.Equal(t, stored.Revision, read.Revision)
	document, err := automationspec.Parse(read.YAML)
	require.NoError(t, err)
	require.Equal(t, automationspec.Manual, document.Triggers[0].Uses)
	require.Equal(t, stored.Name, document.Name)
	unchanged, err := models.FindAutomationSource(db, f.r.Organization.ID, stored.ID)
	require.NoError(t, err)
	require.Equal(t, stored, unchanged, "reading translates source without rewriting the stored record")
}

func TestCanvasAutomationCustomStageRoundTripAndAdmission(t *testing.T) {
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
	stageID := uuid.New()
	stageKey := "custom-" + stageID.String()
	stages := line.StagesValue()
	stages = append(stages[:1], append([]models.FactoryLineStage{{ID: stageID, Key: stageKey, Name: "QA", Kind: models.FactoryLineStagePhase}}, stages[1:]...)...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	ctx := onboardingContext(r)
	source := "apiVersion: v2\nkind: Automation\nname: QA check\ntriggers:\n  - uses: task_enters_stage\nsteps:\n  - name: Inspect\n    prompt: Check the changes.\n"
	placement := automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: stageKey}
	invalid := placement
	invalid.Stage = "custom-" + uuid.NewString()
	_, err = service.Create(ctx, invalid, r.User, source)
	require.ErrorContains(t, err, "custom stage in this factory")
	created, err := service.Create(ctx, placement, r.User, source)
	require.NoError(t, err)
	read, err := service.Read(ctx, r.Organization.ID, created.ID)
	require.NoError(t, err)
	require.Equal(t, stageKey, read.Stage)
	require.Equal(t, source, read.YAML)
	updated, err := service.Update(ctx, r.Organization.ID, created.ID, r.User, strings.Replace(source, "Check the changes.", "Review the changes.", 1), nil)
	require.NoError(t, err)
	require.Equal(t, created.ID, updated.ID)
	foreignFactory, err := models.CreateFactory(db, r.Organization.ID, "Other factory", "", "")
	require.NoError(t, err)
	invalid.FactoryID = foreignFactory.ID
	invalid.Stage = stageKey
	_, err = service.Create(ctx, invalid, r.User, source)
	require.ErrorContains(t, err, "custom stage in this factory")
	withPRs := strings.Replace(source, "steps:", "  - uses: pull_request_opened\n    config: {include_drafts: true}\n  - uses: pull_request_updated\n  - uses: manual\n    run_context: [workspace]\nsteps:", 1)
	_, err = service.Validate(ctx, placement, withPRs)
	require.NoError(t, err)
	prSource := strings.Replace(withPRs, "name: QA check", "name: QA pull requests", 1)
	prAutomation, err := service.Create(ctx, placement, r.User, prSource)
	require.NoError(t, err)
	prVersion, err := models.FindLiveCanvasVersionInTransaction(db, prAutomation.ID)
	require.NoError(t, err)
	updatedPRSource := strings.Replace(prSource, "Check the changes.", "Review the changes.", 1)
	_, err = service.Update(ctx, r.Organization.ID, prAutomation.ID, r.User, updatedPRSource, nil)
	require.NoError(t, err)
	prRead, err := service.Read(ctx, r.Organization.ID, prAutomation.ID)
	require.NoError(t, err)
	require.Equal(t, stageKey, prRead.Stage)
	require.Equal(t, updatedPRSource, prRead.YAML)
	prCanvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, prAutomation.ID)
	require.NoError(t, err)
	form, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: prAutomation.ID.String(),
	})
	require.NoError(t, err)
	_, err = UpdateFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: prAutomation.ID.String(),
		Name: prCanvas.Name, Settings: form.GetCustomAutomation().GetSettings(),
	})
	require.NoError(t, err)
	prSaved, err := models.FindLiveCanvasVersionInTransaction(db, prAutomation.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, prVersion.Edges, prSaved.Edges, "editing preserves the task, board, and PR branches")
	legacyPRs, err := legacyAutomationTriggers(stageKey, prSaved.Nodes, prSaved.Edges)
	require.NoError(t, err)
	require.Len(t, legacyPRs, 4)
	require.Equal(t, automationspec.TaskEntersStage, legacyPRs[0].Uses)
	require.Equal(t, automationspec.PullRequestOpened, legacyPRs[1].Uses)
	require.Equal(t, new(true), legacyPRs[1].Config.IncludeDrafts)
	require.Equal(t, automationspec.PullRequestUpdated, legacyPRs[2].Uses)
	require.Equal(t, automationspec.Manual, legacyPRs[3].Uses)
	require.Equal(t, []string{"workspace"}, legacyPRs[3].ResolvedRunContext())
	prOnlySource := strings.ReplaceAll(updatedPRSource, "  - uses: task_enters_stage\n", "")
	prOnlySource = strings.ReplaceAll(prOnlySource, "  - uses: manual\n    run_context: [workspace]\n", "")
	_, err = service.Update(ctx, r.Organization.ID, prAutomation.ID, r.User, prOnlySource, nil)
	require.NoError(t, err)
	prOnlyPlan, err := line.ExecutionPlan(db)
	require.NoError(t, err)
	require.Len(t, prOnlyPlan, 1, "the PR-only automation does not add a task step")
	require.Equal(t, created.ID, prOnlyPlan[0].AppID)
	require.NoError(t, prCanvas.SetColumnKey(db, ""))
	scheduledSource := "apiVersion: v2\nkind: Automation\nname: Scheduled QA\ntriggers:\n  - uses: schedule\n    config:\n      cron: '0 9 * * *'\nsteps:\n  - name: Inspect\n    prompt: Check the changes.\n"
	for _, unsupported := range []string{
		scheduledSource,
		strings.Replace(source, "task_enters_stage", "task_leaves_stage", 1),
	} {
		_, err := service.Create(ctx, placement, r.User, unsupported)
		require.ErrorContains(t, err, "Custom stage automations")
	}
	legacyCanvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Existing QA", "existing-start")
	require.NoError(t, legacyCanvas.SetColumnKey(db, stageKey))
	version, err := models.FindLiveCanvasVersionInTransaction(db, legacyCanvas.ID)
	require.NoError(t, err)
	modernVersion, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	for _, node := range modernVersion.Nodes {
		if node.ID != "stage-run" {
			continue
		}
		node.ID = "existing-agent"
		node.Configuration["executionTimeoutSeconds"] = 7200
		version.Nodes = append(version.Nodes, node)
	}
	version.Edges = []models.Edge{{SourceID: "existing-start", TargetID: "existing-agent", Channel: "default"}}
	require.NoError(t, canvases.PublishGeneratedCanvasNodes(ctx, db, legacyCanvas, r.User, "Configure existing QA", version.Nodes, version.Edges, intakePublisherOptions(onboardingDeps(r), r.Organization.ID)))
	version, err = models.FindLiveCanvasVersionInTransaction(db, legacyCanvas.ID)
	require.NoError(t, err)
	legacyRead, err := service.Read(ctx, r.Organization.ID, legacyCanvas.ID)
	require.NoError(t, err)
	require.Contains(t, legacyRead.YAML, "task_enters_stage")
	unchanged, err := models.FindLiveCanvasVersionInTransaction(db, legacyCanvas.ID)
	require.NoError(t, err)
	require.Equal(t, version.ID, unchanged.ID, "opening does not publish")
	_, err = service.Update(ctx, r.Organization.ID, legacyCanvas.ID, r.User, strings.Replace(legacyRead.YAML, "Review the changes.", "Inspect the changes.", 1), nil)
	require.NoError(t, err)
	preserved, err := models.FindLiveCanvasVersionInTransaction(db, legacyCanvas.ID)
	require.NoError(t, err)
	require.Equal(t, version.Edges, preserved.Edges)
	require.Len(t, preserved.Nodes, 2, "an unrelated edit adds no event triggers")
	for _, name := range []string{"retired-secret", "kept-secret", "canvas-secret"} {
		_, err := models.CreateSecret(name, "local", r.User.String(), models.DomainTypeOrganization, r.Organization.ID, []byte("{}"))
		require.NoError(t, err)
	}
	for _, id := range []uuid.UUID{created.ID, legacyCanvas.ID} {
		t.Run(id.String(), func(t *testing.T) {
			bashSource := strings.Replace(source, "prompt: Check the changes.", "bash: make lint", 1)
			if id == legacyCanvas.ID {
				bashSource = strings.Replace(bashSource, "name: QA check", "name: Existing QA", 1)
			}
			withSettings := strings.Replace(bashSource, "triggers:", "max_simultaneous_runs: 6\nagent:\n  additional_instructions: Keep task details.\n  thinking_level: low\n  skip_setup_commands: true\n  skip_repository_checkout: true\ntriggers:", 1)
			withSettings = strings.Replace(withSettings, "bash: make lint", "bash: make lint\n    secrets: [retired-secret, kept-secret]", 1)
			_, err := service.Update(ctx, r.Organization.ID, id, r.User, withSettings, nil)
			require.NoError(t, err)
			version, err := models.FindLiveCanvasVersionInTransaction(db, id)
			require.NoError(t, err)
			agent := selectCustomAutomationAgent(version.Nodes)
			require.NotNil(t, agent)
			require.Equal(t, 6, agent.Concurrency.EffectiveMax())
			require.Equal(t, "Keep task details.", agent.Configuration["additionalInstructions"])
			require.Equal(t, "low", agent.Configuration["thinkingLevel"])
			form, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: id.String(),
			})
			require.NoError(t, err)
			_, err = UpdateFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: id.String(),
				Name: form.GetCustomAutomation().GetAutomation().GetName(), Settings: form.GetCustomAutomation().GetSettings(),
				ExpectedLiveVersionId: version.ID.String(),
			})
			require.NoError(t, err)
			version, err = models.FindLiveCanvasVersionInTransaction(db, id)
			require.NoError(t, err)
			agent = selectCustomAutomationAgent(version.Nodes)
			require.Equal(t, "Keep task details.", agent.Configuration["additionalInstructions"])
			require.Equal(t, "low", agent.Configuration["thinkingLevel"])
			_, err = service.Update(ctx, r.Organization.ID, id, r.User, strings.Replace(withSettings, "thinking_level: low", "thinking_level: obsolete", 1), nil)
			require.ErrorContains(t, err, "agent.thinking_level")
			unchanged, err := models.FindLiveCanvasVersionInTransaction(db, id)
			require.NoError(t, err)
			require.Equal(t, version.ID, unchanged.ID)
			emptyInstructions := strings.Replace(withSettings, "additional_instructions: Keep task details.", "additional_instructions: ''", 1)
			_, err = service.Update(ctx, r.Organization.ID, id, r.User, emptyInstructions, nil)
			require.NoError(t, err)
			version, err = models.FindLiveCanvasVersionInTransaction(db, id)
			require.NoError(t, err)
			require.Equal(t, "", selectCustomAutomationAgent(version.Nodes).Configuration["additionalInstructions"])
			for i := range version.Nodes {
				node := &version.Nodes[i]
				if node.ID == "stage-run" || node.ID == "existing-agent" {
					node.Concurrency.Key = "team"
					node.Configuration["environmentFrom"] = append(node.Configuration["environmentFrom"].([]any), map[string]any{"source": runner.EnvironmentFromSourceSecret, "secret": map[string]any{"secret": "canvas-secret"}})
				}
			}
			require.NoError(t, db.Save(version).Error)
			withoutSettings := strings.Replace(bashSource, "bash: make lint", "bash: make lint\n    secrets: [kept-secret]", 1)
			_, err = service.Update(ctx, r.Organization.ID, id, r.User, withoutSettings, nil)
			require.NoError(t, err)
			version, err = models.FindLiveCanvasVersionInTransaction(db, id)
			require.NoError(t, err)
			for _, node := range version.Nodes {
				if !isFactoryAgentHarness(node.ComponentName()) {
					continue
				}
				require.NotContains(t, node.Configuration, "skipSetupCommands")
				require.NotContains(t, node.Configuration, "skipRepositoryCheckout")
				require.NotContains(t, node.Configuration, "additionalInstructions")
				require.NotContains(t, node.Configuration, "thinkingLevel")
				var secrets []string
				for _, source := range node.Configuration["environmentFrom"].([]any) {
					entry := source.(map[string]any)
					if entry["source"] == runner.EnvironmentFromSourceSecret {
						secrets = append(secrets, entry["secret"].(map[string]any)["secret"].(string))
					}
				}
				require.NotContains(t, secrets, "retired-secret")
				require.Contains(t, secrets, "kept-secret")
				if node.ID == "stage-run" || node.ID == "existing-agent" {
					require.Equal(t, 1, node.Concurrency.EffectiveMax())
					require.Equal(t, "team", node.Concurrency.Key)
					require.Contains(t, secrets, "canvas-secret")
				}
			}
		})
	}
	require.NoError(t, legacyCanvas.SetColumnKey(db, ""))
	order, err := factory.CreateWorkOrder(db, "Check QA", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, order.TransitionOnDispatch(db, &r.User))
	repository, branch := "acme/task-repository", "task-changes"
	require.NoError(t, db.Model(order).Updates(map[string]any{"repository": repository, "default_branch": branch}).Error)
	var runs []*models.FactoryLineStepResult
	_, runs, err = line.DispatchStage(db, order)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Equal(t, "on-run", runs[0].Run.NodeID)
	require.Equal(t, order.ID.String(), runs[0].Run.Input.Data().(map[string]any)["work_order"].(map[string]any)["id"])
	version, err = models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	root := support.EmitCanvasEventForNodeWithData(t, created.ID, runs[0].Run.NodeID, "default", nil, runs[0].Run.Input.Data().(map[string]any))
	require.NoError(t, db.Model(root).Update("run_id", runs[0].Run.ID).Error)
	builder := contexts.NewNodeConfigurationBuilder(db, created.ID).WithRootEvent(&root.ID)
	for _, node := range version.Nodes {
		if node.ID != "stage-run" {
			continue
		}
		configuration, err := builder.Build(node.Configuration)
		require.NoError(t, err)
		environment := map[string]string{}
		for _, value := range configuration["environment"].([]any) {
			entry := value.(map[string]any)
			environment[entry["name"].(string)] = entry["value"].(string)
		}
		require.Equal(t, repository, environment["REPO"])
		require.Equal(t, "https://github.com/"+repository+".git", environment["REPO_URL"])
		require.Equal(t, branch, environment["BASE"])
	}
	manualSource := strings.Replace(source, "task_enters_stage", "manual", 1)
	for _, id := range []uuid.UUID{created.ID, legacyCanvas.ID} {
		manualDefinition := manualSource
		if id == legacyCanvas.ID {
			manualDefinition = strings.Replace(manualSource, "name: QA check", "name: Existing QA", 1)
			require.NoError(t, legacyCanvas.SetColumnKey(db, stageKey))
		}
		before, err := models.FindLiveCanvasVersionInTransaction(db, id)
		require.NoError(t, err)
		_, err = service.Update(ctx, r.Organization.ID, id, r.User, manualDefinition, nil)
		require.NoError(t, err)
		read, err := service.Read(ctx, r.Organization.ID, id)
		require.NoError(t, err)
		require.Contains(t, read.YAML, "uses: manual")
		require.NotContains(t, read.YAML, "task_enters_stage")
		after, err := models.FindLiveCanvasVersionInTransaction(db, id)
		require.NoError(t, err)
		require.Equal(t, before.Edges, after.Edges)
		dualDefinition := strings.Replace(manualDefinition, "uses: manual", "uses: manual\n    run_context: [task, workspace]", 1)
		_, err = service.Update(ctx, r.Organization.ID, id, r.User, dualDefinition, nil)
		require.NoError(t, err)
		form, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{
			FactoryId: factory.ID.String(), AutomationId: id.String(),
		})
		require.NoError(t, err)
		require.Equal(t, []string{"task", "workspace"}, form.GetCustomAutomation().GetSettings().GetTriggers()[0].GetRunContext())
		dual, err := models.FindLiveCanvasVersionInTransaction(db, id)
		require.NoError(t, err)
		require.Subset(t, dual.Edges, before.Edges)
		if id == legacyCanvas.ID {
			_, err = service.Update(ctx, r.Organization.ID, id, r.User, manualDefinition, nil)
			require.NoError(t, err)
			_, err = RunFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: id.String(),
			})
			require.ErrorContains(t, err, "starts from a task")
			boardDefinition := strings.Replace(manualDefinition, "uses: manual", "uses: manual\n    run_context: [workspace]", 1)
			_, err = service.Update(ctx, r.Organization.ID, id, r.User, boardDefinition, nil)
			require.NoError(t, err)
		}
	}
	manualOrder, err := factory.CreateWorkOrder(db, "Manual QA", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, manualOrder.TransitionOnDispatch(db, &r.User))
	dispatch, waiting, err := line.DispatchStage(db, manualOrder)
	require.NoError(t, err)
	require.Empty(t, waiting)
	require.Len(t, dispatch.Steps, 1, "the board-only automation does not add a task step")
	require.Equal(t, "manual", dispatch.Steps[0].StartMode)
	snapshot := serializeExecutionSteps(dispatch.Steps, nil)
	require.Equal(t, created.ID.String(), snapshot[0].GetAppId())
	require.True(t, snapshot[0].GetManualStart())
	response, err := RunFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: created.ID.String(), WorkOrderId: manualOrder.ID.String()})
	require.NoError(t, err)
	require.NotEmpty(t, response.RunId)
	execution, err := models.FindWorkOrderExecutionByRunID(db, uuid.MustParse(response.RunId))
	require.NoError(t, err)
	require.Equal(t, dispatch.ID, execution.LineDispatchID)
	_, err = RunFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: created.ID.String(), WorkOrderId: manualOrder.ID.String()})
	require.ErrorContains(t, err, "already started")
	_, err = RunFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: created.ID.String(), WorkOrderId: order.ID.String()})
	require.ErrorContains(t, err, "does not use manual start")
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, source, nil)
	require.NoError(t, err)
	captured, err := models.FindWorkOrderLineDispatch(db, dispatch.ID)
	require.NoError(t, err)
	require.Equal(t, "manual", captured.Steps[0].StartMode)
	plan, err := line.ExecutionPlan(db)
	require.NoError(t, err)
	require.Equal(t, "automatic", plan[0].StartMode)
	mixedSource := strings.Replace(source, "  - uses: task_enters_stage", "  - uses: task_enters_stage\n  - uses: manual", 1)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, mixedSource, nil)
	require.NoError(t, err)
	plan, err = line.ExecutionPlan(db)
	require.NoError(t, err)
	require.Equal(t, "automatic", plan[0].StartMode)
	require.True(t, plan[0].ManualStart)
	mixedOrder, err := factory.CreateWorkOrder(db, "Both triggers", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, mixedOrder.TransitionOnDispatch(db, &r.User))
	_, automaticRuns, err := line.DispatchStage(db, mixedOrder)
	require.NoError(t, err)
	require.Len(t, automaticRuns, 1)
	_, err = RunFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: created.ID.String(), WorkOrderId: mixedOrder.ID.String()})
	require.ErrorContains(t, err, "already started")
	require.NoError(t, dispatch.EnterStage(db, "phase-0"))
	_, err = RunFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: created.ID.String(), WorkOrderId: manualOrder.ID.String()})
	require.ErrorContains(t, err, "not in this custom stage")
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, manualSource, nil)
	require.NoError(t, err)
	queuedOrder, err := factory.CreateWorkOrder(db, "Queued manual QA", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, queuedOrder.TransitionOnDispatch(db, &r.User))
	queuedDispatch, waiting, err := line.DispatchStage(db, queuedOrder)
	require.NoError(t, err)
	require.Empty(t, waiting)
	limit := 1
	queuedDispatch.Steps[0].MaxParallelism = &limit
	require.NoError(t, db.Save(queuedDispatch).Error)
	queuedResponse, err := RunFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: created.ID.String(), WorkOrderId: queuedOrder.ID.String()})
	require.NoError(t, err)
	require.Empty(t, queuedResponse.RunId)
	require.NotEmpty(t, queuedResponse.QueueItemId)
	queueItems, err := models.ListFactoryWorkOrderQueueItemsByLineDispatchIDs(db, []uuid.UUID{queuedDispatch.ID})
	require.NoError(t, err)
	require.Equal(t, queueItems[queuedDispatch.ID].ID.String(), queuedResponse.QueueItemId)
	owner, err := ResolveStageRunFactoryID(ctx, r.Organization.ID.String(), queuedResponse.QueueItemId)
	require.NoError(t, err)
	require.Equal(t, factory.ID, owner)
	lookup := &pb.DescribeFactoryStageRunRequest{FactoryId: factory.ID.String(), RunId: queuedResponse.QueueItemId, IncludeQueued: true, IncludeTrace: true}
	queued, err := DescribeFactoryStageRun(ctx, r.Organization.ID.String(), lookup, StageRunReadAccess{Tasks: true})
	require.NoError(t, err)
	require.Nil(t, queued.GetRun())
	require.Equal(t, created.ID.String(), queued.GetQueuedAutomationId())
	require.Equal(t, queuedResponse.QueueItemId, queued.GetTrace().GetQueueItemId())
	require.Equal(t, factory.ID.String(), queued.GetTrace().GetWorkspaceId())
	require.Equal(t, []string{queuedOrder.ID.String()}, queued.GetTrace().GetTaskIds())
	require.Empty(t, queued.GetTrace().GetAttempts())
	history := &pb.ListFactoryStageRunsRequest{
		FactoryId: factory.ID.String(), WorkOrderId: queuedOrder.ID.String(), WorkspaceHistory: true, TaskHistory: true,
		AutomationId: created.ID.String(), StageKey: stageKey, Status: "queued", Limit: 1,
	}
	assertReceipt := func() {
		t.Helper()
		page, err := ListFactoryStageRuns(ctx, r.Organization.ID.String(), history)
		require.NoError(t, err)
		require.EqualValues(t, 1, page.GetTotalCount())
		require.Empty(t, page.GetNextCursor())
		require.Len(t, page.GetRuns(), 1)
		require.Equal(t, queuedResponse.QueueItemId, page.Runs[0].GetRun().GetId())
		require.Equal(t, "queued", page.Runs[0].GetStatus())
	}
	assertReceipt()
	queuedCanvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, created.ID)
	require.NoError(t, err)
	require.NoError(t, queuedCanvas.SetDisplayColumn(db, "verify"))
	assertReceipt()
	history.StageKey = "verify"
	movedPage, err := ListFactoryStageRuns(ctx, r.Organization.ID.String(), history)
	require.NoError(t, err)
	require.Empty(t, movedPage.GetRuns())
	require.NoError(t, queuedCanvas.SetDisplayColumn(db, ""))
	history.StageKey = stageKey
	history.Status = "active"
	assertReceipt()
	history.Before = queued.GetTrace().GetQueuedAt()
	page, err := ListFactoryStageRuns(ctx, r.Organization.ID.String(), history)
	require.NoError(t, err)
	require.Empty(t, page.GetRuns())
	history.Status, history.Before = "queued", nil
	_, err = DescribeFactoryStageRun(ctx, r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{
		FactoryId: foreignFactory.ID.String(), RunId: queuedResponse.QueueItemId, IncludeQueued: true,
	}, StageRunReadAccess{})
	require.Error(t, err)

	require.NoError(t, runs[0].Execution.MarkFinished(db, models.CanvasRunResultPassed))
	require.NoError(t, execution.MarkFinished(db, models.CanvasRunResultPassed))
	require.NoError(t, automaticRuns[0].Execution.MarkFinished(db, models.CanvasRunResultPassed))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := models.AdmitQueuedForStep(tx, line.ID, created.ID, stageKey)
		return err
	}))
	admitted, err := DescribeFactoryStageRun(ctx, r.Organization.ID.String(), lookup, StageRunReadAccess{Tasks: true})
	require.NoError(t, err)
	require.Empty(t, admitted.GetQueuedAutomationId())
	require.Equal(t, queuedResponse.QueueItemId, admitted.GetRun().GetRun().GetId())
	require.Equal(t, queuedOrder.ID.String(), admitted.GetRun().GetWorkOrderId())
	assertReceipt()
}

func TestCanvasAutomationImportsMixedBacklogEntries(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	repository := "superplanehq/superplane"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID, AppRepository: &repository}))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryAsCode))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), Name: "E2E Pruner", ColumnKey: models.CanvasColumnKeyBacklog,
		Settings: &pb.FactoryCustomAutomation_Settings{
			Agent: &pb.FactoryAppTemplateAgent{Component: models.SuperPlaneRunnerComponent},
			Triggers: []*pb.FactoryCustomAutomation_StartTrigger{
				{StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED, Schedule: &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 1}},
				{StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL},
			},
			Steps: []*pb.FactoryCustomAutomation_Step{
				{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Inspect the e2e tests."},
				{Name: "Report", Type: pb.FactoryCustomAutomation_Step_TYPE_JAVASCRIPT, Command: "console.log(`Reported ${process.env.REPO}`);\n"},
			},
		},
	})
	require.NoError(t, err)
	id := uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId())
	before, err := models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	opened, err := service.Read(ctx, r.Organization.ID, id)
	require.NoError(t, err)
	document, err := automationspec.Parse(opened.YAML)
	require.NoError(t, err)
	require.Equal(t, []string{"workspace"}, document.Triggers[0].ResolvedRunContext())
	require.Equal(t, []string{"task"}, document.Triggers[1].ResolvedRunContext())
	require.Len(t, document.Triggers, 2)
	require.Equal(t, "console.log(`Reported ${process.env.REPO}`);\n", document.Steps[1].JavaScript)
	current, err := models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	require.Equal(t, before.ID, current.ID, "opening must not publish a canvas")
	_, err = service.Update(ctx, r.Organization.ID, id, r.User, strings.Replace(opened.YAML, "Inspect the e2e tests.", "Review the e2e tests.", 1), nil)
	require.NoError(t, err)
	reopened, err := service.Read(ctx, r.Organization.ID, id)
	require.NoError(t, err)
	require.Contains(t, reopened.YAML, "Review the e2e tests.")
	form, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id.String()})
	require.NoError(t, err)
	require.Equal(t, pb.FactoryCustomAutomation_Step_TYPE_JAVASCRIPT, form.CustomAutomation.Settings.Steps[1].Type)
	require.Equal(t, document.Steps[1].JavaScript, form.CustomAutomation.Settings.Steps[1].Command)
	current, err = models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	require.Len(t, current.Nodes, 3)
	runnerNode := selectCustomAutomationAgent(current.Nodes)
	require.NotNil(t, runnerNode)
	require.Equal(t, 1, runnerNode.Concurrency.EffectiveMax())
	environment := environmentVars(t, runnerNode.Configuration["environment"])
	require.Equal(t, `{{ root().data.workOrder?.repository ?? "superplanehq/superplane" }}`, environment["REPO"])
	require.Equal(t, `{{ root().data.workOrder?.repository_url ?? "https://github.com/superplanehq/superplane.git" }}`, environment["REPO_URL"])
	require.Equal(t, `{{ root().data.workOrder?.default_branch ?? "main" }}`, environment["BASE"])
	for _, edge := range current.Edges {
		require.Equal(t, runnerNode.ID, edge.TargetID)
	}
	require.Nil(t, customAutomationNode(current.Nodes, customAutomationColumnStartID), "schedule Run now must not add a workspace manual trigger")

	// An old authored definition has no limit, but the canvas can have a local queue.
	runnerNode.Concurrency = &models.ConcurrencySpec{Max: new(3), Key: "team"}
	require.NoError(t, db.Save(current).Error)
	_, err = service.Update(ctx, r.Organization.ID, id, r.User, strings.Replace(reopened.YAML, "Review the e2e tests.", "Run the tests.", 1), nil)
	require.NoError(t, err)
	current, err = models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	require.Equal(t, runnerNode.Concurrency, selectCustomAutomationAgent(current.Nodes).Concurrency)
}

func TestCanvasAutomationLegacyImportProtectsGraphBehavior(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mode          pb.FactoryCustomAutomation_StartMode
		use           automationspec.TriggerUse
		runsOnTask    bool
		stage         string
		extraTriggers []*pb.FactoryCustomAutomation_StartTrigger
	}{
		{"manual", pb.FactoryCustomAutomation_START_MODE_MANUAL, automationspec.Manual, false, models.CanvasColumnKeyBacklog, nil},
		{"leave", pb.FactoryCustomAutomation_START_MODE_ON_LEAVE, automationspec.TaskLeavesStage, true, models.CanvasColumnKeyBacklog, nil},
		{"enter and schedule", pb.FactoryCustomAutomation_START_MODE_AUTOMATIC, automationspec.TaskEntersStage, true, models.CanvasColumnKeyBacklog, []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED, Schedule: &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 1}, RunContext: []string{"workspace"}}}},
		{"leave and schedule", pb.FactoryCustomAutomation_START_MODE_ON_LEAVE, automationspec.TaskLeavesStage, true, models.CanvasColumnKeyBacklog, []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED, Schedule: &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 1}, RunContext: []string{"workspace"}}}},
		{"verify PR and schedule", pb.FactoryCustomAutomation_START_MODE_AUTOMATIC, automationspec.PullRequestUpdated, true, models.CanvasColumnKeyVerify, []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED, Schedule: &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 1}, RunContext: []string{"workspace"}}}},
		{"verify PR and leave", pb.FactoryCustomAutomation_START_MODE_AUTOMATIC, automationspec.PullRequestUpdated, true, models.CanvasColumnKeyVerify, []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: pb.FactoryCustomAutomation_START_MODE_ON_LEAVE}}},
		{"verify leave and PR", pb.FactoryCustomAutomation_START_MODE_ON_LEAVE, automationspec.TaskLeavesStage, true, models.CanvasColumnKeyVerify, []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC}}},
		{"verify updated and opened", pb.FactoryCustomAutomation_START_MODE_AUTOMATIC, automationspec.PullRequestUpdated, true, models.CanvasColumnKeyVerify, []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: pb.FactoryCustomAutomation_START_MODE_PR_OPENED, IncludeDrafts: new(false), OnlyOrgMembers: new(true)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			seedAutomationTestFleets(t, "team-builds", "team-tests")
			factory := seedHandOffFactory(t, r, db)
			vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
			support.AssignOpenSystemTrial(t, r.Organization.ID)
			upsertHostedOnboardingProvider(t, db)
			r.Registry.Integrations[models.ProviderGitHub] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
				Triggers: []core.Trigger{impl.NewDummyIntegrationTrigger(impl.DummyIntegrationTriggerOptions{Name: prFeedbackTriggerComponent(models.ProviderGitHub)})},
			})
			ctx, deps := onboardingContext(r), onboardingDeps(r)
			triggers := []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: tc.mode}}
			triggers = append(triggers, tc.extraTriggers...)
			runsOnTask := tc.runsOnTask
			skip := true
			const prompt = "  Inspect the task.\n"
			created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), ColumnKey: tc.stage, Name: "Inspect task",
				Settings: &pb.FactoryCustomAutomation_Settings{
					StartMode:              tc.mode,
					Triggers:               triggers,
					RunsOnTask:             &runsOnTask,
					FleetId:                "team-builds",
					MaxSimultaneousRuns:    new(int32(4)),
					SkipRepositoryCheckout: &skip,
					SkipSetupCommands:      &skip,
					Agent:                  &pb.FactoryAppTemplateAgent{Component: models.SuperPlaneRunnerComponent, Model: "hosted::anthropic::sonnet"},
					Steps: []*pb.FactoryCustomAutomation_Step{
						{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: prompt},
					},
				},
			})
			require.NoError(t, err)
			id := uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId())
			backend := CanvasAutomationBackend{Deps: deps}
			legacy, err := backend.FindLegacy(ctx, db, r.Organization.ID, id)
			require.NoError(t, err)
			source, err := backend.ImportLegacy(ctx, db, legacy)
			require.NoError(t, err)
			doc, err := automationspec.Parse(source)
			require.NoError(t, err)
			require.Equal(t, "team-builds", doc.Fleet)
			require.Equal(t, 4, doc.MaxSimultaneousRuns)
			require.Equal(t, "sonnet", doc.Agent.Model)
			context := "workspace"
			if tc.runsOnTask {
				context = "task"
			}
			require.Equal(t, []string{context}, doc.Triggers[0].ResolvedRunContext())
			require.Equal(t, tc.use, doc.Triggers[0].Uses)
			require.Len(t, doc.Triggers, len(triggers))
			require.Equal(t, strings.TrimSpace(prompt), created.GetCustomAutomation().GetSettings().Steps[0].Prompt)
			wantPrompt := prompt
			if tc.stage == models.CanvasColumnKeyBacklog && (!tc.runsOnTask || len(tc.extraTriggers) > 0) {
				wantPrompt = strings.TrimSpace(prompt)
			}
			require.Equal(t, wantPrompt, doc.Steps[0].Prompt)
			require.Equal(t, &skip, doc.Agent.SkipSetupCommands)
			require.Equal(t, &skip, doc.Agent.SkipRepositoryCheckout)
			version, err := models.FindLiveCanvasVersionInTransaction(db, id)
			require.NoError(t, err)
			require.Equal(t, version.ID.String(), legacy.Artifact.Revision)
			customAutomationAgentForRunner(version.Nodes, customAutomationRunnerID).Configuration["extraCustomSetting"] = true
			require.NoError(t, db.Save(version).Error)
			_, err = backend.ImportLegacy(ctx, db, legacy)
			require.ErrorContains(t, err, "cannot be represented in YAML")

			delete(customAutomationAgentForRunner(version.Nodes, customAutomationRunnerID).Configuration, "extraCustomSetting")
			require.NoError(t, db.Save(version).Error)
			service := automations.Service{Backend: backend}
			source = strings.Replace(source, "max_simultaneous_runs: 4", "max_simultaneous_runs: 8", 1)
			opened := customAutomationNode(version.Nodes, "on-pr-opened")
			updatedTrigger := customAutomationNode(version.Nodes, customAutomationTriggerID)
			if opened != nil {
				require.Equal(t, new(false), doc.Triggers[1].Config.IncludeDrafts)
				require.Equal(t, new(true), doc.Triggers[1].Config.OnlyOrgMembers)
				require.Equal(t, []any{"opened", "labeled", "reopened"}, opened.Configuration["actions"])
				runtime, err := models.FindCanvasNode(db, id, opened.ID)
				require.NoError(t, err)
				const warning = "Skipped acme/app PR #42. Check GitHub repository permissions."
				require.NoError(t, runtime.SetPROpenedMembershipWarning(db, warning))
				described, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id.String()})
				require.NoError(t, err)
				require.Equal(t, warning, described.GetCustomAutomation().GetSettings().GetTriggers()[1].GetOrgMembershipWarning())
				_, err = ResetOrganizationBuiltInAutomations(ctx, r.Organization.ID, deps)
				require.NoError(t, err)
				require.Equal(t, version.ID, resetTestLiveVersion(t, &models.Canvas{ID: id, OrganizationID: r.Organization.ID}).ID)
				source = strings.Replace(source, "include_drafts: false", "include_drafts: true", 1)
				source = strings.Replace(source, "only_org_members: true", "only_org_members: false", 1)
			}
			adopted, err := service.Update(ctx, r.Organization.ID, id, r.User, source, nil)
			require.NoError(t, err)
			require.Equal(t, id, adopted.ID)
			require.Equal(t, int64(1), adopted.Revision)
			version, err = models.FindLiveCanvasVersionInTransaction(db, id)
			require.NoError(t, err)
			if opened != nil {
				changed := customAutomationNode(version.Nodes, opened.ID)
				require.NotNil(t, changed, "draft edits must keep the opened trigger ID")
				require.Equal(t, false, changed.Configuration["ignoreDrafts"])
				require.Equal(t, []any{"opened"}, changed.Configuration["actions"])
				described, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id.String()})
				require.NoError(t, err)
				require.Equal(t, new(false), described.GetCustomAutomation().GetSettings().GetTriggers()[1].OnlyOrgMembers)
				runtime, err := models.FindCanvasNode(db, id, opened.ID)
				require.NoError(t, err)
				require.NotContains(t, runtime.Metadata.Data(), models.PROpenedMembershipWarningKey)
				require.Equal(t, updatedTrigger.Configuration, customAutomationNode(version.Nodes, updatedTrigger.ID).Configuration)
			}
			for _, node := range version.Nodes {
				if isFactoryAgentHarness(node.ComponentName()) {
					require.Equal(t, 8, node.Concurrency.EffectiveMax())
				}
			}
			if tc.mode == pb.FactoryCustomAutomation_START_MODE_MANUAL {
				started, err := RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{
					FactoryId: factory.ID.String(), AutomationId: id.String(),
				})
				require.NoError(t, err)
				require.NotEmpty(t, started.GetRunId())
			}

			settings := created.GetCustomAutomation().GetSettings()
			settings.FleetId = "team-tests"
			settings.MaxSimultaneousRuns = nil // Older form clients omit this setting.
			skipWorkspaceSetup := false
			settings.SkipSetupCommands = &skipWorkspaceSetup
			settings.SkipRepositoryCheckout = &skipWorkspaceSetup
			const newPrompt = "Inspect the new task.\n"
			settings.Steps[0].Prompt = newPrompt
			updated, err := UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: id.String(), Name: "Inspect latest task", Settings: settings,
			})
			require.NoError(t, err)
			reopened, err := service.Read(ctx, r.Organization.ID, id)
			require.NoError(t, err)
			doc, err = automationspec.Parse(reopened.YAML)
			require.NoError(t, err)
			require.Equal(t, "team-tests", doc.Fleet)
			require.Equal(t, 8, doc.MaxSimultaneousRuns)
			require.Equal(t, "Inspect latest task", reopened.Name)
			require.Equal(t, strings.TrimSpace(newPrompt), updated.GetCustomAutomation().GetSettings().Steps[0].Prompt)
			wantPrompt = newPrompt
			if tc.stage == models.CanvasColumnKeyBacklog && (!tc.runsOnTask || len(tc.extraTriggers) > 0) {
				wantPrompt = strings.TrimSpace(newPrompt)
			}
			require.Equal(t, wantPrompt, doc.Steps[0].Prompt)
			require.Equal(t, int64(2), reopened.Revision)
			require.Equal(t, tc.use, doc.Triggers[0].Uses)
			require.Len(t, doc.Triggers, len(triggers))
			if opened != nil {
				// Remove PR-updated while keeping the PR-opened subscription.
				doc.Triggers = doc.Triggers[1:]
				require.Equal(t, automationspec.PullRequestOpened, doc.Triggers[0].Uses)
				source, err := automationspec.Encode(doc.Definition)
				require.NoError(t, err)
				_, err = service.Update(ctx, r.Organization.ID, id, r.User, source, nil)
				require.NoError(t, err)
				version, err = models.FindLiveCanvasVersionInTransaction(db, id)
				require.NoError(t, err)
				require.Nil(t, customAutomationNode(version.Nodes, updatedTrigger.ID))
				require.Nil(t, customAutomationAgentForRunner(version.Nodes, customAutomationRunnerID))
				require.Len(t, version.Edges, 1)
				require.Equal(t, opened.ID, version.Edges[0].SourceID)
				require.Equal(t, customAutomationPROpenedRunnerID, version.Edges[0].TargetID)
				described, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id.String()})
				require.NoError(t, err)
				saved := described.GetCustomAutomation().GetSettings()
				require.Equal(t, pb.FactoryCustomAutomation_START_MODE_PR_OPENED, saved.GetStartMode())
				require.Equal(t, strings.TrimSpace(newPrompt), saved.Steps[0].Prompt)
				require.Len(t, saved.Triggers, 1)
				require.Equal(t, doc.Triggers[0].Config.IncludeDrafts, saved.Triggers[0].IncludeDrafts)
				require.Equal(t, doc.Triggers[0].Config.OnlyOrgMembers, saved.Triggers[0].OnlyOrgMembers)
			}
			if tc.name == "leave" {
				stored, err := models.FindAutomationSourceByArtifact(db, r.Organization.ID, id.String())
				require.NoError(t, err)
				stored.Source = strings.ReplaceAll(stored.Source, "uses:", "use:")
				require.NoError(t, stored.Save(db))
				line, err := factory.CreateLine(db, "Move test", nil)
				require.NoError(t, err)
				_, err = UpdateFactoryLine(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryLineRequest{
					FactoryId: factory.ID.String(), LineId: line.ID.String(), StageConfiguration: &pb.FactoryLine_StageConfiguration{
						Stages: factoryLineStageRequests(line.StagesValue()), AutomationMoves: []*pb.FactoryLine_AutomationMove{{Type: "canvas", AutomationId: id.String(), SourceKey: "backlog", DestinationKey: "done"}},
					},
				})
				require.NoError(t, err)
				moved, err := service.Read(ctx, r.Organization.ID, id)
				require.NoError(t, err)
				movedDocument, err := automationspec.Parse(moved.YAML)
				require.NoError(t, err)
				require.Equal(t, doc.Definition, movedDocument.Definition)
				require.Equal(t, reopened.Revision+1, moved.Revision)
				require.Equal(t, "done", moved.Stage)
			}
		})
	}
}

func TestAutomationFormFallbackRequiresVerifiedGraph(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	onTask := true
	settings := &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL, RunsOnTask: &onTask,
		// The legacy form preserves custom icon keys outside the YAML icon picker.
		Icon: "legacy-icon", Agent: &pb.FactoryAppTemplateAgent{Component: "runnerCodex"},
		Steps: []*pb.FactoryCustomAutomation_Step{{Name: "Print", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "pwd"}},
	}
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), ColumnKey: models.CanvasColumnKeyImplement, Name: "Inspect task", Settings: settings,
	})
	require.NoError(t, err)
	id := uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId())
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	_, err = service.Read(ctx, r.Organization.ID, id)
	var fallback *AutomationFormFallback
	require.ErrorAs(t, err, &fallback)
	update := &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: id.String(), Name: "Renamed", Settings: settings,
		ExpectedLiveVersionId: fallback.LiveVersionID.String(),
	}
	_, err = UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), update)
	require.NoError(t, err)

	version, err := models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	require.NotEqual(t, fallback.LiveVersionID, version.ID)
	version.Nodes = append(version.Nodes, models.Node{
		ID: "extra-action", Name: "Wait", Type: models.NodeTypeComponent,
		Ref: models.NodeRef{Component: &models.ComponentRef{Name: "timeGate"}},
	})
	version.Edges = append(version.Edges, models.Edge{SourceID: customAutomationRunnerID, TargetID: "extra-action", Channel: "default"})
	require.NoError(t, db.Save(version).Error)
	_, err = service.Read(ctx, r.Organization.ID, id)
	require.ErrorContains(t, err, "cannot be represented in YAML")
	require.NotErrorAs(t, err, &fallback)
	_, err = UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), update)
	require.ErrorContains(t, err, "Reopen it before you save")
}

func createReviewCheckAutomation(t *testing.T, r *support.ResourceRegistry, db *gorm.DB, factory *models.Factory) uuid.UUID {
	t.Helper()
	seedAutomationTestFleets(t, "e1-large-amd64")
	agentID := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AgentIntegrationID: &agentID}))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{"claude-opus-5-5"})
	require.NoError(t, err)
	ctx := onboardingContext(r)
	backend := CanvasAutomationBackend{Deps: onboardingDeps(r)}
	service := automations.Service{Backend: backend}
	placement := automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyVerify}
	const source = `apiVersion: v2
kind: Automation
name: Review changes
publish_review_check: true
agent:
  enable_reviewer: true
triggers:
  - uses: pull_request_updated
  - uses: manual
    run_context: [task]
steps:
  - name: Check
    bash: git status --short
`
	_, err = service.Create(ctx, placement, r.User, strings.Replace(source, "  - uses: manual\n    run_context: [task]\n", "", 1))
	require.ErrorContains(t, err, "manual")
	created, err := service.Create(ctx, placement, r.User, source)
	require.NoError(t, err)
	return created.ID
}

func TestVerifyReviewCheckSurvivesExportAndReapply(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	id := createReviewCheckAutomation(t, r, db, factory)
	// Workspace sync gives the authored source a separate ID from the canvas.
	stored, err := models.FindAutomationSourceByArtifact(db, r.Organization.ID, id.String())
	require.NoError(t, err)
	require.NoError(t, db.Model(stored).Update("id", uuid.New()).Error)
	ctx := onboardingContext(r)
	backend := CanvasAutomationBackend{Deps: onboardingDeps(r)}
	service := automations.Service{Backend: backend}
	legacy, err := backend.FindLegacy(ctx, db, r.Organization.ID, id)
	require.NoError(t, err)
	exported, err := backend.ImportLegacy(ctx, db, legacy)
	require.NoError(t, err)
	source, err := automationspec.Parse(exported)
	require.NoError(t, err)
	require.Zero(t, source.MaxSimultaneousRuns, "The per-PR queue must not become an automation limit")
	_, err = service.Update(ctx, r.Organization.ID, id, r.User, exported, nil)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	check := findIntakeNode(live.Nodes, "code-review-check")
	require.NotNil(t, check)
	require.Equal(t, "github.setPullRequestCheckRun", check.ComponentName())
	require.Equal(t, "verify", check.Configuration["followStep"])
	trigger := findIntakeNode(live.Nodes, customAutomationTriggerID)
	require.NotNil(t, trigger)
	require.Contains(t, trigger.Configuration["actions"], "ready_for_review")
	require.Contains(t, trigger.Configuration["actions"], "edited")
	agent := selectCustomAutomationAgent(live.Nodes)
	require.NotNil(t, agent)
	require.NotNil(t, agent.Concurrency)
	require.Equal(t, 1, agent.Concurrency.EffectiveMax())
	require.Contains(t, agent.Concurrency.Key, "pull_request")
	require.Equal(t, "{{ root().data.pull_request.head.sha }}", checkoutEnvironmentValue(t, *agent, "REVIEW_HEAD"))
	require.Equal(t, "{{ run().id }}", checkoutEnvironmentValue(t, *agent, "REVIEW_RUN_ID"))
	require.Contains(t, live.Edges, models.Edge{SourceID: "code-review-check", TargetID: "verify", Channel: "default"})
	_, err = UpdateFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: id.String(), Name: "Review changes",
	})
	require.ErrorContains(t, err, "YAML")
	placement := automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyVerify}
	_, err = service.Create(ctx, placement, r.User, strings.Replace(exported, "Review changes", "Another review", 1))
	require.ErrorContains(t, err, "already")
	other := strings.Replace(exported, "Review changes", "Another review", 1)
	disable := func(yaml string) string {
		return strings.Replace(yaml, "publish_review_check: true", "publish_review_check: false", 1)
	}
	second, err := service.Create(ctx, placement, r.User, disable(other))
	require.NoError(t, err)
	canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, second.ID)
	require.NoError(t, err)
	version, err := models.FindLiveCanvasVersionInTransaction(db, second.ID)
	require.NoError(t, err)
	document, err := automationspec.Parse(other)
	require.NoError(t, err)
	settings, err := automationCanvasSettings(placement.Stage, document, &intakeAgent{Component: models.CursorRunnerComponent}, nil)
	require.NoError(t, err)
	_, err = buildCustomAutomationCanvas(db, factory, document.Name, settings)
	require.ErrorContains(t, err, "Grok Build")
	publisher, err := models.FindCanvasInTransaction(db, r.Organization.ID, id)
	require.NoError(t, err)
	_, err = rewriteCanvasAgents(db, publisher, r.User, workspaceAgentRewrite{Component: models.CursorRunnerComponent})
	require.ErrorContains(t, err, "Grok Build")
	_, err = applyFactoryConfigurationCustom(ctx, db, onboardingDeps(r), &factoryConfigurationTarget{factory: factory},
		&factoryConfigurationAutomationTarget{canvas: canvas, version: version},
		factoryConfigurationAutomation{placement: placement.Stage, document: document}, other, r.User)
	require.ErrorContains(t, err, "already")
	disabled, err := automationspec.Parse(disable(exported))
	require.NoError(t, err)
	changes := []factoryConfigurationAutomation{
		{ID: second.ID.String(), document: document},
		{ID: id.String(), document: disabled},
	}
	sources := map[string]string{second.ID.String(): other, id.String(): disable(exported)}
	for _, change := range configurationPublishOrder(changes) {
		_, err = service.Update(ctx, r.Organization.ID, uuid.MustParse(change.ID), r.User, sources[change.ID], nil)
		require.NoError(t, err)
	}
	live, err = models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	agent = selectCustomAutomationAgent(live.Nodes)
	require.NotNil(t, agent)
	if agent.Concurrency != nil {
		require.Empty(t, agent.Concurrency.Key)
	}

	// Move the publisher back. A retired node ID cannot be reused.
	_, err = service.Update(ctx, r.Organization.ID, second.ID, r.User, disable(other), nil)
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, id, r.User, exported, nil)
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, second.ID, r.User, other, nil)
	require.ErrorContains(t, err, "already")
	legacy, err = backend.FindLegacy(ctx, db, r.Organization.ID, id)
	require.NoError(t, err)
	restored, err := backend.ImportLegacy(ctx, db, legacy)
	require.NoError(t, err)
	require.Contains(t, restored, "publish_review_check: true")
	live, err = models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	restoredCheck := findReviewPublisher(live.Nodes)
	require.NotNil(t, restoredCheck)
	_, err = service.Update(ctx, r.Organization.ID, id, r.User, strings.Replace(exported, "Review changes", "Review again", 1), nil)
	require.NoError(t, err)
	live, err = models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	require.Contains(t, live.Edges, models.Edge{SourceID: restoredCheck.ID, TargetID: "verify", Channel: "default"},
		"Editing the automation must keep the restored check and its runner connected")
}

func TestCanvasAutomationReappliesExportedScriptsInBYOKWorkspace(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	agentID := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID, AgentIntegrationID: &agentID}))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	ctx := onboardingContext(r)
	backend := CanvasAutomationBackend{Deps: onboardingDeps(r)}
	service := automations.Service{Backend: backend}
	placement := automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyBacklog}
	const source = `apiVersion: v2
kind: Automation
name: Check repository
triggers:
  - uses: manual
steps:
  - name: Check
    bash: git status --short
`
	created, err := service.Create(ctx, placement, r.User, source)
	require.NoError(t, err)
	legacy, err := backend.FindLegacy(ctx, db, r.Organization.ID, created.ID)
	require.NoError(t, err)
	exported, err := backend.ImportLegacy(ctx, db, legacy)
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, exported, nil)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	actual := selectCustomAutomationAgent(live.Nodes)
	require.NotNil(t, actual)
	require.True(t, models.IsScriptOnlyRunner(actual.ComponentName(), actual.Configuration))
}

func TestCanvasAutomationFollowsFactoryModelSource(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	agentID := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID, AgentIntegrationID: &agentID}))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{"claude-opus-5-5"})
	require.NoError(t, err)
	ctx := onboardingContext(r)
	backend := CanvasAutomationBackend{Deps: onboardingDeps(r)}
	service := automations.Service{Backend: backend}
	const source = `apiVersion: v2
kind: Automation
name: Inspect task
triggers:
  - uses: manual
steps:
  - name: Inspect
    prompt: Inspect the task.
`
	created, err := service.Create(ctx, automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyBacklog}, r.User, source)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	require.Equal(t, "runnerClaudeCode", selectCustomAutomationAgent(live.Nodes).ComponentName())
	reviewSource := strings.NewReplacer(
		"name: Inspect task", "name: Review changes\nagent: {enable_reviewer: true}",
		"prompt: Inspect the task.", "bash: roborev review --local",
	).Replace(source)
	review, err := service.Create(ctx, automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyBacklog}, r.User, reviewSource)
	require.NoError(t, err)
	reviewLive, err := models.FindLiveCanvasVersionInTransaction(db, review.ID)
	require.NoError(t, err)
	require.Equal(t, "runnerClaudeCode", selectCustomAutomationAgent(reviewLive.Nodes).ComponentName())
	reviewLegacy, err := backend.FindLegacy(ctx, db, r.Organization.ID, review.ID)
	require.NoError(t, err)
	reviewExport, err := backend.ImportLegacy(ctx, db, reviewLegacy)
	require.NoError(t, err)
	reviewDoc, err := automationspec.Parse(reviewExport)
	require.NoError(t, err)
	require.NotNil(t, reviewDoc.Agent)
	require.True(t, reviewDoc.Agent.EnableReviewer)
	stubProviderModels(r.Registry, "openai", []string{"gpt-5"})
	changed, _, err := SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceOpenAI, "sk-test", "", "")
	require.NoError(t, err)
	require.Contains(t, changed, created.ID)
	reviewLive, err = models.FindLiveCanvasVersionInTransaction(db, review.ID)
	require.NoError(t, err)
	reviewer := selectCustomAutomationAgent(reviewLive.Nodes)
	require.Equal(t, "runnerCodex", reviewer.ComponentName())
	require.Equal(t, true, reviewer.Configuration["enableReviewer"])
	live, err = models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	agent := selectCustomAutomationAgent(live.Nodes)
	require.NotNil(t, agent)
	require.Equal(t, "runnerCodex", agent.ComponentName())
	reopened, err := service.Read(ctx, r.Organization.ID, created.ID)
	require.NoError(t, err)
	require.Equal(t, created.YAML, reopened.YAML)
	require.Equal(t, created.Revision, reopened.Revision)
	explicit := strings.Replace(reopened.YAML, "triggers:", "agent: {harness: codex, model: gpt-5, credentials: {source: integration, name: openai}}\ntriggers:", 1)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, explicit, nil)
	require.ErrorContains(t, err, "agent.credentials.source")
	require.ErrorContains(t, err, "workspace settings")

	// An earlier server accepted this exact connection and stored the authored YAML.
	stored, err := models.FindAutomationSourceByArtifact(db, r.Organization.ID, created.ID.String())
	require.NoError(t, err)
	stored.Source = "# Keep the authored comment.\n" + explicit
	require.NoError(t, stored.Save(db))
	reopened, err = service.Read(ctx, r.Organization.ID, created.ID)
	require.NoError(t, err)
	require.Contains(t, reopened.YAML, "# Keep the authored comment.")
	doc, err := automationspec.Parse(reopened.YAML)
	require.NoError(t, err)
	require.Equal(t, automationspec.Codex, doc.Agent.Harness)
	require.Equal(t, "gpt-5", doc.Agent.Model)
	require.Nil(t, doc.Agent.Credentials)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, reopened.YAML, nil)
	require.NoError(t, err)

	stubProviderModels(r.Registry, "claude", []string{"claude-opus-5-5"})
	beforeSwitch, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	beforeVersion, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceAnthropic, "sk-test", "", "")
	require.ErrorContains(t, err, "Inspect task (gpt-5)")
	unchanged, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.Equal(t, beforeSwitch.OnboardingConfigValue(), unchanged.OnboardingConfigValue())
	unchangedVersion, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	require.Equal(t, beforeVersion.ID, unchangedVersion.ID)

	// Inherited models remain inherited when the workspace funding source changes.
	doc.Agent = nil
	inherited, err := automationspec.Encode(doc.Definition)
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, inherited, nil)
	require.NoError(t, err)
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceAnthropic, "sk-test", "", "")
	require.NoError(t, err)
	reopened, err = service.Read(ctx, r.Organization.ID, created.ID)
	require.NoError(t, err)
	doc, err = automationspec.Parse(reopened.YAML)
	require.NoError(t, err)
	require.Nil(t, doc.Agent)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, reopened.YAML, nil)
	require.NoError(t, err)

	// Existing automations can use a connection different from the workspace default.
	otherID := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
	otherName := integrationName(t, r.Organization.ID, otherID)
	described, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), &pb.DescribeFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: created.ID.String(),
	})
	require.NoError(t, err)
	settings := described.GetCustomAutomation().GetSettings()
	require.NotEqual(t, otherName, settings.Agent.CredentialIntegrationName)
	settings.Agent.CredentialIntegrationName = otherName
	updated, err := UpdateFactoryCustomAutomation(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: created.ID.String(), Name: created.Name, Settings: settings,
	})
	require.NoError(t, err)
	require.Equal(t, otherName, updated.GetCustomAutomation().GetSettings().GetAgent().GetCredentialIntegrationName())
	legacy, err := backend.FindLegacy(ctx, db, r.Organization.ID, created.ID)
	require.NoError(t, err)
	exported, err := backend.ImportLegacy(ctx, db, legacy)
	require.NoError(t, err)
	doc, err = automationspec.Parse(exported)
	require.NoError(t, err)
	require.Equal(t, automationspec.ClaudeCode, doc.Agent.Harness)
	require.Nil(t, doc.Agent.Credentials)
	editedSource := strings.Replace(exported, "Inspect the task.", "Review the task.", 1)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, editedSource, nil)
	require.NoError(t, err)
	live, err = models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"source": "integration", "integration": map[string]any{"name": otherName}},
		selectCustomAutomationAgent(live.Nodes).Configuration["credentials"])

	// A separate canvas publication must still protect its changes from a stale YAML save.
	edited, err := models.CreateCommitVersionWithSpecInTransaction(db, created.ID, r.User, "Edit in canvas", nil, nil)
	require.NoError(t, err)
	selectCustomAutomationAgent(edited.Nodes).Configuration["executionTimeoutSeconds"] = 900
	require.NoError(t, models.PromoteToLiveInTransaction(db, edited, edited.Nodes, edited.Edges))
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceOpenAI, "sk-test", "", "")
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, created.YAML, nil)
	require.ErrorContains(t, err, "automation changed")
}

func TestCanvasAutomationRoundTripsAfterSwitchToClaudeSubscription(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	subscription, owner := true, r.User.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &vcsID, CodexSubscription: &subscription, CodexDefaultOwnerID: &owner,
	}))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	connectClaudeForTest(t, db, r.Organization.ID, r.User)
	createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))

	ctx := onboardingContext(r)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	cases := []struct {
		level, want string
		explicit    bool
		id          uuid.UUID
	}{
		{level: "minimal", explicit: true},
		{level: "xhigh"},
		{level: "high", want: "high", explicit: true},
	}
	for i := range cases {
		test := &cases[i]
		source := "apiVersion: v2\nkind: Automation\nname: Inspect task with " + test.level + " thinking\n" +
			"triggers:\n  - uses: manual\nagent:\n  thinking_level: " + test.level + "\n  skip_setup_commands: false\n"
		if test.explicit {
			source += "  harness: codex\n"
		}
		source += "steps:\n  - name: Inspect\n    prompt: Inspect the task.\n"
		created, err := service.Create(ctx, automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyBacklog}, r.User, source)
		require.NoError(t, err)
		test.id = created.ID
	}
	changed, _, err := SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceClaudeSubscription, "", "", "", r.User.String())
	require.NoError(t, err)

	for _, test := range cases {
		t.Run(test.level, func(t *testing.T) {
			require.Contains(t, changed, test.id)
			live, err := models.FindLiveCanvasVersionInTransaction(db, test.id)
			require.NoError(t, err)
			agent := selectCustomAutomationAgent(live.Nodes)
			assertClaudeSubscriptionAgent(t, agent)
			require.Equal(t, test.want, configString(agent.Configuration, runner.ThinkingLevelKey), "live agent thinking level")

			reopened, err := service.Read(ctx, r.Organization.ID, test.id)
			require.NoError(t, err)
			doc, err := automationspec.Parse(reopened.YAML)
			require.NoError(t, err)
			require.NotNil(t, doc.Agent)
			require.Equal(t, test.want, doc.Agent.ThinkingLevel, "saved YAML thinking level")
			require.NotNil(t, doc.Agent.SkipSetupCommands)
			require.False(t, *doc.Agent.SkipSetupCommands)
			if test.explicit {
				require.Equal(t, automationspec.ClaudeCode, doc.Agent.Harness)
				require.Equal(t, &automationspec.Credentials{Source: automationspec.Subscription}, doc.Agent.Credentials)
			} else {
				require.Empty(t, doc.Agent.Harness)
				require.Nil(t, doc.Agent.Credentials)
			}

			edited := strings.Replace(reopened.YAML, "Inspect the task.", "Review the task.", 1)
			_, err = service.Update(ctx, r.Organization.ID, test.id, r.User, edited, nil)
			require.NoError(t, err)
			saved, err := service.Read(ctx, r.Organization.ID, test.id)
			require.NoError(t, err)
			require.Equal(t, edited, saved.YAML)
		})
	}

	// Set a Claude subscription effort on the explicit agent that kept high.
	id := cases[2].id
	saved, err := service.Read(ctx, r.Organization.ID, id)
	require.NoError(t, err)
	edited := strings.Replace(saved.YAML, "thinking_level: high", "thinking_level: max", 1)
	saved, err = service.Update(ctx, r.Organization.ID, id, r.User, edited, nil)
	require.NoError(t, err)
	require.Equal(t, edited, saved.YAML)

	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceClaudeSubscription, "", "", "", r.User.String())
	require.NoError(t, err)
	saved, err = service.Read(ctx, r.Organization.ID, id)
	require.NoError(t, err)
	require.Equal(t, edited, saved.YAML)
	live, err := models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	require.Equal(t, "max", configString(selectCustomAutomationAgent(live.Nodes).Configuration, runner.ThinkingLevelKey))

	stubProviderModels(r.Registry, "claude", []string{"claude-opus-5-5"})
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceAnthropic, "", "", "")
	require.NoError(t, err)
	saved, err = service.Read(ctx, r.Organization.ID, id)
	require.NoError(t, err)
	doc, err := automationspec.Parse(saved.YAML)
	require.NoError(t, err)
	require.NotNil(t, doc.Agent)
	require.Empty(t, doc.Agent.ThinkingLevel)
	live, err = models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	require.Empty(t, configString(selectCustomAutomationAgent(live.Nodes).Configuration, runner.ThinkingLevelKey))
}

func TestCanvasAutomationImportsSwitchedSubscription(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("test-bundle"),
		"available_models": datatypes.JSONSlice[models.CodexModel]{{Model: "gpt-5.4"}},
	}).Error)
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), ColumnKey: models.CanvasColumnKeyBacklog, Name: "Inspect task",
		Settings: &pb.FactoryCustomAutomation_Settings{
			StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
			Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerCodex", CredentialSource: "subscription"},
			Steps:     []*pb.FactoryCustomAutomation_Step{{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Inspect changes."}},
		},
	})
	require.NoError(t, err)
	id := uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId())
	changed, _, err := SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceSubscription, "", "", "", r.User.String())
	require.NoError(t, err)
	require.Contains(t, changed, id)

	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	read, err := service.Read(ctx, r.Organization.ID, id)
	require.NoError(t, err)
	doc, err := automationspec.Parse(read.YAML)
	require.NoError(t, err)
	require.Nil(t, doc.Agent)
	read, err = service.Update(ctx, r.Organization.ID, id, r.User, read.YAML, nil)
	require.NoError(t, err)
	doc.Agent = &automationspec.Agent{Model: "gpt-5.4"}
	selected, err := automationspec.Encode(doc.Definition)
	require.NoError(t, err)
	_, err = service.Validate(ctx, automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: read.Stage}, selected)
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, id, r.User, selected, nil)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	agent := intakeAgentFromCanvasNodes(live.Nodes)
	require.True(t, agent.subscription())
	require.Equal(t, "gpt-5.4", agent.Model)
	for _, changed := range []string{
		strings.Replace(selected, "gpt-5.4", "unavailable", 1),
		strings.Replace(selected, "model: gpt-5.4", "harness: superplane", 1),
		strings.Replace(selected, "model: gpt-5.4", "harness: codex\n  credentials: {source: hosted}", 1),
	} {
		_, err = service.Update(ctx, r.Organization.ID, id, r.User, changed, nil)
		require.Error(t, err)
	}
	_, err = service.Update(ctx, r.Organization.ID, id, r.User, read.YAML, nil)
	require.NoError(t, err)
	live, err = models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	agent = intakeAgentFromCanvasNodes(live.Nodes)
	require.True(t, agent.subscription())
	require.Empty(t, agent.Model)
}

func TestCanvasAutomationPreservesNativeCursorModel(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	const model = "claude-opus-4.6"
	connectCursorForTest(t, db, orgID, r.User, cursor.Model{
		ID: model, Variants: []cursor.Variant{{Name: "Fast", Params: []cursor.Parameter{{ID: "fast", Value: "true"}}}},
	})
	vcsID := createReadyOnboardingIntegration(t, orgID, "github")
	subscription, provider, owner := true, string(models.SubscriptionProviderCursor), r.User.String()
	harness := models.FactoryOnboardingAgentHarnessCursor
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &vcsID, AgentHarness: &harness, CodexSubscription: &subscription,
		MemberSubscriptionProvider: &provider, CodexDefaultOwnerID: &owner,
	}))
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	placement := automations.Placement{OrganizationID: orgID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyBacklog}
	for _, tc := range []struct {
		name  string
		agent automationspec.Agent
	}{
		{"inherited harness", automationspec.Agent{Model: model}},
		{"explicit harness", automationspec.Agent{Harness: automationspec.Cursor, Model: model, CursorVariant: "fast=true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, err := automationspec.Encode(automationspec.Definition{
				Name:     "Inspect with " + tc.name,
				Agent:    &tc.agent,
				Triggers: []automationspec.Trigger{{Uses: automationspec.Manual}},
				Steps:    []automationspec.Step{{Name: "Inspect", Prompt: "Inspect the task."}},
			})
			require.NoError(t, err)
			created, err := service.Create(ctx, placement, r.User, source)
			require.NoError(t, err)
			saved, err := service.Read(ctx, orgID, created.ID)
			require.NoError(t, err)
			doc, err := automationspec.Parse(saved.YAML)
			require.NoError(t, err)
			require.NotNil(t, doc.Agent)
			require.Equal(t, model, doc.Agent.Model)
			require.Equal(t, tc.agent.CursorVariant, doc.Agent.CursorVariant)
			_, err = service.Update(ctx, orgID, created.ID, r.User, saved.YAML, &saved.Revision)
			require.NoError(t, err)
		})
	}
}

func TestCanvasAutomationPreservesNativeCursorModelInConfiguration(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	orgID := f.r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	const model = "anthropic/claude-opus-4.6"
	connectCursorForTest(t, db, orgID, f.r.User, cursor.Model{ID: model, Default: true})
	_, _, err := SwitchFactoryModelSourceInTransaction(f.ctx, f.r.Registry, orgID.String(), f.factory.ID.String(), modelSourceCursorSubscription, "", "", "", f.r.User.String())
	require.NoError(t, err)
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "cursor-audit", "Cursor audit")
	bundle.Files[1].Content += "agent: {model: " + model + "}\n"
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)

	exported, err := ExportFactoryConfiguration(f.ctx, orgID.String(), &pb.ExportFactoryConfigurationRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(),
	})
	require.NoError(t, err)
	require.Len(t, exported.Bundle.Files, 2)
	doc, err := automationspec.Parse(exported.Bundle.Files[1].Content)
	require.NoError(t, err)
	require.NotNil(t, doc.Agent)
	require.Equal(t, model, doc.Agent.Model)
	plan = f.plan(t, exported.Bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
}

func TestCanvasAutomationResolvesAllowedDefaultModel(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	agentID := createReadyOnboardingIntegration(t, r.Organization.ID, "openai")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID, AgentIntegrationID: &agentID}))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, datatypes.JSONSlice[string]{"gpt-5-mini", "gpt-5-nano"})
	require.NoError(t, err)
	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceBYOK, datatypes.JSONSlice[string]{"gpt-5-nano"})
	require.NoError(t, err)
	ctx := onboardingContext(r)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	placement := automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyBacklog}
	const source = `apiVersion: v2
kind: Automation
name: Inspect task
triggers:
  - uses: manual
steps:
  - name: Inspect
    prompt: Inspect the task.
`
	for _, tc := range []struct{ name, agent string }{
		{"configured harness", "agent: {harness: codex}\n"},
		{"workspace agent", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			yaml := strings.Replace(source, "triggers:", tc.agent+"triggers:", 1)
			_, err := service.Validate(ctx, placement, yaml)
			require.NoError(t, err)
			created, err := service.Create(ctx, placement, r.User, yaml)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, service.Delete(ctx, r.Organization.ID, created.ID)) })
			live, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
			require.NoError(t, err)
			node := selectCustomAutomationAgent(live.Nodes)
			require.NotNil(t, node)
			require.Equal(t, "gpt-5-nano", node.Configuration["model"])
			resolved, err := models.ResolveBYOKRunnerModel(db, r.Organization.ID, &factory.ID, node.ComponentName(), node.Configuration)
			require.NoError(t, err)
			require.Equal(t, "gpt-5-nano", resolved)
		})
	}

	explicit := strings.Replace(source, "triggers:", "agent: {harness: codex, model: gpt-5-mini}\ntriggers:", 1)
	_, err = service.Validate(ctx, placement, explicit)
	require.ErrorContains(t, err, "agent.model")

	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, nil)
	require.NoError(t, err)
	_, err = service.Validate(ctx, placement, source)
	require.ErrorContains(t, err, "agent.model")
	_, err = service.Create(ctx, placement, r.User, source)
	require.ErrorContains(t, err, "agent.model")
}

func TestVerifyReviewerSurvivesFormEdit(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	vcs := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	agent := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcs, AgentIntegrationID: &agent}))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{"claude-opus-5-5"})
	require.NoError(t, err)
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	const source = `apiVersion: v2
kind: Automation
name: Review changes
agent: {enable_reviewer: true}
triggers: [{uses: manual, run_context: [task]}]
steps: [{name: Inspect, bash: superplane task review collect}]
`
	created, err := service.Create(ctx, automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyVerify}, r.User, source)
	require.NoError(t, err)
	request := &pb.DescribeFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: created.ID.String()}
	form, err := DescribeFactoryCustomAutomation(ctx, r.Organization.ID.String(), request)
	require.NoError(t, err)
	_, err = UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), AutomationId: created.ID.String(), Name: "Rename reviewer", Settings: form.GetCustomAutomation().GetSettings(),
	})
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	require.Equal(t, true, selectCustomAutomationAgent(live.Nodes).Configuration[models.EnableReviewerField])
	saved, err := service.Read(ctx, r.Organization.ID, created.ID)
	require.NoError(t, err)
	doc, err := automationspec.Parse(saved.YAML)
	require.NoError(t, err)
	require.NotNil(t, doc.Agent)
	require.True(t, doc.Agent.EnableReviewer)
}

func TestReviewPromptExportPreservesLiteralBraces(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	id := createReviewCheckAutomation(t, r, db, factory)
	source, err := models.FindAutomationSourceByArtifact(db, r.Organization.ID, id.String())
	require.NoError(t, err)
	const prompt = "Check examples with {{ user.name }}."
	definition := strings.Replace(source.Source, "bash: git status --short", "prompt: '"+prompt+"'", 1)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	_, err = service.Update(onboardingContext(r), r.Organization.ID, id, r.User, definition, nil)
	require.NoError(t, err)
	canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, id)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	exported, err := exportFactoryConfigurationCustom(db, factory, canvas, live, models.CanvasColumnKeyVerify)
	require.NoError(t, err)
	doc, err := automationspec.Parse(exported)
	require.NoError(t, err)
	require.Equal(t, prompt, doc.Steps[0].Prompt)
}

func TestVerifyReviewCheckInputDefaults(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	id := createReviewCheckAutomation(t, r, db, factory)
	source, err := models.FindAutomationSourceByArtifact(db, r.Organization.ID, id.String())
	require.NoError(t, err)
	definition := strings.Replace(source.Source, "agent:", `inputs:
  review_instructions: {type: string, default: 'Check "$HOME" and {{ root().suffix }}'}
  verification_instructions: {type: string, default: 'Check callers'}
  minimum_severity: {type: string, default: P2, enum: [P0, P1, P2, P3]}
agent:`, 1)
	definition = strings.Replace(definition, "bash: git status --short", "prompt: 'Check {{ 1 + 1 }} and {{ at {{ inputs.minimum_severity }}.'", 1)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	_, err = service.Update(onboardingContext(r), r.Organization.ID, id, r.User, definition, nil)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, id)
	require.NoError(t, err)
	node := selectCustomAutomationAgent(live.Nodes)
	require.NotNil(t, node)
	action, err := r.Registry.GetAction(node.ComponentName())
	require.NoError(t, err)
	var fields []any
	for _, name := range []string{"REVIEW_INSTRUCTIONS", "REVIEW_VERIFICATION_INSTRUCTIONS", "REVIEW_MIN_SEVERITY"} {
		fields = append(fields, checkoutEnvironmentVar(name, checkoutEnvironmentValue(t, *node, name)))
	}
	resolved, err := contexts.NewNodeConfigurationBuilder(db, id).WithConfigurationFields(action.Configuration()).WithRootPayload(map[string]any{"suffix": "runtime"}).Build(map[string]any{"environment": fields, "steps": node.Configuration["steps"]})
	require.NoError(t, err)
	steps := resolved["steps"].([]any)
	require.Equal(t, "Check {{ 1 + 1 }} and {{ at P2.", steps[0].(map[string]any)["prompt"])
	node.Configuration = resolved
	require.Equal(t, `Check "$HOME" and {{ root().suffix }}`, checkoutEnvironmentValue(t, *node, "REVIEW_INSTRUCTIONS"))
	require.Equal(t, "Check callers", checkoutEnvironmentValue(t, *node, "REVIEW_VERIFICATION_INSTRUCTIONS"))
	require.Equal(t, "P2", checkoutEnvironmentValue(t, *node, "REVIEW_MIN_SEVERITY"))
}
