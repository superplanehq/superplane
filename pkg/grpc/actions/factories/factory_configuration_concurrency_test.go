package factories

import (
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"strings"
	"testing"
)

func TestFactoryConfigurationOmitsConcurrencyAndPreservesLiveLimit(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	limit := 20
	f.line.Steps[0].MaxParallelism = &limit
	require.NoError(t, f.line.UpdateConfiguration(db, nil, f.line.Steps, nil, nil))
	revisions := configurationRevisionCount(t, f.canvas)
	bundle := f.export(t)
	require.NotContains(t, bundle.Files[0].Content, "max_parallelism:")
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
	bundle.Files[0].Content = strings.ReplaceAll(bundle.Files[0].Content, "Original instructions", "Keep the live limit.")
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	result, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	line, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, limit, line.Steps[0].EffectiveMaxParallelism())
	require.Equal(t, revisions+1, configurationRevisionCount(t, f.canvas))
}
