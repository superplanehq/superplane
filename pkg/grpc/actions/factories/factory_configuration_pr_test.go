package factories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gopkg.in/yaml.v3"
)

func TestConfigurationPRKeepsAutomationSettings(t *testing.T) {
	var root yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte("stages:\n  - id: code\n    name: Code\n    automations: [{id: bot, uses: example}] # keep\n  - id: verify\n    name: Verify\n    automations: []\n"), &root))
	off := false
	stages := []models.FactoryLineStage{{ConfigurationID: "verify", Name: "Review", AutoAdvance: &off}, {ConfigurationID: "code", Name: "Code"}}
	content, err := editConfigurationStages(root.Content[0], stages, map[string]string{"bot": "verify"})
	require.NoError(t, err)
	require.Contains(t, content, "# keep")
	var result factoryConfigurationManifest
	require.NoError(t, yaml.Unmarshal([]byte(content), &result))
	require.Equal(t, "Review", result.Stages[0].Name)
	require.False(t, *result.Stages[0].AutoAdvance)
	require.Equal(t, "example", result.Stages[0].Automations[0].Uses)
	require.Empty(t, result.Stages[1].Automations)
}

func TestConfigurationPRRejectsUnknownAutomation(t *testing.T) {
	_, err := configurationMoveIDs(&factoryConfigurationTarget{}, &pb.FactoryLine_StageConfiguration{AutomationMoves: []*pb.FactoryLine_AutomationMove{{AutomationId: uuid.NewString()}}}, nil)
	require.Error(t, err)
}

func TestConfigurationPRBranch(t *testing.T) {
	require.True(t, validConfigurationBranch("factory/review-2"))
	for _, branch := range []string{"", "HEAD", "a..b", "my branch", "x.lock", "refs/heads/main", "a/.b", "a//b", "main:other", "x/", "-x"} {
		require.False(t, validConfigurationBranch(branch), branch)
	}
}

func TestConfigurationPRPreviewValidatesWithoutApplying(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	bundle := f.export(t)
	db := database.DB(t.Context())
	target, err := loadFactoryConfigurationTarget(db, f.r.Organization.ID, f.factory.ID.String(), f.line.ID.String())
	require.NoError(t, err)
	config := &pb.FactoryLine_StageConfiguration{Stages: serializeFactoryLineStages(target.line.StagesValue())}
	config.Stages[1].Name = "Review changes"
	done := config.Stages[len(config.Stages)-1]
	config.Stages[len(config.Stages)-1] = &pb.FactoryLine_Stage{Key: "new-review", Name: "Security", Kind: pb.FactoryLine_STAGE_KIND_PHASE}
	config.Stages = append(config.Stages, done)
	first := bundle.Files[0].Content
	require.NoError(t, proposedConfiguration(target, config, bundle))
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
	reviewed := bundle.Files[0].Content
	bundle.Files[0].Content = first
	require.NoError(t, proposedConfiguration(target, config, bundle))
	require.Equal(t, reviewed, bundle.Files[0].Content)
	require.Equal(t, plan.BaseStateToken, f.plan(t, bundle).BaseStateToken)
	require.Equal(t, first, f.export(t).Files[0].Content)
}
