package factories

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

func TestFactoryConfigurationCustomLegacyModelIsIdempotent(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "portable-audit", "Portable audit")
	original := bundle.Files[1].Content
	bundle.Files[1].Content = original + "agent: {model: hosted::anthropic::sonnet}\n"
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)

	canvas, err := models.FindCanvasByName(database.DB(t.Context()), f.r.Organization.ID, &f.factory.ID, "Portable audit")
	require.NoError(t, err)
	revisions := configurationRevisionCount(t, canvas)
	for _, model := range []string{"hosted::anthropic::sonnet", "anthropic::sonnet", "sonnet"} {
		bundle.Files[1].Content = original + "agent: {model: " + model + "}\n"
		plan = f.plan(t, bundle)
		require.Empty(t, plan.Diagnostics, model)
		require.Empty(t, plan.Changes, model)
		result, err = f.apply(bundle, plan.BaseStateToken)
		require.NoError(t, err, model)
		require.False(t, result.Changed, model)
	}
	require.Equal(t, revisions, configurationRevisionCount(t, canvas))

	// Existing stored YAML can still contain routing keys from an older editor.
	db := database.DB(t.Context())
	authored, err := models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, canvas.ID.String())
	require.NoError(t, err)
	legacySource := original + "agent: {model: hosted::anthropic::sonnet}\n"
	authored.Source = legacySource
	require.NoError(t, authored.Save(db))

	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(),
	})
	require.NoError(t, err)
	var exportedModel string
	for _, file := range exported.Bundle.Files {
		if !strings.HasSuffix(file.Path, "/portable-audit.yaml") {
			continue
		}
		document, err := automationspec.Parse(file.Content)
		require.NoError(t, err)
		require.NotNil(t, document.Agent)
		exportedModel = document.Agent.Model
	}
	require.Equal(t, "sonnet", exportedModel)
	authored, err = models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, canvas.ID.String())
	require.NoError(t, err)
	require.Equal(t, legacySource, authored.Source)
}
