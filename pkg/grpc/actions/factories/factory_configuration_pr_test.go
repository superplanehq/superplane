package factories

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	gh "github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	canvasyaml "github.com/superplanehq/superplane/pkg/yaml"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

func TestConfigurationPRKeepsAutomationSettings(t *testing.T) {
	var root yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte("stages:\n  - id: code\n    name: Code\n    automations: [{id: bot, uses: example}] # keep\n  - id: verify\n    name: Verify\n    automations: []\n"), &root))
	off := false
	stages := []models.FactoryLineStage{{ConfigurationID: "verify", Name: "Review", AutoAdvance: &off}, {ConfigurationID: "code", Name: "Code"}}
	content, err := editConfigurationStages(root.Content[0], stages, configurationCardMoves{execution: map[string]string{"bot": "verify"}})
	require.NoError(t, err)
	require.Contains(t, content, "# keep")
	var result factoryConfigurationManifest
	require.NoError(t, yaml.Unmarshal([]byte(content), &result))
	require.Equal(t, "Review", result.Stages[0].Name)
	require.False(t, *result.Stages[0].AutoAdvance)
	require.Equal(t, "example", result.Stages[0].Automations[0].Uses)
	require.Empty(t, result.Stages[1].Automations)
}

func TestConfigurationPRSavesDisplayMovesWithoutMovingExecution(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	closure := resetTestTemplate(t, f.r, f.factory, "pr-closure", models.ProviderGitHub, func(*canvasyaml.Canvas) {})
	bundle := f.export(t)
	db := database.DB(t.Context())
	target, err := loadFactoryConfigurationTarget(db, f.r.Organization.ID, f.factory.ID.String(), f.line.ID.String())
	require.NoError(t, err)
	config := &pb.FactoryLine_StageConfiguration{
		Stages: serializeFactoryLineStages(target.line.StagesValue()),
		AutomationMoves: []*pb.FactoryLine_AutomationMove{
			{Type: "agent-step", AutomationId: f.canvas.ID.String(), ExecutionKey: "phase-0", SourceKey: "phase-0", DestinationKey: "done"},
			{Type: "canvas", AutomationId: closure.ID.String(), ExecutionKey: "done", SourceKey: "done", DestinationKey: "verify"},
		},
	}
	version := resetTestLiveVersion(t, closure).ID
	require.NoError(t, proposedConfiguration(target, config, bundle))
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Len(t, plan.Changes, 2)
	applied, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, applied.Changed)
	line, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, f.canvas.ID, line.Steps[0].AppID)
	require.Equal(t, "done", line.Stages[1].AgentDisplayKey)
	retained := configurationCanvasByName(t, f, closure.Name)
	require.Equal(t, closure.ColumnKey, retained.ColumnKey)
	require.Equal(t, "verify", retained.DisplayColumnKey)
	require.Equal(t, version, *retained.LiveVersionID)
	require.Empty(t, f.plan(t, bundle).Changes)
	_, err = workspaceconfig.ManifestReferences(bundle.Files[0].Content, bundle.ManifestPath)
	require.NoError(t, err)
}

func TestConfigurationPRPlansCustomStageDeletionWithSourceFiles(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	id := uuid.New()
	stage := models.FactoryLineStage{ID: id, ConfigurationID: "security", Key: "custom-" + id.String(), Name: "Security", Kind: models.FactoryLineStagePhase}
	require.NoError(t, f.line.UpdateConfiguration(db, nil, nil, nil, slices.Insert(f.line.StagesValue(), 2, stage)))
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "audit", "Audit")
	addConfigurationLifecycleAutomation(t, bundle, "retained", "Retained audit")
	editConfigurationManifest(t, bundle, func(m *factoryConfigurationManifest) {
		m.Stages[3].Automations = append(m.Stages[3].Automations, m.Stages[2].Automations[1])
		m.Stages[2].Automations = m.Stages[2].Automations[:1]
	})
	applyConfigurationBundle(t, f, bundle)
	target, err := loadFactoryConfigurationTarget(db, f.r.Organization.ID, f.factory.ID.String(), f.line.ID.String())
	require.NoError(t, err)
	stages := serializeFactoryLineStages(target.line.StagesValue())
	config := &pb.FactoryLine_StageConfiguration{Stages: slices.Delete(stages, 2, 3)}
	require.NoError(t, proposedConfiguration(target, config, bundle))
	require.Len(t, bundle.Files, 2)
	require.Equal(t, ".superplane/automations/retained.yaml", bundle.Files[1].Path)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
}

func TestConfigurationPRRejectsUnknownAutomation(t *testing.T) {
	stages := []models.FactoryLineStage{{Key: "verify", ConfigurationID: "verify"}}
	config := &pb.FactoryLine_StageConfiguration{Stages: serializeFactoryLineStages(stages), AutomationMoves: []*pb.FactoryLine_AutomationMove{{Type: "canvas", AutomationId: uuid.NewString(), DestinationKey: "verify"}}}
	_, err := configurationMoves(&factoryConfigurationTarget{}, &factoryConfigurationManifest{}, config, stages)
	require.Error(t, err)
}

func TestConfigurationPRBranch(t *testing.T) {
	require.True(t, validConfigurationBranch("factory/review-2"))
	for _, branch := range []string{"", "HEAD", "a..b", "my branch", "x.lock", "refs/heads/main", "a/.b", "a//b", "main:other", "x/", "-x"} {
		require.False(t, validConfigurationBranch(branch), branch)
	}
}

func TestConfigurationPRLoadsSavedManifestPath(t *testing.T) {
	f := newConfigurationFixture(t)
	content := f.export(t).Files[0].Content
	req := configurationSourceRequest(t, f)
	req.ManifestPath = "teams/delivery.yaml"
	_, err := ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.NoError(t, err)

	var proposal configurationProposal
	err = database.DB(t.Context()).Transaction(func(tx *gorm.DB) error {
		return proposal.prepare(tx, f.r.Organization.ID.String(), &pb.OpenFactoryConfigurationPullRequestRequest{
			FactoryId: req.FactoryId, LineId: f.line.ID.String(), Repository: "config/workspaces", BaseBranch: req.Branch,
		})
	})
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/config/workspaces":
			fmt.Fprint(w, `{"id":404,"full_name":"config/workspaces"}`)
		case "/repos/config/workspaces/git/ref/heads/main":
			fmt.Fprint(w, `{"object":{"sha":"base","type":"commit"}}`)
		case "/repos/config/workspaces/git/commits/base":
			fmt.Fprint(w, `{"tree":{"sha":"root"}}`)
		case "/repos/config/workspaces/git/trees/root":
			fmt.Fprint(w, `{"tree":[{"path":"teams","mode":"040000","type":"tree","sha":"teams"}]}`)
		case "/repos/config/workspaces/git/trees/teams":
			fmt.Fprintf(w, `{"tree":[{"path":"delivery.yaml","mode":"100644","type":"blob","sha":"manifest","size":%d}]}`, len(content))
		case "/repos/config/workspaces/git/blobs/manifest":
			fmt.Fprintf(w, `{"encoding":"base64","size":%d,"content":%q}`, len(content), base64.StdEncoding.EncodeToString([]byte(content)))
		default:
			t.Errorf("unexpected GitHub request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := gh.NewClient(server.Client())
	client.BaseURL, err = url.Parse(server.URL + "/")
	require.NoError(t, err)
	bundle, initial, err := proposal.load(t.Context(), client)
	require.NoError(t, err)
	require.False(t, initial)
	require.Equal(t, req.ManifestPath, bundle.ManifestPath)
	require.Equal(t, req.ManifestPath, bundle.Files[0].Path)
	require.Equal(t, content, bundle.Files[0].Content)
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
