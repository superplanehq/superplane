package factories

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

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
		manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, factoryConfigurationAutomation{ID: "audit", Uses: "automations/audit.yaml"})
	})
	bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{
		Path:    ".superplane/automations/audit.yaml",
		Content: "apiVersion: v2\nkind: Automation\nname: Audit\ntriggers:\n  - uses: task_enters_stage\nsteps:\n  - name: Inspect\n    prompt: Inspect the task.\n",
	})
	applyConfigurationBundle(t, f, bundle)
	original := configurationCanvasByName(t, f, "Audit")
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
	require.Equal(t, original.ConfigurationID, moved.ConfigurationID)
	require.Equal(t, "custom-"+second.String(), *moved.ColumnKey)
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
}
