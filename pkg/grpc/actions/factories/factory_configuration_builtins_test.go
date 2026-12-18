package factories

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	goyaml "gopkg.in/yaml.v3"
	"gorm.io/datatypes"
)

func TestFactoryConfigurationRejectsInvalidBuiltInModelWithoutWrites(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	var manifest factoryConfigurationManifest
	require.NoError(t, goyaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
	found := false
	for _, stage := range manifest.Stages {
		for _, automation := range stage.Automations {
			if automation.Uses != "@superplane/implement" {
				continue
			}
			found = true
			agent := automation.With["agent"].(map[string]any)
			agent["model"] = "unknown-model"
		}
	}
	require.True(t, found)
	content, err := goyaml.Marshal(manifest)
	require.NoError(t, err)
	bundle.Files[0].Content = string(content)
	before := configurationResourceCounts(t)
	plan := f.plan(t, bundle)
	require.NotEmpty(t, plan.Diagnostics)
	require.Contains(t, plan.Diagnostics[0].Field, "agent")
	require.Contains(t, plan.Diagnostics[0].Message, "model")
	require.Empty(t, plan.BaseStateToken)
	_, err = f.apply(bundle, "invalid")
	require.Error(t, err)
	require.Equal(t, before, configurationResourceCounts(t))
}

func TestFactoryConfigurationPortableModelRoundTrip(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider: models.UsageProviderOpenRouter, Enabled: true,
		APIKey: []byte("test-key"), ManagementKey: []byte("test-key"),
		AllowedModels: datatypes.JSONSlice[string]{"openai/gpt-6.2-sol", "anthropic/claude-opus-5.5"},
	})
	require.NoError(t, err)
	for _, selection := range []struct{ requested, portable string }{
		{"hosted::openrouter::openai/gpt-6.2-sol", "gpt-6.2-sol"},
		{"openrouter::openai/gpt-6.2-sol", "gpt-6.2-sol"},
		{"gpt-6.2-sol", "gpt-6.2-sol"},
		{"hosted::openrouter::anthropic/claude-opus-5.5", "claude-opus-5-5"},
		{"openrouter::anthropic/claude-opus-5.5", "claude-opus-5-5"},
		{"claude-opus-5-5", "claude-opus-5-5"},
	} {
		bundle := f.export(t)
		configurationUpdateCatalogAutomation(t, bundle, "implement", func(automation *factoryConfigurationAutomation) {
			agent := automation.With["agent"].(map[string]any)
			agent["model"] = selection.requested
		})
		plan := f.plan(t, bundle)
		require.Empty(t, plan.Diagnostics)
		_, err := f.apply(bundle, plan.BaseStateToken)
		require.NoError(t, err)
		agent := findIntakeNode(resetTestLiveVersion(t, f.canvas).Nodes, implementationAgentNodeID)
		require.Equal(t, selection.portable, agent.Configuration[models.AutomationRequestedModelKey])
		exported := f.export(t)
		require.Contains(t, exported.Files[0].Content, "model: "+selection.portable)
		require.NotContains(t, exported.Files[0].Content, "hosted::")
		repeated := f.plan(t, bundle)
		require.Empty(t, repeated.Diagnostics)
		require.Empty(t, repeated.Changes)
		applied, err := f.apply(bundle, repeated.BaseStateToken)
		require.NoError(t, err)
		require.False(t, applied.Changed)
	}
	require.NoError(t, resetTestOrganization(t, f.r))
	agent := findIntakeNode(resetTestLiveVersion(t, f.canvas).Nodes, implementationAgentNodeID)
	require.Equal(t, "claude-opus-5-5", agent.Configuration[models.AutomationRequestedModelKey])
	require.Contains(t, f.export(t).Files[0].Content, "model: claude-opus-5-5")
}

func TestFactoryConfigurationExplicitModelDoesNotRequireHostedDefault(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	_, err := models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{})
	require.NoError(t, err)
	bundle := f.export(t)
	var manifest factoryConfigurationManifest
	require.NoError(t, goyaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
	for _, stage := range manifest.Stages {
		for _, automation := range stage.Automations {
			if agent, ok := automation.With["agent"].(map[string]any); ok {
				agent["model"] = "sonnet"
			}
		}
	}
	manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, factoryConfigurationAutomation{
		ID: "portable-confidence", Name: "Portable confidence", Uses: "@superplane/merge-confidence",
		With: map[string]any{"agent": map[string]any{"model": "sonnet"}},
	})
	content, err := goyaml.Marshal(manifest)
	require.NoError(t, err)
	bundle.Files[0].Content = string(content)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	canvas, err := models.FindCanvasByName(db, f.factory.OrganizationID, &f.factory.ID, "Portable confidence")
	require.NoError(t, err)
	agent := findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, "assess-risk")
	require.Equal(t, "sonnet", agent.Configuration[models.AutomationRequestedModelKey])
}

func TestFactoryConfigurationBuiltInModelPolicy(t *testing.T) {
	for _, scenario := range []struct{ name, provider string }{{"openrouter", models.UsageProviderOpenRouter}, {"custom", models.UsageProviderCustom}, {"hosted", models.UsageProviderOpenRouter}} {
		t.Run(scenario.name, func(t *testing.T) {
			provider := scenario.provider
			r, factory := resetTestFactory(t)
			db := database.DB(t.Context())
			support.CompleteFactoryOnboarding(t, factory)
			funding := models.UsageFundingSourceBYOK
			component := "runnerOpenRouter"
			modelKey := func(model string) string { return model }
			var credentials map[string]any
			agentIntegrationID := ""
			vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
			if scenario.name == "hosted" {
				funding = models.UsageFundingSourceHosted
				component = models.SuperPlaneRunnerComponent
				modelKey = func(model string) string {
					if model == "" {
						return ""
					}
					return "hosted::openrouter::" + model
				}
				upsertHostedOnboardingProvider(t, db)
				_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
					Provider: provider, Enabled: true, APIKey: []byte("test-hosted-key"), ManagementKey: []byte("test-provisioning-key"),
					AllowedModels: datatypes.JSONSlice[string]{"sonnet", "allowed-model", "other-model"},
				})
				require.NoError(t, err)
			} else {
				for _, feature := range []string{features.FeatureOrganizationBYOK, features.FeatureOrganizationBYOKCustomProvider} {
					require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, feature))
				}
				app := "openrouter"
				if provider == models.UsageProviderCustom {
					app = models.CustomLLMAppName
				}
				agentIntegrationID = createReadyOnboardingIntegration(t, r.Organization.ID, app)
				credentials = map[string]any{"source": "integration", "integration": map[string]any{"name": integrationName(t, r.Organization.ID, agentIntegrationID)}}
				_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, provider, datatypes.JSONSlice[string]{"allowed-model", "other-model"})
				require.NoError(t, err)
			}
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID, AgentIntegrationID: &agentIntegrationID}))
			canvas := resetTestTemplate(t, r, factory, "line-implementation", models.ProviderGitHub, func(doc *yaml.Canvas) {
				for i := range doc.Spec.Nodes {
					agent := &doc.Spec.Nodes[i]
					if !isFactoryAgentHarness(agent.Component) {
						continue
					}
					agent.Component = component
					delete(agent.Configuration, "credentials")
					if credentials != nil {
						agent.Configuration["credentials"] = credentials
					}
					agent.Configuration["llmProvider"] = provider
					agent.Configuration["model"] = modelKey("allowed-model")
				}
			})
			line, err := factory.CreateLine(db, "Delivery", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: "onrun-implement"}})
			require.NoError(t, err)
			f := configurationFixture{r: r, factory: factory, canvas: canvas, line: line, ctx: onboardingContext(r)}
			configureConfigurationCatalogIntegration(t, f, vcsID, models.ProviderGitHub)
			exported, err := ExportFactoryConfiguration(f.ctx, r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: factory.ID.String(), LineId: line.ID.String()})
			require.NoError(t, err)
			bundle := exported.Bundle
			var manifest factoryConfigurationManifest
			require.NoError(t, goyaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
			var settings map[string]any
			for i := range manifest.Stages {
				for j := range manifest.Stages[i].Automations {
					automation := &manifest.Stages[i].Automations[j]
					if automation.Uses == "@superplane/implement" {
						settings = map[string]any{}
						automation.With = map[string]any{"agent": settings}
					}
				}
			}
			require.NotNil(t, settings)
			modelsToCheck := []string{"unavailable-model", "other-model"}
			if funding == models.UsageFundingSourceHosted {
				modelsToCheck = append(modelsToCheck, "")
			}
			for _, model := range modelsToCheck {
				before := configurationResourceCounts(t)
				settings["model"] = modelKey(model)
				content, err := goyaml.Marshal(manifest)
				require.NoError(t, err)
				bundle.Files[0].Content = string(content)
				plan := f.plan(t, bundle)
				if model == "unavailable-model" {
					require.NotEmpty(t, plan.Diagnostics)
					require.Contains(t, plan.Diagnostics[0].Field, "agent.model")
					require.Empty(t, plan.BaseStateToken)
					_, err = f.apply(bundle, "invalid")
					require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
					require.Equal(t, before, configurationResourceCounts(t))
					continue
				}
				require.Empty(t, plan.Diagnostics)
				require.NotEmpty(t, plan.BaseStateToken)
				// Apply must recheck workspace policy after a successful plan.
				permitted := datatypes.JSONSlice[string]{"allowed-model"}
				if model == "" {
					permitted = nil
				}
				inherit := false
				_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, provider, funding, permitted, &inherit)
				require.NoError(t, err)
				_, err = f.apply(bundle, plan.BaseStateToken)
				require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
				require.Equal(t, before, configurationResourceCounts(t))
				_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, provider, funding, datatypes.JSONSlice[string]{"allowed-model", "other-model"})
				require.NoError(t, err)
				applied, err := f.apply(bundle, plan.BaseStateToken)
				require.NoError(t, err)
				require.True(t, applied.Changed)
				require.Equal(t, modelKey(model), findIntakeNode(resetTestLiveVersion(t, f.canvas).Nodes, implementationAgentNodeID).Configuration["model"])
			}
		})
	}
}

func TestFactoryConfigurationBuiltInSettingsSurviveReset(t *testing.T) {
	f := newConfigurationFixture(t)
	seedAutomationTestFleets(t, "team-builds")
	canvas := resetTestTemplate(t, f.r, f.factory, "risk-score", models.ProviderGitHub, func(doc *yaml.Canvas) {
		agent := findYAMLNode(t, doc, "assess-risk")
		agent.Configuration["additionalInstructions"] = "Keep the previous user instructions."
		agent.Configuration["skipSetupCommands"] = true
	})
	before := resetTestLiveVersion(t, canvas)
	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.Key, LineId: f.line.ID.String()})
	require.NoError(t, err)
	var manifest map[string]any
	require.NoError(t, goyaml.Unmarshal([]byte(exported.Bundle.Files[0].Content), &manifest))
	found := false
	for _, rawStage := range manifest["stages"].([]any) {
		stage := rawStage.(map[string]any)
		automations, _ := stage["automations"].([]any)
		for _, rawAutomation := range automations {
			automation := rawAutomation.(map[string]any)
			if automation["uses"] != "@superplane/merge-confidence" {
				continue
			}
			found = true
			automation["with"] = map[string]any{"agent": map[string]any{
				"additional_instructions": "", "model": "", "thinking_level": "low", "timeout": "2h",
				"skip_setup_commands": false, "skip_repository_checkout": true, "fleet": "team-builds", "max_simultaneous_runs": 7,
			}}
		}
	}
	require.True(t, found, "Verify must export its built-in automation")
	encoded, err := goyaml.Marshal(manifest)
	require.NoError(t, err)
	exported.Bundle.Files[0].Content = string(encoded)
	plan := f.plan(t, exported.Bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
	applied, err := f.apply(exported.Bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, applied.Changed)
	current := resetTestLiveVersion(t, canvas)
	agent := findIntakeNode(current.Nodes, "assess-risk")
	require.NotNil(t, agent)
	for field, expected := range map[string]any{
		"additionalInstructions": "", "model": "", "thinkingLevel": "low", "executionTimeoutSeconds": float64(7200),
		models.AutomationRequestedModelKey: "",
		"skipSetupCommands":                false, "skipRepositoryCheckout": true, "machineType": "team-builds",
	} {
		require.Equal(t, expected, agent.Configuration[field], field)
		findIntakeNode(before.Nodes, "assess-risk").Configuration[field] = expected
	}
	require.Equal(t, 7, agent.Concurrency.EffectiveMax())
	expectedAgent := findIntakeNode(before.Nodes, "assess-risk")
	require.Equal(t, expectedAgent.Concurrency.Key, agent.Concurrency.Key)
	expectedAgent.Concurrency.Max = agent.Concurrency.Max
	bundle := f.export(t)
	require.Contains(t, bundle.Files[0].Content, "fleet: team-builds")
	require.Contains(t, bundle.Files[0].Content, "max_simultaneous_runs: 7")
	roundTrip := f.plan(t, bundle)
	require.Empty(t, roundTrip.Diagnostics)
	require.Empty(t, roundTrip.Changes)
	// Configuration application keeps the installed template and managed prompts.
	require.ElementsMatch(t, before.Nodes, current.Nodes)
	require.ElementsMatch(t, before.Edges, current.Edges)
	require.NoError(t, resetTestOrganization(t, f.r))
	agent = findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, "assess-risk")
	require.NotNil(t, agent)
	require.Equal(t, "", agent.Configuration["additionalInstructions"])
	require.Equal(t, "", agent.Configuration["model"])
	require.Equal(t, "low", agent.Configuration["thinkingLevel"])
	require.EqualValues(t, 7200, agent.Configuration["executionTimeoutSeconds"])
	require.Equal(t, false, agent.Configuration["skipSetupCommands"])
	require.Equal(t, true, agent.Configuration["skipRepositoryCheckout"])
	require.Equal(t, "team-builds", agent.Configuration["machineType"])
	require.Equal(t, 7, agent.Concurrency.EffectiveMax())
}

func TestFactoryConfigurationOmitsDefaultsAndRestoresOmittedOverrides(t *testing.T) {
	f := newConfigurationFixture(t)
	parallelism := models.DefaultFactoryLineStepMaxParallelism
	f.line.Steps[0].MaxParallelism = &parallelism
	require.NoError(t, f.line.Update(database.DB(t.Context()), nil, f.line.Steps, nil))
	resetTestTemplate(t, f.r, f.factory, "risk-score", models.ProviderGitHub, func(*yaml.Canvas) {})
	bundle := f.export(t)
	initialPlan := f.plan(t, bundle)
	require.Empty(t, initialPlan.Diagnostics)
	require.Empty(t, initialPlan.Changes)
	require.NotContains(t, bundle.Files[0].Content, "max_parallelism:")
	require.NotContains(t, bundle.Files[0].Content, "execution_timeout_seconds:")
	require.NotContains(t, bundle.Files[0].Content, "skip_setup_commands:")

	for _, field := range []string{"additional_instructions", "agent"} {
		var manifest factoryConfigurationManifest
		require.NoError(t, goyaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
		for i := range manifest.Stages {
			for j := range manifest.Stages[i].Automations {
				automation := &manifest.Stages[i].Automations[j]
				if automation.Uses == "@superplane/merge-confidence" {
					require.Empty(t, automation.With)
				}
				if automation.Uses == "@superplane/implement" {
					if field == "additional_instructions" {
						agent := automation.With["agent"].(map[string]any)
						require.Equal(t, "Original instructions", agent[field])
						delete(agent, field)
					} else {
						delete(automation.With, field)
					}
				}
			}
		}
		content, err := goyaml.Marshal(manifest)
		require.NoError(t, err)
		bundle.Files[0].Content = string(content)
		plan := f.plan(t, bundle)
		require.Empty(t, plan.Diagnostics)
		require.NotEmpty(t, plan.Changes, "Removing %s must restore its defaults", field)
		result, err := f.apply(bundle, plan.BaseStateToken)
		require.NoError(t, err)
		require.True(t, result.Changed)
		bundle = f.export(t)
	}
	agent := findIntakeNode(resetTestLiveVersion(t, f.canvas).Nodes, implementationAgentNodeID)
	require.Empty(t, agent.Configuration["additionalInstructions"])
	require.Empty(t, agent.Configuration["thinkingLevel"])
	require.EqualValues(t, 3600, agent.Configuration["executionTimeoutSeconds"])
	bundle = f.export(t)
	require.NotContains(t, bundle.Files[0].Content, "with:")
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
}

func TestFactoryConfigurationRejectsInvalidBuiltInAgentFields(t *testing.T) {
	f := newConfigurationFixture(t)
	for _, setting := range []map[string]any{
		{"agents": map[string]any{implementationAgentNodeID: map[string]any{"thinking_level": "high"}}},
		{"additional_instructions": "Use the new agent field."},
		{"agent": map[string]any{"execution_timeout_seconds": 7200}},
		{"agent": map[string]any{"timeout_seconds": 7200}},
		{"agent": map[string]any{"timeout": "1.5s"}},
		{"agent": map[string]any{"max_simultaneous_runs": 0}},
		{"agent": map[string]any{"max_simultaneous_runs": 1.5}},
		{"agent": map[string]any{"fleet": ""}},
		{"agent": map[string]any{"fleet": "unavailable-fleet"}},
	} {
		bundle := f.export(t)
		var manifest factoryConfigurationManifest
		require.NoError(t, goyaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
		manifest.Stages[1].Automations[0].With = setting
		content, err := goyaml.Marshal(manifest)
		require.NoError(t, err)
		bundle.Files[0].Content = string(content)
		before := configurationResourceCounts(t)
		plan := f.plan(t, bundle)
		require.NotEmpty(t, plan.Diagnostics)
		require.True(t, strings.HasPrefix(plan.Diagnostics[0].Field, "stages[1].automations[0].with."))
		require.Empty(t, plan.BaseStateToken)
		_, err = f.apply(bundle, "invalid")
		require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
		require.Equal(t, before, configurationResourceCounts(t))
	}
}

func TestFactoryConfigurationRejectsLossyStoredTimeout(t *testing.T) {
	for _, value := range []any{nil, 1.5, -1, "7200", 999999999999.0} {
		t.Run(fmt.Sprint(value), func(t *testing.T) {
			f := newConfigurationFixture(t)
			live := resetTestLiveVersion(t, f.canvas)
			findIntakeNode(live.Nodes, implementationAgentNodeID).Configuration["executionTimeoutSeconds"] = value
			require.NoError(t, database.DB(t.Context()).Model(live).Update("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)
			_, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.ID.String(), LineId: f.line.ID.String()})
			require.Error(t, err)
			require.Contains(t, err.Error(), "timeout")
		})
	}
}

func TestFactoryConfigurationRemovesLegacyReviewFixTrigger(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	var manifest factoryConfigurationManifest
	require.NoError(t, goyaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
	const name = "Address PR feedback"
	manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, factoryConfigurationAutomation{
		ID: "address-pr-feedback", Name: name, Uses: "@superplane/pr-discussion",
	})
	content, err := goyaml.Marshal(manifest)
	require.NoError(t, err)
	bundle.Files[0].Content = string(content)
	applyConfigurationBundle(t, f, bundle)
	bundle = f.export(t)

	canvas := configurationCanvasByName(t, f, name)
	live := resetTestLiveVersion(t, canvas)
	fixer := *findIntakeNode(live.Nodes, prFeedbackRunnerNodeID)
	fixer.ID, fixer.Name = "fix-code-review", "Address review findings"
	live.Nodes = append(live.Nodes, models.Node{
		ID: "on-code-review", Name: "On review findings", Type: models.NodeTypeTrigger,
		Ref: models.NodeRef{Trigger: &models.TriggerRef{Name: "onBroadcast"}},
		Configuration: map[string]any{
			"app": f.canvas.ID.String(), "enabled": true,
			"filter": `message.payload.type == "code-review.fix-requested"`,
		},
	}, models.Node{
		ID: "claim-code-review", Name: "Claim review findings", Type: models.NodeTypeComponent,
		Ref: models.NodeRef{Component: &models.ComponentRef{Name: prFeedbackActivityComponent}},
	}, fixer)
	live.Edges = append(live.Edges,
		models.Edge{SourceID: "on-code-review", TargetID: "claim-code-review", Channel: "default"},
		models.Edge{SourceID: "claim-code-review", TargetID: "fix-code-review", Channel: "default"},
	)
	require.NoError(t, database.DB(t.Context()).Model(live).Updates(map[string]any{
		"nodes": datatypes.NewJSONSlice(live.Nodes), "edges": datatypes.NewJSONSlice(live.Edges),
	}).Error)
	require.Equal(t, bundle.Files[0].Content, f.export(t).Files[0].Content)

	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes, "identical YAML must retire the legacy trigger")
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	live = resetTestLiveVersion(t, canvas)
	require.Nil(t, findIntakeNode(live.Nodes, "on-code-review"))
	require.Nil(t, findIntakeNode(live.Nodes, "fix-code-review"))
	require.NotNil(t, findIntakeNode(live.Nodes, prFeedbackCommentTriggerNodeID))
	require.Empty(t, f.plan(t, bundle).Changes)
}

func TestFactoryConfigurationLogicalAgentUpdatesEveryDiscussionBranch(t *testing.T) {
	f := newConfigurationFixture(t)
	seedAutomationTestFleets(t, "discussion-runners")
	bundle := f.export(t)
	var manifest factoryConfigurationManifest
	require.NoError(t, goyaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
	const name = "Handle pull request feedback"
	manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, factoryConfigurationAutomation{
		ID: "handle-feedback", Name: name, Uses: "@superplane/pr-discussion",
		With: map[string]any{"agent": map[string]any{
			"additional_instructions": "Keep each response focused.", "timeout": "2h", "thinking_level": "high",
			"fleet": "discussion-runners", "max_simultaneous_runs": 4,
		}},
	})
	content, err := goyaml.Marshal(manifest)
	require.NoError(t, err)
	bundle.Files[0].Content = string(content)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	db := database.DB(t.Context())
	canvas, err := models.FindCanvasByName(db, f.r.Organization.ID, &f.factory.ID, name)
	require.NoError(t, err)
	live := resetTestLiveVersion(t, canvas)
	branches := 0
	for _, node := range live.Nodes {
		if !isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		branches++
		require.Equal(t, "Keep each response focused.", node.Configuration["additionalInstructions"])
		require.EqualValues(t, 7200, node.Configuration["executionTimeoutSeconds"])
		require.Equal(t, "high", node.Configuration["thinkingLevel"])
		require.Equal(t, "discussion-runners", node.Configuration["machineType"])
		require.Equal(t, 4, node.Concurrency.EffectiveMax())
		require.NotEmpty(t, node.Concurrency.Key)
	}
	require.Equal(t, 3, branches)
	plan = f.plan(t, f.export(t))
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	// Each discussion flow can use a different connection in the developer canvas.
	require.NoError(t, models.EnableExperimentalFeature(f.r.Organization.ID, features.FeatureOrganizationBYOK))
	const model = "claude-sonnet-4-6"
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, f.r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{model})
	require.NoError(t, err)
	connections := map[string]map[string]any{}
	for i := range live.Nodes {
		node := &live.Nodes[i]
		if !isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		id := createReadyOnboardingIntegration(t, f.r.Organization.ID, "claude")
		connections[node.ID] = map[string]any{"source": "integration", "integration": map[string]any{"name": integrationName(t, f.r.Organization.ID, id)}}
		node.Ref.Component.Name = "runnerClaudeCode"
		node.Configuration["model"] = model
		node.Configuration["credentials"] = connections[node.ID]
	}
	require.NoError(t, db.Model(live).Update("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)
	bundle = f.export(t)
	configurationUpdateCatalogAutomation(t, bundle, "handle-feedback", func(automation *factoryConfigurationAutomation) {
		agent := automation.With["agent"].(map[string]any)
		delete(agent, "fleet")
		delete(agent, "max_simultaneous_runs")
		automation.With["pr_feedback"] = map[string]any{"mention": "@team"}
	})
	applyConfigurationBundle(t, f, bundle)
	for _, reset := range []bool{false, true} {
		if reset {
			require.NoError(t, resetTestOrganization(t, f.r))
		}
		live = resetTestLiveVersion(t, canvas)
		for id, credentials := range connections {
			node := findIntakeNode(live.Nodes, id)
			require.NotNil(t, node)
			require.Equal(t, credentials, node.Configuration["credentials"], id)
			require.Equal(t, "discussion-runners", node.Configuration["machineType"], id)
			require.Equal(t, 4, node.Concurrency.EffectiveMax(), id)
		}
	}
	for i := range live.Nodes {
		if !isFactoryAgentHarness(live.Nodes[i].ComponentName()) {
			continue
		}
		live.Nodes[i].Configuration["additionalInstructions"] = "Distinct instructions cannot be merged."
		break
	}
	require.NoError(t, db.Model(live).Update("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)
	_, err = ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.ID.String(), LineId: f.line.ID.String()})
	require.Error(t, err)
	require.Contains(t, err.Error(), "distinct")
}
