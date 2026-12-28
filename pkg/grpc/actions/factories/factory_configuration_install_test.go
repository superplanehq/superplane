package factories

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/proto"
	goyaml "gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

// Installation is owned by the plan/apply boundary: graph-only tests cannot
// detect missing subscriptions, ownership, skipped imports, or partial commits.
func TestFactoryConfigurationInstallsMissingBuiltIns(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[0].Automations = []factoryConfigurationAutomation{{
			ID: "issues", Name: "Issues from YAML", Uses: "@superplane/intake/github-issues",
		}}
	})
	before := configurationResourceCounts(t)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Equal(t, before, configurationResourceCounts(t), "plan must be read-only")
	require.NotEmpty(t, plan.Changes)
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	db := database.DB(t.Context())
	intakes, err := f.factory.ListIntakes(db)
	require.NoError(t, err)
	require.Len(t, intakes, 1)
	require.Equal(t, models.FactoryIntakeInitialImportStatusSkipped, intakes[0].InitialImportStatus)
	installed := intakes[0].Canvas
	live := resetTestLiveVersion(t, installed)
	require.NotEmpty(t, live.Nodes)
	for _, node := range live.Nodes {
		require.Nil(t, node.ErrorMessage, node.ID)
	}
	owner := configurationMapping(t, installed)
	require.Equal(t, "issues", owner.ManifestID)
	resources := configurationResourceCounts(t)
	revision := configurationRevisionCount(t, installed)
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
	require.Equal(t, resources, configurationResourceCounts(t))
	require.Equal(t, revision, configurationRevisionCount(t, installed))

	exported := f.export(t)
	require.Contains(t, exported.Files[0].Content, "id: issues")
	exportedIntake := configurationManifestAutomation(t, exported, "backlog", "issues")
	require.Nil(t, exportedIntake.Binding)
	renamed := proto.Clone(exported).(*pb.FactoryConfigurationBundle)
	renamed.Files[0].Content = strings.Replace(renamed.Files[0].Content, "Issues from YAML", "Renamed issues", 1)
	plan = f.plan(t, renamed)
	require.Empty(t, plan.Diagnostics)
	_, err = f.apply(renamed, plan.BaseStateToken)
	require.NoError(t, err)
	require.Equal(t, revision, configurationRevisionCount(t, installed), "rename must not publish a revision")
	require.Contains(t, f.export(t).Files[0].Content, "id: issues")

	// A deleted installation must receive a new canvas and intake record.
	require.NoError(t, installed.SoftDeleteInTransaction(db))
	plan = f.plan(t, exported)
	require.Empty(t, plan.Diagnostics)
	_, err = f.apply(exported, plan.BaseStateToken)
	require.NoError(t, err)
	intakes, err = f.factory.ListIntakes(db)
	require.NoError(t, err)
	require.Len(t, intakes, 1)
	require.NotEqual(t, installed.ID, intakes[0].CanvasID)
	require.Equal(t, owner.ManifestID, configurationMapping(t, intakes[0].Canvas).ManifestID)
	require.Equal(t, exported.Files[0].Content, f.export(t).Files[0].Content)
}

func TestFactoryConfigurationPlansIntakesWithCodexOwner(t *testing.T) {
	f := configurationCatalogFixture(t)
	db := database.DB(t.Context())
	owner := f.r.User.String()
	require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: proto.Bool(true), CodexDefaultOwnerID: &owner,
	}))
	connection, err := models.CreateCodexConnection(db, f.r.Organization.ID, f.r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("test-bundle"),
	}).Error)
	bundle := f.export(t)
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[0].Automations = []factoryConfigurationAutomation{
			{ID: "issues", Name: "Issues from YAML", Uses: "@superplane/intake/github-issues"},
			{ID: "scheduled", Name: "Scheduled intake", Uses: "@superplane/scheduled-intake"},
		}
	})

	before := configurationResourceCounts(t)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.BaseStateToken)
	require.Equal(t, before, configurationResourceCounts(t))
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	for _, name := range []string{"Issues from YAML", "Scheduled intake"} {
		canvas := configurationCanvasByName(t, f, name)
		createNode := intakeCreateNodeID
		if name == "Scheduled intake" {
			createNode = "create-task"
		}
		require.Equal(t, owner, findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, createNode).Configuration["defaultOwnerId"])
	}
	exported := f.export(t)
	require.NotContains(t, exported.Files[0].Content, "default_owner_id")
	require.NotContains(t, exported.Files[0].Content, "default_owner_email")
	require.NotContains(t, exported.Files[0].Content, owner)
	require.NotContains(t, exported.Files[0].Content, f.r.UserModel.GetEmail())
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	before = configurationResourceCounts(t)

	require.NoError(t, db.Model(connection).Update("status", models.CodexConnectionStatusReconnectRequired).Error)
	rejected := f.plan(t, bundle)
	require.Len(t, rejected.Diagnostics, 1)
	require.Equal(t, "stages[0].automations[0].uses", rejected.Diagnostics[0].Field)
	require.Empty(t, rejected.BaseStateToken)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.ErrorContains(t, err, "Select a default task owner with Codex connected")
	require.Equal(t, before, configurationResourceCounts(t))
}

func TestFactoryConfigurationRunsScriptsBeforeModelSetup(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	_, err := models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{})
	require.NoError(t, err)
	bundle := f.export(t)
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[0].Automations = []factoryConfigurationAutomation{
			{ID: "scan", Name: "Scan dependencies", Uses: "automations/scan.yml"},
			{ID: "refine", Name: "Analyze task", Uses: "@superplane/task-analysis"},
		}
	})
	bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{Path: ".superplane/automations/scan.yml", Content: `apiVersion: v2
kind: Automation
name: Scan dependencies
triggers:
  - uses: manual
    run_context: [workspace]
  - uses: schedule
    config: {cron: "0 9 * * *", timezone: "0"}
steps:
  - name: Check dependencies
    bash: printf 'fixture succeeded\n'
`})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	canvas := configurationCanvasByName(t, f, "Scan dependencies")
	listed, err := ListFactoryAutomations(f.ctx, f.r.Organization.ID.String(), &pb.ListFactoryAutomationsRequest{FactoryId: f.factory.Key})
	require.NoError(t, err)
	var manifestID string
	for _, automation := range listed.GetAutomations() {
		if automation.GetId() == canvas.ID.String() {
			manifestID = automation.GetManifestId()
			require.Equal(t, "backlog", automation.GetManifestStageKey())
		}
	}
	require.Equal(t, "scan", manifestID)
	run, err := RunFactoryCustomAutomation(f.ctx, onboardingDeps(f.r), f.r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{FactoryId: f.factory.ID.String(), AutomationId: canvas.ID.String()})
	require.NoError(t, err)
	require.NotEmpty(t, run.RunId)
	second, err := RunFactoryCustomAutomation(f.ctx, onboardingDeps(f.r), f.r.Organization.ID.String(), &pb.RunFactoryCustomAutomationRequest{FactoryId: f.factory.ID.String(), AutomationId: canvas.ID.String()})
	require.NoError(t, err)
	require.NotEqual(t, run.RunId, second.RunId)
	status, err := DescribeFactoryStageRun(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{FactoryId: f.factory.Key, RunId: run.RunId}, StageRunReadAccess{Tasks: true})
	require.NoError(t, err)
	require.Equal(t, run.RunId, status.GetRun().GetRun().GetId())
}

func TestFactoryConfigurationInstallationRollsBackAfterPartialProgress(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[0].Automations = []factoryConfigurationAutomation{
			{ID: "first", Name: "First intake", Uses: "@superplane/intake/github-issues"},
			{ID: "second", Name: "Second intake", Uses: "@superplane/intake/github-issues"},
		}
	})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	before := configurationResourceCounts(t)
	db := database.DB(t.Context())
	created := 0
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("configuration_intake_failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "factory_intakes" {
			created++
			if created == 2 {
				tx.AddError(errors.New("second intake failed"))
			}
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Create().Remove("configuration_intake_failure") })
	_, err := f.apply(bundle, plan.BaseStateToken)
	require.Error(t, err)
	require.Equal(t, 2, created, "failure must happen after the first installation")
	require.Equal(t, before, configurationResourceCounts(t))
}

func TestFactoryConfigurationRestoresFiveDeletedBuiltIns(t *testing.T) {
	f := configurationCatalogFixture(t)
	bundle := f.export(t)
	var manifest factoryConfigurationManifest
	require.NoError(t, goyaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
	entries := []struct{ stage, id, name, uses string }{
		{"backlog", "analysis", "Backlog", "@superplane/task-analysis"},
		{"done", "closure", "PR Closure", "@superplane/pr-closure"},
		{"backlog", "issues", "GitHub issues", "@superplane/intake/github-issues"},
		{"backlog", "schedule", "Scheduled intake", "@superplane/scheduled-intake"},
		{"verify", "confidence", "Merge confidence", "@superplane/merge-confidence"},
		{"verify", "discussion", "PR discussion", "@superplane/pr-discussion"},
		{"verify", "checks", "PR checks", "@superplane/pr-checks"},
	}
	for _, entry := range entries {
		for i := range manifest.Stages {
			if manifest.Stages[i].ID != entry.stage {
				continue
			}
			automation := factoryConfigurationAutomation{ID: entry.id, Name: entry.name, Uses: entry.uses}
			if entry.id == "checks" {
				automation.With = map[string]any{"pr_feedback": map[string]any{"check_names": []any{"CI"}}}
			}
			manifest.Stages[i].Automations = append(manifest.Stages[i].Automations, automation)
		}
	}
	content, err := goyaml.Marshal(manifest)
	require.NoError(t, err)
	bundle.Files[0].Content = string(content)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	exported := f.export(t)
	db := database.DB(t.Context())
	canvases, err := f.factory.ListCanvases(db)
	require.NoError(t, err)
	require.Len(t, canvases, 8)
	deleted := map[string]uuid.UUID{}
	retained := map[uuid.UUID]uuid.UUID{}
	for i := range canvases {
		canvas := &canvases[i]
		if canvas.ID == f.canvas.ID || canvas.Name == "Backlog" || canvas.Name == "PR Closure" {
			retained[canvas.ID] = *canvas.LiveVersionID
			continue
		}
		deleted[canvas.Name] = canvas.ID
		require.NoError(t, canvas.SoftDeleteInTransaction(db))
	}
	require.Len(t, deleted, 5)
	plan = f.plan(t, exported)
	require.Empty(t, plan.Diagnostics)
	require.Len(t, plan.Changes, 5)
	_, err = f.apply(exported, plan.BaseStateToken)
	require.NoError(t, err)
	canvases, err = f.factory.ListCanvases(db)
	require.NoError(t, err)
	require.Len(t, canvases, 8)
	for _, canvas := range canvases {
		if previous, exists := retained[canvas.ID]; exists {
			require.Equal(t, previous, *canvas.LiveVersionID)
			continue
		}
		require.NotEqual(t, deleted[canvas.Name], canvas.ID)
	}
	require.Equal(t, exported.Files[0].Content, f.export(t).Files[0].Content)
}
