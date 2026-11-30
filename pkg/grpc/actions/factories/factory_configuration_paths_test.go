package factories

import (
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"strings"
	"testing"
)

func TestFactoryConfigurationBundleNormalizesSharedReferences(t *testing.T) {
	source := "apiVersion: v2\nkind: Automation\nname: Review\ntriggers:\n  - uses: manual\nsteps:\n  - name: Review\n    bash: echo review\n"
	manifest := "apiVersion: v2\nkind: Factory\nname: Workspace\nstages:\n  - key: verify\n    name: Verify\n    automations:\n      - id: first\n        uses: ../automations/./review.yaml\n      - id: second\n        uses: ../automations/review.yaml\n"
	bundle := &pb.FactoryConfigurationBundle{ManifestPath: "workspaces/delivery.yaml", Files: []*pb.FactoryConfigurationFile{
		{Path: "workspaces/delivery.yaml", Content: manifest}, {Path: "automations/review.yaml", Content: source},
	}}
	parsed, diagnostic := parseFactoryConfigurationBundle(bundle)
	require.Nil(t, diagnostic)
	require.Len(t, parsed.Sources, 1)
	require.Equal(t, "Review", parsed.Stages[0].Automations[0].Name)
	bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{Path: "automations/./review.yaml", Content: source})
	_, diagnostic = parseFactoryConfigurationBundle(bundle)
	require.NotNil(t, diagnostic)
	require.Equal(t, "workspaces/delivery.yaml", diagnostic.Path)
	require.Contains(t, diagnostic.Message, "more than once")
}

func TestFactoryConfigurationManifestAndSourcePathsPreserveAutomation(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "audit", "Audit")
	applyConfigurationBundle(t, f, bundle)
	original := configurationCanvasByName(t, f, "Audit")
	revision := *original.LiveVersionID
	bundle.ManifestPath = "workspaces/delivery.yaml"
	bundle.Files[0].Path = bundle.ManifestPath
	bundle.Files[0].Content = strings.ReplaceAll(bundle.Files[0].Content, "uses: automations/", "uses: ../shared/")
	for _, file := range bundle.Files[1:] {
		file.Path = strings.Replace(file.Path, ".superplane/automations/", "shared/", 1)
	}
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
	stored, err := models.FindCanvasInTransaction(database.DB(t.Context()), f.r.Organization.ID, original.ID)
	require.NoError(t, err)
	require.Equal(t, revision, *stored.LiveVersionID)
}
