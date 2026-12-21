package factories

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

func TestFactoryConfigurationCustomInputLifecycle(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "inspect", "Inspect")
	source := `# Share this definition across workspaces.
apiVersion: v2
kind: Automation
name: Inspect
inputs:
  destination: {type: string, format: uuid}
  message: {type: string, default: ready}
  dry_run: {type: boolean, default: true, enum: [true, false]}
  retries: {type: number, default: 2, enum: [0, 2]}
agent:
  additional_instructions: 'Instructions: {{ inputs.message }}'
triggers: [{uses: manual}]
steps:
  - name: Print
    bash: 'Bash: {{ inputs.message }}'
  - name: Inspect
    prompt: '{{ inputs.destination }}: {{ inputs.message }} ({{ inputs.dry_run }}, {{ inputs.retries }}) {{ root().suffix }}'
`
	bundle.Files[1].Content = source
	var manifest factoryConfigurationManifest
	require.NoError(t, yaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
	setInputs := func(inputs map[string]any) {
		manifest.Stages[2].Automations[0].With = inputs
		content, err := yaml.Marshal(manifest)
		require.NoError(t, err)
		bundle.Files[0].Content = string(content)
	}
	destination := f.line.ID.String()
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: testIntakeDependencies(f.r)}}
	placement := automations.Placement{OrganizationID: f.r.Organization.ID, FactoryID: f.factory.ID, Stage: "verify"}
	_, err := service.Validate(f.ctx, placement, source)
	require.ErrorContains(t, err, "required input")
	_, err = service.Validate(f.ctx, placement, strings.Replace(source, "format: uuid}", "format: uuid, default: "+destination+"}", 1))
	require.NoError(t, err, "standalone definitions can use defaults")
	for _, test := range []struct {
		values  map[string]any
		field   string
		message string
	}{
		{nil, "destination", "required"},
		{map[string]any{"destination": "invalid"}, "destination", "UUID"},
		{map[string]any{"destination": nil}, "destination", "string"},
		{map[string]any{"destination": destination, "message": []string{"one"}}, "message", "string"},
		{map[string]any{"destination": destination, "unknown": "value"}, "unknown", "declare"},
		{map[string]any{"destination": destination, "dry_run": "false"}, "dry_run", "boolean"},
		{map[string]any{"destination": destination, "retries": 1}, "retries", "enum"},
	} {
		setInputs(test.values)
		plan := f.plan(t, bundle)
		require.Len(t, plan.Diagnostics, 1)
		diagnostic := plan.Diagnostics[0]
		require.Equal(t, bundle.ManifestPath, diagnostic.Path)
		require.Equal(t, "stages[2].automations[0].with."+test.field, diagnostic.Field)
		require.Greater(t, diagnostic.Line, int32(1))
		require.Greater(t, diagnostic.Column, int32(1))
		require.Contains(t, diagnostic.Message, test.message)
	}

	message := "quotes: \"yes\"\n{{ root().suffix }} {{ inputs.not_declared }}"
	setInputs(map[string]any{"destination": destination, "message": message, "dry_run": false, "retries": 0})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	canvas, err := models.FindCanvasByName(db, f.r.Organization.ID, &f.factory.ID, "Inspect")
	require.NoError(t, err)
	assertPublished := func(message, prompt string) {
		t.Helper()
		version, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
		require.NoError(t, err)
		node := selectCustomAutomationAgent(version.Nodes)
		action, err := f.r.Registry.GetAction(node.ComponentName())
		require.NoError(t, err)
		configuration, err := workercontexts.NewNodeConfigurationBuilder(db, canvas.ID).
			WithConfigurationFields(action.Configuration()).WithRootPayload(map[string]any{"suffix": "runtime"}).Build(map[string]any{
			"steps": node.Configuration["steps"], "additionalInstructions": node.Configuration["additionalInstructions"],
		})
		require.NoError(t, err)
		steps, err := customAutomationProtoSteps(configuration["steps"])
		require.NoError(t, err)
		require.Equal(t, "Bash: "+message, steps[0].Command)
		require.Equal(t, destination+": "+prompt, steps[1].Prompt)
		require.Equal(t, "Instructions: "+message, configuration["additionalInstructions"])
	}
	assertPublished(message, message+" (false, 0) runtime")

	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.Key})
	require.NoError(t, err)
	require.Equal(t, source, exported.Bundle.Files[1].Content)
	parsed, diagnostic := parseFactoryConfigurationBundle(exported.Bundle)
	require.Nil(t, diagnostic)
	require.Equal(t, manifest.Stages[2].Automations[0].With, parsed.Stages[2].Automations[0].With)
	revisions := configurationRevisionCount(t, canvas)
	plan = f.plan(t, exported.Bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err = f.apply(exported.Bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
	require.Equal(t, revisions, configurationRevisionCount(t, canvas))

	// A failed apply does not publish or remove the installed input values.
	setInputs(nil)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.ErrorContains(t, err, "required input")
	require.Equal(t, revisions, configurationRevisionCount(t, canvas))
	saved, err := service.Update(f.ctx, f.r.Organization.ID, canvas.ID, f.r.User, strings.Replace(source, "name: Print", "name: Print message", 1), nil)
	require.NoError(t, err)
	assertPublished(message, message+" (false, 0) runtime")
	bundle.Files[1].Content = saved.YAML

	setInputs(map[string]any{"destination": destination, "message": ""})
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Len(t, plan.Changes, 3)
	for _, change := range plan.Changes {
		require.Contains(t, change.FieldPath, ".with.")
	}
	setInputs(map[string]any{"destination": destination})
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.ErrorIs(t, err, ErrFactoryConfigurationStalePlan)
	setInputs(map[string]any{"destination": destination, "message": ""})
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	assertPublished("", " (true, 2) runtime")

	setInputs(map[string]any{"destination": destination})
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Len(t, plan.Changes, 1)
	require.Contains(t, plan.Changes[0].FieldPath, ".with.message")
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	assertPublished("ready", "ready (true, 2) runtime")
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
}

func TestFactoryConfigurationCustomDispatchRoundTrip(t *testing.T) {
	for _, placement := range []string{"phase-0", "custom-" + uuid.NewString()} {
		t.Run(placement, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			seedAutomationTestFleets(t, "e1-large-amd64")
			factory := seedHandOffFactory(t, r, db)
			vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
			support.AssignOpenSystemTrial(t, r.Organization.ID)
			upsertHostedOnboardingProvider(t, db)
			ctx, deps := onboardingContext(r), onboardingDeps(r)
			feature := features.FeatureFactories
			source := `apiVersion: v2
kind: Automation
name: Inspect task
triggers:
  - uses: manual
steps:
  - name: Inspect
    prompt: Inspect the task.
`
			if strings.HasPrefix(placement, "custom-") {
				line, err := factory.CreateLine(db, "QA", nil)
				require.NoError(t, err)
				stage := models.FactoryLineStage{ID: uuid.New(), Key: placement, Name: "QA", Kind: models.FactoryLineStagePhase}
				require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, append(line.StagesValue(), stage)))
				source = strings.Replace(source, "uses: manual", "uses: task_enters_stage", 1)
			}
			document, err := automationspec.Parse(source)
			require.NoError(t, err)
			nodes, edges, err := (CanvasAutomationBackend{Deps: deps}).compile(db, automations.Placement{
				OrganizationID: factory.OrganizationID, FactoryID: factory.ID, Stage: placement,
			}, document, nil, r.User, nil)
			require.NoError(t, err)
			// A bound runner can predate the compiler's default trigger identity.
			for i := range nodes {
				if nodes[i].ComponentName() == "onRun" {
					nodes[i].ID = "existing-dispatch-trigger"
				}
			}
			edges[0].SourceID = "existing-dispatch-trigger"
			id := uuid.New()
			_, err = canvases.CreateCanvasWithIDInTransaction(ctx, db, id, deps.Registry, deps.Encryptor, deps.AuthService,
				deps.WebhookBaseURL, factory.OrganizationID, document.Name, "", &factory.ID, nodes, edges)
			require.NoError(t, err)
			canvas, err := models.FindCanvasInTransaction(db, factory.OrganizationID, id)
			require.NoError(t, err)
			if strings.HasPrefix(placement, "custom-") {
				require.NoError(t, canvas.SetColumnKey(db, placement))
			}
			live, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
			require.NoError(t, err)
			var entrypoint string
			for _, node := range live.Nodes {
				if node.ComponentName() == "onRun" {
					entrypoint = node.ID
				}
			}
			require.NotEmpty(t, entrypoint)
			exported, err := exportFactoryConfigurationCustom(db, factory, canvas, live, placement)
			require.NoError(t, err)
			target := &factoryConfigurationTarget{factory: factory}
			current := &factoryConfigurationAutomationTarget{canvas: canvas, version: live, placement: placement, source: exported}
			edited := strings.Replace(exported, "Inspect the task.", "Review the task.", 1)
			require.NotEqual(t, exported, edited)
			require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, feature))
			_, err = validateFactoryConfigurationCustom(ctx, db, deps, target, current, placement, exported, nil, nil)
			require.NoError(t, err, "an unchanged export remains valid when its creation feature is disabled")
			_, err = validateFactoryConfigurationCustom(ctx, db, deps, target, current, placement, edited, nil, nil)
			require.ErrorContains(t, err, feature)
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, feature))
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				document, err := validateFactoryConfigurationCustom(ctx, tx, deps, target, current, placement, edited, nil, nil)
				if err != nil {
					return err
				}
				_, err = applyFactoryConfigurationCustom(ctx, tx, deps, target, current, factoryConfigurationAutomation{placement: placement, document: document}, edited, r.User)
				return err
			}))
			live, err = models.FindLiveCanvasVersionInTransaction(db, id)
			require.NoError(t, err)
			require.NotNil(t, findIntakeNode(live.Nodes, entrypoint))
			require.Equal(t, "onRun", findIntakeNode(live.Nodes, entrypoint).ComponentName())
			reexported, err := exportFactoryConfigurationCustom(db, factory, canvas, live, placement)
			require.NoError(t, err)
			current = &factoryConfigurationAutomationTarget{canvas: canvas, version: live, placement: placement, source: reexported}
			require.Contains(t, reexported, "Review the task.")
			stored, err := models.FindAutomationSourceByArtifact(db, factory.OrganizationID, id.String())
			require.NoError(t, err)
			require.Equal(t, live.ID.String(), stored.ArtifactRevision)
			_, err = validateFactoryConfigurationCustom(ctx, db, deps, target, current, placement,
				strings.Replace(edited, "uses: "+string(document.Triggers[0].Uses), "uses: task_leaves_stage", 1), nil, nil)
			require.Error(t, err)
			_, err = validateFactoryConfigurationCustom(ctx, db, deps, target, current, placement,
				strings.Replace(edited, "prompt: Review the task.", "bash: echo ready\n    secrets: [missing-secret]", 1), nil, nil)
			require.ErrorContains(t, err, "steps[0].secrets[0]")
			extra := *selectCustomAutomationAgent(live.Nodes)
			extra.ID = "unsupported-agent"
			live.Nodes = append(live.Nodes, extra)
			_, err = exportFactoryConfigurationCustom(db, factory, canvas, live, placement)
			require.ErrorContains(t, err, canvas.Name)
		})
	}
}

func TestFactoryConfigurationCustomBundleCoversEveryPlacement(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	deps := testIntakeDependencies(f.r)
	vcsID := createReadyOnboardingIntegration(t, f.r.Organization.ID, models.ProviderGitHub)
	repository, branch := "acme/app", "main"
	require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &vcsID, AppRepository: &repository, DefaultBranch: &branch,
	}))
	support.AssignOpenSystemTrial(t, f.r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	f.r.Registry.Integrations[models.ProviderGitHub] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		Triggers: []core.Trigger{impl.NewDummyIntegrationTrigger(impl.DummyIntegrationTriggerOptions{Name: prFeedbackTriggerComponent(models.ProviderGitHub)})},
	})
	customStage := models.FactoryLineStage{ID: uuid.New(), Key: "custom-" + uuid.NewString(), Name: "Security", Kind: models.FactoryLineStagePhase}
	stages := f.line.StagesValue()
	stages = append(stages[:3], append([]models.FactoryLineStage{customStage}, stages[3:]...)...)
	require.NoError(t, f.line.UpdateConfiguration(db, nil, nil, nil, stages))
	placements := []string{"backlog", "implement", "verify", "done", "phase-1", customStage.Key}
	canvasesByPlacement := make(map[string]*models.Canvas, len(placements))
	for _, placement := range placements {
		source := "apiVersion: v2\nkind: Automation\nname: Inspect " + placement + "\ntriggers:\n  - uses: manual\n    run_context: [task]\nsteps:\n  - name: Inspect\n    prompt: Inspect the task.\n"
		if placement == customStage.Key {
			source = strings.Replace(source, "uses: manual", "uses: task_enters_stage", 1)
		}
		document, err := automationspec.Parse(source)
		require.NoError(t, err)
		nodes, edges, err := (CanvasAutomationBackend{Deps: deps}).compile(db, automations.Placement{
			OrganizationID: f.factory.OrganizationID, FactoryID: f.factory.ID, Stage: placement,
		}, document, nil, f.r.User, nil)
		require.NoError(t, err)
		id := uuid.New()
		_, err = canvases.CreateCanvasWithIDInTransaction(f.ctx, db, id, deps.Registry, deps.Encryptor, deps.AuthService,
			deps.WebhookBaseURL, f.factory.OrganizationID, document.Name, "", &f.factory.ID, nodes, edges)
		require.NoError(t, err)
		canvas, err := models.FindCanvasInTransaction(db, f.factory.OrganizationID, id)
		require.NoError(t, err)
		if !strings.HasPrefix(placement, "phase-") {
			require.NoError(t, canvas.SetColumnKey(db, placement))
		}
		canvasesByPlacement[placement] = canvas
	}
	steps := append([]models.FactoryLineStep{}, f.line.Steps...)
	steps = append(steps, models.FactoryLineStep{Type: models.FactoryLineStepTypeRunApp, AppID: canvasesByPlacement["phase-1"].ID, Entrypoint: "on-run"})
	require.NoError(t, f.line.Update(db, nil, steps, nil))
	// A phase runner can also execute from a board stage without changing its On Run binding.
	require.NoError(t, canvasesByPlacement["phase-1"].SetColumnKey(db, customStage.Key))
	revisions := map[uuid.UUID]int64{}
	for _, canvas := range canvasesByPlacement {
		revisions[canvas.ID] = configurationRevisionCount(t, canvas)
	}
	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(),
	})
	require.NoError(t, err)
	bundle := exported.Bundle
	require.Len(t, bundle.Files, len(placements)+1)
	before := configurationResourceCounts(t)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	unchanged, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, unchanged.Changed)
	require.Equal(t, before, configurationResourceCounts(t))
	for _, canvas := range canvasesByPlacement {
		require.NotEmpty(t, configurationMapping(t, canvas).ManifestID)
		require.Equal(t, revisions[canvas.ID], configurationRevisionCount(t, canvas))
	}
	desiredSources := map[string]string{}
	for _, file := range bundle.Files[1:] {
		require.Contains(t, file.Content, "Inspect the task.")
		document, err := automationspec.Parse(file.Content)
		require.NoError(t, err)
		document.Agent = nil
		document.Steps[0].Prompt = "Review the task."
		source, err := automationspec.Encode(document.Definition)
		require.NoError(t, err)
		file.Content = "# Inherit the workspace agent.\n" + source
		desiredSources[file.Path] = file.Content
	}
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Len(t, plan.Changes, len(placements))
	changed, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, changed.Changed)
	after := configurationResourceCounts(t)
	require.Equal(t, before["workflow_versions"]+int64(len(placements)), after["workflow_versions"])
	require.Equal(t, before["automations_as_code"]+int64(len(placements)), after["automations_as_code"])
	phaseRunner, err := models.FindCanvasInTransaction(db, f.r.Organization.ID, canvasesByPlacement["phase-1"].ID)
	require.NoError(t, err)
	require.Equal(t, customStage.Key, *phaseRunner.ColumnKey)
	require.Equal(t, "onRun", findIntakeNode(resetTestLiveVersion(t, phaseRunner).Nodes, "on-run").ComponentName())
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	unchanged, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, unchanged.Changed)
	require.Equal(t, after, configurationResourceCounts(t))
	exported, err = ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(),
	})
	require.NoError(t, err)
	for _, file := range exported.Bundle.Files[1:] {
		require.Equal(t, desiredSources[file.Path], file.Content)
		document, err := automationspec.Parse(file.Content)
		require.NoError(t, err)
		require.Nil(t, document.Agent)
	}
}

func TestFactoryConfigurationExportDisambiguatesCustomFilenames(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "first", "Inspect Task")
	addConfigurationLifecycleAutomation(t, bundle, "second", "Inspect Task!")
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)

	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.Key})
	require.NoError(t, err)
	bundle = exported.Bundle
	require.Len(t, bundle.Files, 3)
	require.Equal(t, ".superplane/automations/inspect-task-2.yaml", bundle.Files[1].Path)
	require.Equal(t, ".superplane/automations/inspect-task.yaml", bundle.Files[2].Path)
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
}

func TestFactoryConfigurationRemovesPublishedStepDirectory(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "inspect", "Inspect")
	bundle.Files[1].Content += "  - name: Print\n    bash: pwd\n"
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	canvas, err := models.FindCanvasByName(db, f.r.Organization.ID, &f.factory.ID, "Inspect")
	require.NoError(t, err)
	published := resetTestLiveVersion(t, canvas)
	agent := selectCustomAutomationAgent(published.Nodes)
	delete(agent.Configuration, "workingDirectory")
	steps := agent.Configuration["steps"].([]any)
	steps[0].(map[string]any)["workingDirectory"] = "repo/web"
	steps[1].(map[string]any)["workingDirectory"] = ""
	require.NoError(t, canvases.PublishGeneratedCanvasNodes(f.ctx, db, canvas, f.r.User, "Publish historical steps",
		published.Nodes, published.Edges, intakePublisherOptions(testIntakeDependencies(f.r), f.factory.OrganizationID)))
	published = resetTestLiveVersion(t, canvas)
	authored, err := models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, canvas.ID.String())
	require.NoError(t, err)
	authored.ArtifactRevision = published.ID.String()
	authored.Source = "# Check the workspace\n" + strings.Replace(authored.Source, "    prompt:", "    working_directory: repo/web\n    prompt:", 1)
	require.NoError(t, authored.Save(db))

	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.Key})
	require.NoError(t, err)
	file := exported.Bundle.Files[1]
	require.Contains(t, file.Content, "# Check the workspace")
	require.NotContains(t, file.Content, "working_directory")
	plan = f.plan(t, exported.Bundle)
	require.Empty(t, plan.Diagnostics)
	require.Len(t, plan.Changes, 1)
	require.Contains(t, plan.Changes[0].FieldPath, "steps[0].working_directory")
	require.Equal(t, "repo/web", plan.Changes[0].PreviousValue)
	require.Equal(t, "null", plan.Changes[0].RequestedValue)
	applied, err := f.apply(exported.Bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, applied.Changed)
	current, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	require.NotEqual(t, published.ID, current.ID)
	agent = selectCustomAutomationAgent(current.Nodes)
	require.Equal(t, ".", agent.Configuration["workingDirectory"])
	step := agent.Configuration["steps"].([]any)[0]
	require.NotContains(t, step, "workingDirectory")
	original, err := models.FindCanvasVersionInTransaction(db, canvas.ID, published.ID)
	require.NoError(t, err)
	originalStep := selectCustomAutomationAgent(original.Nodes).Configuration["steps"].([]any)[0]
	require.Equal(t, "repo/web", originalStep.(map[string]any)["workingDirectory"])
	plan = f.plan(t, exported.Bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
}

func exportFactoryConfigurationCustom(tx *gorm.DB, factory *models.Factory, canvas *models.Canvas, version *models.CanvasVersion, placement string) (string, error) {
	authored, err := findLegacyAutomationSource(tx, canvas)
	if err != nil {
		return "", err
	}
	return renderFactoryConfigurationCustom(tx, factory, canvas, version, placement, authored)
}
