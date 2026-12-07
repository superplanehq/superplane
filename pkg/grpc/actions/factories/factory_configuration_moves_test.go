package factories

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

func TestFactoryConfigurationRejectsScheduledMoveToCustomStage(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	stageID := uuid.New()
	stages := slices.Insert(f.line.StagesValue(), 3, models.FactoryLineStage{
		ID: stageID, Key: "custom-" + stageID.String(), Name: "Review", Kind: models.FactoryLineStagePhase,
	})
	require.NoError(t, f.line.UpdateConfiguration(db, nil, nil, nil, stages))
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "audit", "Audit")
	source := bundle.Files[1]
	source.Content = strings.Replace(source.Content, "run_context: [task]", "run_context: [workspace]", 1)
	source.Content = strings.Replace(source.Content, "uses: manual", "uses: schedule\n    config:\n      cron: '0 9 * * *'", 1)
	applyConfigurationBundle(t, f, bundle)
	unchanged := f.plan(t, bundle)
	require.Empty(t, unchanged.Diagnostics)
	require.Empty(t, unchanged.Changes)

	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[3].Automations = manifest.Stages[2].Automations
		manifest.Stages[2].Automations = []factoryConfigurationAutomation{}
	})
	before := configurationResourceCounts(t)
	plan := f.plan(t, bundle)
	require.Len(t, plan.Diagnostics, 1)
	require.Equal(t, source.Path, plan.Diagnostics[0].Path)
	require.Equal(t, "triggers[0].uses", plan.Diagnostics[0].Field)
	require.Contains(t, plan.Diagnostics[0].Message, "Custom stage automations support only")
	require.Empty(t, plan.BaseStateToken)
	require.Equal(t, before, configurationResourceCounts(t))
}

func TestFactoryConfigurationRejectsMoveToRunnerPhase(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "audit", "Audit")
	applyConfigurationBundle(t, f, bundle)
	original := configurationCanvasByName(t, f, "Audit")

	db := database.DB(t.Context())
	steps := append([]models.FactoryLineStep{}, f.line.Steps...)
	steps = append(steps, f.line.Steps[0])
	require.NoError(t, f.line.UpdateConfiguration(db, nil, steps, nil, nil))
	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(),
	})
	require.NoError(t, err)
	bundle = exported.Bundle
	var destinationField string
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		var moved factoryConfigurationAutomation
		for i := range manifest.Stages {
			manifest.Stages[i].Automations = slices.DeleteFunc(manifest.Stages[i].Automations, func(automation factoryConfigurationAutomation) bool {
				if automation.ID != configurationMapping(t, original).ManifestID {
					return false
				}
				moved = automation
				return true
			})
		}
		require.NotEmpty(t, moved.ID)
		require.NotEmpty(t, manifest.Stages[2].Run)
		destinationField = fmt.Sprintf("stages[2].automations[%d]", len(manifest.Stages[2].Automations))
		manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, moved)
	})

	plan := f.plan(t, bundle)
	require.Len(t, plan.Diagnostics, 1)
	require.Equal(t, destinationField, plan.Diagnostics[0].Field)
	require.Contains(t, plan.Diagnostics[0].Message, "cannot move to this phase")
}

func TestFactoryConfigurationMovesCustomAutomationWithoutReplacingIdentity(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	first, second := uuid.New(), uuid.New()
	stages := slices.Insert(f.line.StagesValue(), 2,
		models.FactoryLineStage{ID: first, Key: "custom-" + first.String(), Name: "First review", Kind: models.FactoryLineStagePhase},
		models.FactoryLineStage{ID: second, Key: "custom-" + second.String(), Name: "Second review", Kind: models.FactoryLineStagePhase},
	)
	require.NoError(t, f.line.UpdateConfiguration(db, nil, nil, nil, stages))
	bundle := f.export(t)
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, factoryConfigurationAutomation{
			ID: "audit", Uses: "automations/audit.yaml", With: map[string]any{"target": "preview"},
		})
	})
	bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{
		Path:    ".superplane/automations/audit.yaml",
		Content: "apiVersion: v2\nkind: Automation\nname: Audit\ninputs:\n  target: {type: string}\ntriggers:\n  - uses: task_enters_stage\nsteps:\n  - name: Inspect\n    prompt: Inspect {{ inputs.target }}.\n",
	})
	applyConfigurationBundle(t, f, bundle)
	original := configurationCanvasByName(t, f, "Audit")
	originalMapping := configurationMapping(t, original)
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[3].Automations = manifest.Stages[2].Automations
		manifest.Stages[2].Automations = []factoryConfigurationAutomation{}
	})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	moved, err := models.FindCanvasInTransaction(db, f.r.Organization.ID, original.ID)
	require.NoError(t, err)
	movedMapping := configurationMapping(t, moved)
	require.Equal(t, originalMapping.ManifestID, movedMapping.ManifestID)
	require.Equal(t, originalMapping.Binding, movedMapping.Binding)
	require.Equal(t, "preview", movedMapping.SuppliedInputs["target"])
	require.Equal(t, "custom-"+second.String(), movedMapping.StageKey)
	require.Equal(t, "custom-"+second.String(), *moved.ColumnKey)
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
}
