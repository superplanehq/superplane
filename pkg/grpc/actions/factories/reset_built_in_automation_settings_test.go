package factories

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/factories/mergeconfidence"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases/changesets"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/proto"
	goyaml "gopkg.in/yaml.v3"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestResetBuiltInAutomationPreservesTaskAnalysisRemoval(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	deps := IntakeDependencies{Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000"}
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = CreateFactoryIntake(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryIntakeRequest{FactoryId: factory.ID.String(), Source: pb.FactoryIntake_SOURCE_GITHUB_ISSUES})
	require.NoError(t, err)
	planner := liveBacklogCanvas(t, factory)
	_, err = DeleteFactoryAutomation(ctx, r.Organization.ID.String(), &pb.DeleteFactoryAutomationRequest{FactoryId: factory.ID.String(), AutomationId: planner.ID.String()})
	require.NoError(t, err)
	require.NoError(t, resetTestOrganization(t, r))
	has, err := factoryHasOnWorkOrderCanvas(db, factory)
	require.NoError(t, err)
	assert.False(t, has)
	intakes, err := factory.ListIntakes(db)
	require.NoError(t, err)
	require.Len(t, intakes, 1)
	restored, err := CreateFactoryAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryAutomationRequest{FactoryId: factory.ID.String(), TemplateId: models.FactoryAppTemplateBacklogID})
	require.NoError(t, err)
	require.NoError(t, resetTestOrganization(t, r))
	has, err = factoryHasOnWorkOrderCanvas(db, factory)
	require.NoError(t, err)
	assert.True(t, has)
	assert.NotEqual(t, planner.ID.String(), restored.GetAutomation().GetId())
}

func TestResetBuiltInAutomationPreservesImplementationSettings(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	cases := []struct {
		provider     string
		max          int
		instructions string
		canvas       *models.Canvas
		draft        bool
	}{
		{provider: models.ProviderGitHub, max: 7, instructions: "Avoid new dependencies. Include API examples in pull requests.", draft: true},
		{provider: models.ProviderBitbucket, max: 9, instructions: "Document {{ example }} in the pull request.", draft: true},
		{provider: models.ProviderGitHub, max: 3, instructions: ""},
	}
	for i := range cases {
		tc := &cases[i]
		factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		tc.canvas = resetTestTemplate(t, r, factory, "line-implementation", tc.provider, func(doc *yaml.Canvas) {
			agent := findYAMLNode(t, doc, implementationAgentNodeID)
			agent.Concurrency = &yaml.ConcurrencySpec{Max: &tc.max, Key: "team"}
			agent.Configuration["model"] = models.FormatHostedLLMModelKey(models.UsageProviderOpenRouter, "anthropic/claude-sonnet-4-6")
			agent.Configuration[models.AutomationRequestedModelKey] = "claude-sonnet-4-6"
			agent.Configuration["thinkingLevel"] = "low"
			agent.Configuration["machineType"] = "team-builds"
			agent.Configuration["additionalInstructions"] = tc.instructions
			agent.Configuration["executionTimeoutSeconds"] = 0
			agent.Configuration["disabledAgentResourceIds"] = []any{}
			agent.Configuration["disabledAgentResourceTools"] = map[string]any{"github-resource": []any{"delete_issue"}}
			agent.Configuration["enabledAgentResourceTools"] = map[string]any{"github-resource": []any{"get_issue"}}
			implementationStep(t, agent, "Implementation")["prompt"] = "Retired implementation prompt"
			setResetTestDraftPullRequests(t, doc, tc.draft)
		})
	}
	require.NoError(t, resetTestOrganization(t, r))
	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			version := resetTestLiveVersion(t, tc.canvas)
			agent := findIntakeNode(version.Nodes, implementationAgentNodeID)
			require.NotNil(t, agent)
			assert.Equal(t, "runnerSuperPlane", agent.ComponentName())
			assert.Equal(t, models.FormatHostedLLMModelKey(models.UsageProviderOpenRouter, "anthropic/claude-sonnet-4-6"), agent.Configuration["model"])
			assert.Equal(t, "claude-sonnet-4-6", agent.Configuration[models.AutomationRequestedModelKey])
			assert.Equal(t, "low", agent.Configuration["thinkingLevel"])
			assert.Equal(t, "team-builds", agent.Configuration["machineType"])
			assert.Equal(t, tc.instructions, agent.Configuration["additionalInstructions"])
			assert.EqualValues(t, 0, agent.Configuration["executionTimeoutSeconds"])
			assert.Equal(t, []any{}, agent.Configuration["disabledAgentResourceIds"])
			assert.Equal(t, map[string]any{"github-resource": []any{"delete_issue"}}, agent.Configuration["disabledAgentResourceTools"])
			assert.Equal(t, map[string]any{"github-resource": []any{"get_issue"}}, agent.Configuration["enabledAgentResourceTools"])
			require.NotNil(t, agent.Concurrency)
			assert.Equal(t, tc.max, agent.Concurrency.EffectiveMax())
			assert.Equal(t, "team", agent.Concurrency.Key)
			assert.Equal(t, tc.draft, resetTestDraftPullRequests(t, version.Nodes))
			assert.NotContains(t, liveCanvasJSON(t, tc.canvas), "retired implementation prompt")
		})
	}
}

func TestResetBuiltInAutomationKeepsThinkingLevelFromModelSourceSwitch(t *testing.T) {
	for _, destination := range []string{modelSourceHosted, modelSourceOpenRouter} {
		t.Run(destination, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			enableInstanceSuperPlaneDefault(t)
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
			stubProviderModels(r.Registry, "openrouter", []string{"anthropic/claude-sonnet-4-6"})
			canvases := map[string]*models.Canvas{}
			for _, level := range []string{"xhigh", "low"} {
				canvases[level] = resetTestTemplate(t, r, factory, "line-implementation", models.ProviderGitHub, func(doc *yaml.Canvas) {
					agent := findYAMLNode(t, doc, implementationAgentNodeID)
					agent.Component = "runnerCodex"
					agent.Configuration["credentials"] = map[string]any{"source": "subscription"}
					agent.Configuration[models.AutomationRequestedModelKey] = ""
					agent.Configuration[runner.ThinkingLevelKey] = level
				})
			}
			_, _, err := SwitchFactoryModelSourceInTransaction(onboardingContext(r), r.Registry, r.Organization.ID.String(), factory.ID.String(), destination, "sk-test", "", "")
			require.NoError(t, err)
			switched := resetTestLiveVersion(t, canvases["xhigh"])
			require.NoError(t, resetTestOrganization(t, r))
			for _, level := range []string{"xhigh", "low"} {
				live := resetTestLiveVersion(t, canvases[level])
				agent := findIntakeNode(live.Nodes, implementationAgentNodeID)
				require.NotNil(t, agent)
				if level == "xhigh" {
					assert.NotEqual(t, switched.ID, live.ID)
					assert.NotContains(t, agent.Configuration, runner.ThinkingLevelKey)
				} else {
					assert.Equal(t, level, agent.Configuration[runner.ThinkingLevelKey])
				}
			}
		})
	}
}

// setResetTestDraftPullRequests sets the "Create draft pull requests" setting.
// Legacy templates hold it on the pull request node. Current templates hold
// it in the agent environment.
func setResetTestDraftPullRequests(t *testing.T, doc *yaml.Canvas, draft bool) {
	t.Helper()
	for i := range doc.Spec.Nodes {
		node := &doc.Spec.Nodes[i]
		if isFactoryPullRequestComponent(node.Component) {
			node.Configuration["draft"] = draft
			return
		}
	}
	entry := factoryEnvironmentEntry(findYAMLNode(t, doc, implementationAgentNodeID).Configuration, factoryDraftPullRequestsEnv)
	require.NotNil(t, entry, "expected the agent to declare %s", factoryDraftPullRequestsEnv)
	entry["value"] = strconv.FormatBool(draft)
}

func resetTestDraftPullRequests(t *testing.T, nodes []models.Node) bool {
	t.Helper()
	for _, node := range nodes {
		if draft, present := factoryDraftPullRequests(node.ComponentName(), node.Configuration); present {
			return draft
		}
	}
	require.Fail(t, "expected a draft pull request setting")
	return false
}

func resetTestTemplate(t *testing.T, r *support.ResourceRegistry, factory *models.Factory, templateID, provider string, configure func(*yaml.Canvas)) *models.Canvas {
	t.Helper()
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, templateID)
	result, err := materializeFactoryTemplate(templateID, provider, factoryTemplateInput{
		appID: canvas.ID.String(), appName: canvas.Name,
		installParams: map[string]string{"appRepository": "acme/app", "defaultBranch": "main"},
		agent:         &factoryTemplateAgent{component: models.SuperPlaneRunnerComponent, credentialSource: "hosted"},
	})
	require.NoError(t, err)
	doc, err := yaml.CanvasFromYAML([]byte(result.canvasYAML))
	require.NoError(t, err)
	configure(doc)
	resetTestPublishCanvas(t, r, canvas, doc)
	return canvas
}

func resetTestLiveVersion(t *testing.T, canvas *models.Canvas) *models.CanvasVersion {
	t.Helper()
	db := database.DB(t.Context())
	current, err := models.FindCanvasInTransaction(db, canvas.OrganizationID, canvas.ID)
	require.NoError(t, err)
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, current)
	require.NoError(t, err)
	return version
}

func resetTestPublishCanvas(t *testing.T, r *support.ResourceRegistry, canvas *models.Canvas, doc *yaml.Canvas) {
	t.Helper()
	doc.Metadata.ID, doc.Metadata.Name = canvas.ID.String(), canvas.Name
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	registry := onboardingDeps(r).automationRegistry()
	nodes, edges, err := doc.Parse(registry, canvas.OrganizationID.String())
	require.NoError(t, err)
	require.NoError(t, canvases.PublishGeneratedCanvasNodesWithOwner(ctx, database.DB(t.Context()), canvas, nil, "Install test template", nodes, edges,
		changesets.CanvasPublisherOptions{Registry: registry, OrgID: canvas.OrganizationID, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000"}))
	reloaded, err := models.FindCanvasInTransaction(database.DB(t.Context()), canvas.OrganizationID, canvas.ID)
	require.NoError(t, err)
	*canvas = *reloaded
}

func resetTestFactory(t *testing.T) (*support.ResourceRegistry, *models.Factory) {
	t.Helper()
	r := support.Setup(t)
	factory, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	return r, factory
}

func resetTestOrganization(t *testing.T, r *support.ResourceRegistry) error {
	t.Helper()
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	_, err := ResetOrganizationBuiltInAutomations(ctx, r.Organization.ID, IntakeDependencies{
		Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000",
	})
	return err
}

func TestResetReviewRequestPreservesFallbackAndAgentSettings(t *testing.T) {
	for _, fallback := range []string{"octocat", ""} {
		t.Run("fallback="+fallback, func(t *testing.T) {
			instructions := ""
			reviewChecks := []any{}
			if fallback != "" {
				instructions = "Publish a detailed explanation of each reviewer. Keep {{ example }} literal."
				reviewChecks = []any{"security"}
			}
			r, factory := resetTestFactory(t)
			integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "github", "workspace-github", nil)
			require.NoError(t, err)
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryReviewRequest))
			source := resetTestTemplate(t, r, factory, "risk-score", models.ProviderGitHub, func(*yaml.Canvas) {})
			var installedCanvas *yaml.Canvas
			canvas := resetTestTemplate(t, r, factory, reviewRequestTemplateID, models.ProviderGitHub, func(doc *yaml.Canvas) {
				installedCanvas = doc
				for _, id := range []string{"list-candidates", "request-reviewers", reviewFindingsBodyNodeID, reviewFindingsCommentNode} {
					findYAMLNode(t, doc, id).Integration = &yaml.IntegrationRef{ID: integration.ID.String(), Name: integration.InstallationName}
				}
				trigger := findYAMLNode(t, doc, reviewRequestTriggerNodeID)
				trigger.Configuration["app"] = source.ID.String()
				trigger.Configuration["enabled"] = false
				agent := findYAMLNode(t, doc, reviewRequestAgentNodeID)
				agent.Configuration["fallbackReviewer"] = fallback
				agent.Configuration["reviewThreshold"] = "critical"
				agent.Configuration["reviewChecks"] = reviewChecks
				agent.Configuration["publishPRCheck"] = fallback != ""
				agent.Configuration["prCheckActivationGeneration"] = 7
				// One case saves publication with only a comment; the other saves it
				// off with no destination, which remains valid.
				agent.Configuration["publishReviewFindings"] = fallback != ""
				agent.Configuration["reviewFindingsBody"] = false
				agent.Configuration["reviewFindingsComment"] = fallback != ""
				agent.Configuration["reviewFindingsBodyActivationGeneration"] = 4
				agent.Configuration["reviewFindingsCommentActivationGeneration"] = 3
				agent.Configuration["additionalInstructions"] = "Publish a detailed explanation of each reviewer. Keep {{ example }} literal."
				agent.Configuration["model"] = models.FormatHostedLLMModelKey(models.UsageProviderOpenRouter, "anthropic/claude-sonnet-4-6")
				agent.Configuration["thinkingLevel"] = "low"
				agent.Configuration["executionTimeoutSeconds"] = 0
				agent.Configuration["machineType"] = "team-builds"
				agent.Configuration["steps"] = []any{map[string]any{"type": "prompt", "prompt": "Retired selection policy"}}
				findYAMLNode(t, doc, "request-reviewers").Configuration["managed"] = false
			})
			if instructions == "" {
				findYAMLNode(t, installedCanvas, reviewRequestAgentNodeID).Configuration["additionalInstructions"] = ""
				resetTestPublishCanvas(t, r, canvas, installedCanvas)
			}
			require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactoryReviewRequest))
			require.NoError(t, resetTestOrganization(t, r))
			version := resetTestLiveVersion(t, canvas)
			for _, id := range []string{"list-candidates", "request-reviewers"} {
				node := findIntakeNode(version.Nodes, id)
				require.NotNil(t, node)
				require.NotNil(t, node.IntegrationID, "%s must keep its GitHub connection after reset", id)
				require.Equal(t, integration.ID.String(), *node.IntegrationID)
			}
			for _, id := range []string{"request-reviewers", "withdraw-reviewers"} {
				node := findIntakeNode(version.Nodes, id)
				require.NotNil(t, node)
				require.Equal(t, true, node.Configuration["managed"], "reset installs managed reconciliation")
				require.NotNil(t, node.IntegrationID)
				require.Equal(t, integration.ID.String(), *node.IntegrationID)
			}
			agent := findIntakeNode(version.Nodes, reviewRequestAgentNodeID)
			require.NotNil(t, agent)
			steps := agent.Configuration["steps"].([]any)
			prompt := steps[1].(map[string]any)["prompt"].(string)
			// The managed policy must replace an installed prompt during reset.
			require.Contains(t, prompt, "Select a contributor to this pull request only when no eligible non-contributor is available.")
			require.Contains(t, prompt, "publicationSummary")
			require.Contains(t, prompt, "publicationReason")
			if instructions != "" {
				require.NotContains(t, prompt, instructions, "saved user instructions stay separate from the managed prompt")
			}
			require.Equal(t, fallback, agent.Configuration["fallbackReviewer"])
			require.Equal(t, "critical", agent.Configuration["reviewThreshold"])
			require.Equal(t, reviewChecks, agent.Configuration["reviewChecks"])
			require.Equal(t, fallback != "", agent.Configuration["publishPRCheck"])
			require.EqualValues(t, 7, agent.Configuration["prCheckActivationGeneration"])
			check := findIntakeNode(version.Nodes, "pr-check-pending")
			require.NotNil(t, check)
			require.Equal(t, fallback != "", check.Configuration["enabled"])
			require.EqualValues(t, 7, check.Configuration["activationGeneration"])
			require.Equal(t, fallback != "", agent.Configuration["publishReviewFindings"])
			require.Equal(t, false, agent.Configuration["reviewFindingsBody"])
			require.Equal(t, fallback != "", agent.Configuration["reviewFindingsComment"])
			mandatory := findIntakeNode(version.Nodes, "withdrawal-comment")
			require.NotNil(t, mandatory)
			require.Equal(t, true, mandatory.Configuration["enabled"], "mandatory explanations do not use optional findings settings")
			require.NotNil(t, mandatory.IntegrationID)
			require.Equal(t, integration.ID.String(), *mandatory.IntegrationID)
			body, comment := findIntakeNode(version.Nodes, reviewFindingsBodyNodeID), findIntakeNode(version.Nodes, reviewFindingsCommentNode)
			require.Contains(t, body.Configuration["body"], "publicationSummary")
			require.Equal(t, body.Configuration["body"], comment.Configuration["body"])
			require.Equal(t, false, body.Configuration["enabled"])
			require.EqualValues(t, 4, body.Configuration["activationGeneration"])
			require.Equal(t, fallback != "", comment.Configuration["enabled"])
			require.EqualValues(t, 3, comment.Configuration["activationGeneration"])
			for _, node := range []*models.Node{body, comment} {
				require.NotNil(t, node.IntegrationID, "%s must keep its GitHub connection after reset", node.ID)
				require.Equal(t, integration.ID.String(), *node.IntegrationID)
			}
			require.Equal(t, instructions, agent.Configuration["additionalInstructions"])
			require.Equal(t, models.FormatHostedLLMModelKey(models.UsageProviderOpenRouter, "anthropic/claude-sonnet-4-6"), agent.Configuration["model"])
			require.Equal(t, "low", agent.Configuration["thinkingLevel"])
			require.EqualValues(t, 0, agent.Configuration["executionTimeoutSeconds"])
			require.Equal(t, "team-builds", agent.Configuration["machineType"])
			trigger := findIntakeNode(version.Nodes, reviewRequestTriggerNodeID)
			require.Equal(t, source.ID.String(), trigger.Configuration["app"])
			require.Equal(t, false, trigger.Configuration["enabled"])
			require.NotContains(t, liveCanvasJSON(t, canvas), "retired selection policy")
		})
	}
}

func TestInstallationResetReviewRequestSetupCommands(t *testing.T) {
	for _, tc := range []struct {
		name     string
		saved    any
		expected bool
	}{
		{name: "legacy installation", expected: true},
		{name: "skip setup", saved: true, expected: true},
		{name: "run setup", saved: false, expected: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryReviewRequest))
			source := resetTestTemplate(t, r, factory, "risk-score", models.ProviderGitHub, func(*yaml.Canvas) {})
			canvas := resetTestTemplate(t, r, factory, reviewRequestTemplateID, models.ProviderGitHub, func(doc *yaml.Canvas) {
				findYAMLNode(t, doc, reviewRequestTriggerNodeID).Configuration["app"] = source.ID.String()
				config := findYAMLNode(t, doc, reviewRequestAgentNodeID).Configuration
				delete(config, "skipSetupCommands")
				config["skipRepositoryCheckout"] = true
				config["enableReviewer"] = true
				if tc.saved != nil {
					config["skipSetupCommands"] = tc.saved
				}
			})
			ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
			result, err := resetBuiltInAutomationForOrganizations(ctx, []models.Organization{*r.Organization}, reviewRequestTemplateID, testIntakeDependencies(r))
			require.NoError(t, err)
			require.Empty(t, result.Failed)
			require.Equal(t, 1, result.Reset)
			agent := findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, reviewRequestAgentNodeID)
			require.NotNil(t, agent)
			require.Equal(t, tc.expected, agent.Configuration["skipSetupCommands"])
			require.Equal(t, true, agent.Configuration["skipRepositoryCheckout"])
			require.Equal(t, true, agent.Configuration["enableReviewer"])
		})
	}
}

func TestResetReviewRequestRejectsFindingsWithoutDestination(t *testing.T) {
	r, factory := resetTestFactory(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryReviewRequest))
	source := resetTestTemplate(t, r, factory, "risk-score", models.ProviderGitHub, func(*yaml.Canvas) {})
	canvas := resetTestTemplate(t, r, factory, reviewRequestTemplateID, models.ProviderGitHub, func(doc *yaml.Canvas) {
		findYAMLNode(t, doc, reviewRequestTriggerNodeID).Configuration["app"] = source.ID.String()
		agent := findYAMLNode(t, doc, reviewRequestAgentNodeID)
		agent.Configuration["publishReviewFindings"] = true
		agent.Configuration["reviewFindingsBody"] = false
		agent.Configuration["reviewFindingsComment"] = false
	})
	before := liveCanvasJSON(t, canvas)
	require.ErrorContains(t, resetTestOrganization(t, r), "select at least one destination")
	require.Equal(t, before, liveCanvasJSON(t, canvas), "reset must not apply settings that cannot be saved")
}

func TestResetBuiltInVerificationSettings(t *testing.T) {
	for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
		for _, templateID := range []string{"risk-score", "pr-closure", "visual-evidence"} {
			template, ok := lookupFactoryAppTemplate(templateID, provider)
			if !ok {
				continue
			}
			t.Run(provider+"/"+templateID, func(t *testing.T) {
				r, factory := resetTestFactory(t)
				canvas := resetTestTemplate(t, r, factory, templateID, provider, func(doc *yaml.Canvas) {
					if templateID == "risk-score" {
						if provider == models.ProviderGitHub {
							for _, id := range []string{"start-assessment-check", "finish-assessment-check"} {
								findYAMLNode(t, doc, id).Component = "github.setPullRequestCheck"
							}
						}
						findYAMLNode(t, doc, "publish-merge-confidence").Configuration["enabled"] = false
						// Simulate an installed version from before completion broadcasts.
						doc.Spec.Nodes = slices.DeleteFunc(doc.Spec.Nodes, func(node yaml.Node) bool {
							return node.Component == "filter" || node.Component == "broadcastMessage"
						})
						doc.Spec.Edges = slices.DeleteFunc(doc.Spec.Edges, func(edge yaml.Edge) bool {
							return edge.SourceID == "publish-merge-confidence" || edge.SourceID == "comment-merge-confidence" || edge.SourceID == "complete-merge-confidence"
						})
					}
					trigger := findYAMLNode(t, doc, template.entrypointNodeID)
					trigger.Configuration["onlyFactoryPullRequests"] = false
					trigger.Configuration["ignoreDrafts"] = false
					action := "opened"
					if provider == models.ProviderBitbucket {
						action = "created"
					}
					trigger.Configuration["actions"] = []any{action}
					for i := range doc.Spec.Nodes {
						node := &doc.Spec.Nodes[i]
						if !isFactoryAgentHarness(node.Component) {
							continue
						}
						node.Configuration["model"] = ""
						node.Configuration["includeVisualEvidence"] = false
						node.Configuration["executionTimeoutSeconds"] = 2400
						node.Configuration["machineType"] = "team-builds"
						if templateID == "risk-score" {
							risk := maps.Clone(node.Configuration["steps"].([]any)[0].(map[string]any))
							risk["name"] = "Risk approval"
							risk["prompt"] = strings.ReplaceAll(risk["prompt"].(string), defaultRiskScoreRules, "Escalation = 5 (critical).") + "\nRetired system instruction"
							custom := map[string]any{"name": "Release policy", "type": "prompt", "prompt": "Merge check: custom-1.\nCheck the release policy."}
							drift := map[string]any{"name": "Drift from Specification", "type": "prompt", "prompt": "Merge check: drift.\nRetired system instruction"}
							steps := []any{risk, drift}
							if provider == models.ProviderBitbucket {
								steps = append(steps, map[string]any{"name": "Correctness", "type": "prompt", "prompt": "Merge check: correctness."})
							}
							node.Configuration["steps"] = append(steps, custom)
						}
					}
				})
				require.NoError(t, resetTestOrganization(t, r))
				version := resetTestLiveVersion(t, canvas)
				trigger := findIntakeNode(version.Nodes, template.entrypointNodeID)
				require.NotNil(t, trigger)
				if templateID == "risk-score" {
					publication := findIntakeNode(version.Nodes, "publish-merge-confidence")
					require.NotNil(t, publication)
					assert.Equal(t, provider+".updatePullRequestBodySection", publication.ComponentName())
					assert.Equal(t, false, publication.Configuration["enabled"])
					if provider == models.ProviderGitHub {
						for _, id := range []string{"start-assessment-check", "finish-assessment-check"} {
							check := findIntakeNode(version.Nodes, id)
							require.NotNil(t, check)
							assert.Equal(t, "github.setPullRequestCheckRun", check.ComponentName())
						}
						gate := findIntakeNode(version.Nodes, "complete-merge-confidence")
						require.NotNil(t, gate)
						assert.Equal(t, "filter", gate.ComponentName())
						broadcast := findIntakeNode(version.Nodes, "broadcast-merge-confidence")
						require.NotNil(t, broadcast)
						assert.Equal(t, "broadcastMessage", broadcast.ComponentName())
						assert.Contains(t, version.Edges, models.Edge{SourceID: "comment-merge-confidence", TargetID: gate.ID, Channel: "default"})
						assert.Contains(t, version.Edges, models.Edge{SourceID: gate.ID, TargetID: broadcast.ID, Channel: "default"})
					}
				}
				assert.Equal(t, false, trigger.Configuration["onlyFactoryPullRequests"])
				assert.Equal(t, false, trigger.Configuration["ignoreDrafts"])
				action := "opened"
				if provider == models.ProviderBitbucket {
					action = "created"
				}
				assert.Equal(t, []any{action}, trigger.Configuration["actions"])
				for _, node := range version.Nodes {
					if !isFactoryAgentHarness(node.ComponentName()) {
						continue
					}
					value, present := node.Configuration["model"]
					assert.True(t, present)
					assert.Equal(t, "", value)
					assert.Equal(t, false, node.Configuration["includeVisualEvidence"])
					assert.EqualValues(t, 2400, node.Configuration["executionTimeoutSeconds"])
					assert.Equal(t, "team-builds", node.Configuration["machineType"])
					if templateID == "risk-score" {
						steps := node.Configuration["steps"].([]any)
						require.Len(t, steps, 3)
						assert.Equal(t, "Risk approval", steps[0].(map[string]any)["name"])
						prompt := steps[0].(map[string]any)["prompt"].(string)
						assert.Contains(t, prompt, "Escalation = 5 (critical).")
						assert.NotContains(t, prompt, "Retired system instruction")
						correctness := steps[1].(map[string]any)
						assert.Equal(t, "Correctness", correctness["name"])
						assert.Equal(t, "correctness", mergeconfidence.MergeCheckID(correctness["prompt"].(string)))
						assert.NotContains(t, correctness["prompt"], "Retired system instruction")
						assert.Equal(t, "Merge check: custom-1.\nCheck the release policy.", steps[2].(map[string]any)["prompt"])
					}
				}
			})
		}
	}
}

func TestResetScheduledIntakeKeepsScheduleAndUserPrompt(t *testing.T) {
	for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
		t.Run(provider, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			prompt := "Find accessibility defects."
			labels := []any{"maintenance", "scheduled"}
			if provider == models.ProviderBitbucket {
				prompt = ""
				labels = []any{}
			}
			repository := "acme/app"
			require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{AppRepository: &repository, VCSProvider: &provider}))
			canvas := resetTestTemplate(t, r, factory, scheduledIntakeTemplateID, provider, func(doc *yaml.Canvas) {
				schedule := findYAMLNode(t, doc, "schedule")
				schedule.Configuration = map[string]any{"type": "cron", "cronExpression": "15 6 * * 1", "timezone": "5.5"}
				create := findYAMLNode(t, doc, "create-task")
				create.Configuration["defaultOwnerId"] = r.User.String()
				create.Configuration["labels"] = labels
				agent := findYAMLNode(t, doc, "scheduled-agent")
				agent.Configuration["executionTimeoutSeconds"] = 600
				agent.Configuration["machineType"] = "team-builds"
				implementationStep(t, agent, "Propose a task")["prompt"] = prompt + scheduledIntakeOutputInstructions
			})
			require.NoError(t, canvas.SetDisplayColumn(database.DB(t.Context()), "done"))
			require.NoError(t, resetTestOrganization(t, r))
			reloaded, err := models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, canvas.ID)
			require.NoError(t, err)
			assert.Equal(t, "done", reloaded.DisplayColumnKey)
			version := resetTestLiveVersion(t, canvas)
			create := findIntakeNode(version.Nodes, "create-task")
			require.NotNil(t, create)
			assert.Equal(t, r.User.String(), create.Configuration["defaultOwnerId"])
			assert.Equal(t, labels, create.Configuration["labels"])
			restored, err := materializeNonIntakeFactoryAppDefaults(database.DB(t.Context()), factory, canvas, version, nil)
			require.NoError(t, err)
			restoredDoc, err := yaml.CanvasFromYAML([]byte(restored.canvasYAML))
			require.NoError(t, err)
			assert.Equal(t, r.User.String(), findYAMLNode(t, restoredDoc, "create-task").Configuration["defaultOwnerId"])
			schedule := findIntakeNode(version.Nodes, "schedule")
			assert.Equal(t, "cron", schedule.Configuration["type"])
			assert.Equal(t, "15 6 * * 1", schedule.Configuration["cronExpression"])
			assert.Equal(t, "5.5", schedule.Configuration["timezone"])
			agent := findIntakeNode(version.Nodes, "scheduled-agent")
			assert.EqualValues(t, 600, agent.Configuration["executionTimeoutSeconds"])
			assert.Equal(t, "team-builds", agent.Configuration["machineType"])
			steps := agent.Configuration["steps"].([]any)
			assert.Equal(t, prompt+scheduledIntakeOutputInstructions, steps[1].(map[string]any)["prompt"])
		})
	}
}

func TestResetBuiltInSettingsFailureRollsBackOrganization(t *testing.T) {
	r, factory := resetTestFactory(t)
	for range 2 {
		resetTestTemplate(t, r, factory, "line-implementation", models.ProviderGitHub, func(doc *yaml.Canvas) {
			setResetTestDraftPullRequests(t, doc, true)
		})
	}
	canvases, err := factory.ListCanvases(database.DB(t.Context()))
	require.NoError(t, err)
	require.Len(t, canvases, 2)
	invalid := &canvases[len(canvases)-1]
	version := resetTestLiveVersion(t, invalid)
	findIntakeNode(version.Nodes, implementationAgentNodeID).Configuration["executionTimeoutSeconds"] = -1
	require.NoError(t, database.DB(t.Context()).Model(version).Update("nodes", datatypes.NewJSONSlice(version.Nodes)).Error)
	err = resetTestOrganization(t, r)
	require.Error(t, err)
	assert.Contains(t, strings.ToLower(err.Error()), "timeout")
	for _, canvas := range canvases {
		assert.Equal(t, *canvas.LiveVersionID, resetTestLiveVersion(t, &canvas).ID)
	}
}

func TestResetSlackIntakePreservesConnectionScopePauseAndOwner(t *testing.T) {
	for _, tc := range []struct {
		name, scope string
		channels    []string
	}{
		{"legacy single channel", "C43", []string{"C43"}},
		{"multiple channels", "C43,C44", []string{"C43", "C44"}},
		{"all channels", "*", []string{"C42", "C43", "C44"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			host := slackIntakeTestHTTP{}
			r.Registry.Integrations[intakeSlackAppName] = &slackIntakeTestIntegration{http: host}
			integration := createSlackIntakeTestIntegration(t, r)
			ctx, orgID := onboardingContext(r), r.Organization.ID.String()
			_, err := CreateFactoryIntake(ctx, onboardingDeps(r), orgID, &pb.CreateFactoryIntakeRequest{
				FactoryId: factory.ID.String(), Source: pb.FactoryIntake_SOURCE_SLACK_MENTIONS,
				IntegrationId: integration.ID.String(), ResourceId: tc.scope, Paused: true,
				Settings: &pb.FactoryIntake_Settings{DefaultOwnerId: proto.String(r.User.String())},
			})
			require.NoError(t, err)

			require.NoError(t, resetTestOrganization(t, r))
			listed, err := ListFactoryIntakes(ctx, orgID, &pb.ListFactoryIntakesRequest{FactoryId: factory.ID.String()})
			require.NoError(t, err)
			require.Len(t, listed.GetIntakes(), 1)
			saved := listed.GetIntakes()[0]
			assert.True(t, saved.GetHealthy())
			assert.True(t, saved.GetPaused())
			assert.Equal(t, integration.ID.String(), saved.GetIntegrationId())
			assert.Equal(t, tc.scope, saved.GetResourceId())
			assert.Equal(t, r.User.String(), saved.GetSettings().GetDefaultOwnerId())

			_, err = UpdateFactoryIntake(ctx, onboardingDeps(r), orgID, &pb.UpdateFactoryIntakeRequest{
				FactoryId: factory.ID.String(), IntakeId: saved.GetId(), Paused: proto.Bool(false),
			})
			require.NoError(t, err)
			for _, channel := range []string{"C42", "C43", "C44"} {
				deliverSlackIntakeMention(t, r, integration, channel, "1700000000.000002")
			}
			db := database.DB(t.Context())
			canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, uuid.MustParse(saved.GetCanvasId()))
			require.NoError(t, err)
			events, err := models.ListRecentCanvasRootEvents(db, canvas.ID, "slack.app.mention", *canvas.CreatedAt, 10)
			require.NoError(t, err)
			require.Len(t, events, len(tc.channels))
			for _, event := range events {
				require.NoError(t, slackIntakeTaskExecution(t, r, canvas, integration, host, &event)())
			}
			orders, err := factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{Limit: 10})
			require.NoError(t, err)
			origins := make([]string, 0, len(orders))
			for _, order := range orders {
				require.NotNil(t, order.Origin())
				origins = append(origins, order.Origin().URL)
			}
			expected := make([]string, 0, len(tc.channels))
			for _, channel := range tc.channels {
				expected = append(expected, "https://example.slack.com/archives/"+channel+"/p1700000000000001")
			}
			assert.ElementsMatch(t, expected, origins)
		})
	}
}

func TestResetIntakePreservesGeneralSettings(t *testing.T) {
	cases := []struct {
		source          string
		restrictAuthors bool
		paused          bool
	}{
		{source: models.FactoryIntakeSourceGitHubIssues},
		{source: models.FactoryIntakeSourceGitHubIssues, restrictAuthors: true},
		{source: models.FactoryIntakeSourceGitHubIssues, paused: true},
		{source: models.FactoryIntakeSourceJiraIssues},
		{source: models.FactoryIntakeSourceSentryExceptions},
		{source: models.FactoryIntakeSourceSentryExceptions, paused: true},
		{source: models.FactoryIntakeSourceDependabotAlerts},
		{source: models.FactoryIntakeSourceDatadog},
		{source: models.FactoryIntakeSourceLinearIssues},
		{source: models.FactoryIntakeSourcePagerDutyIncidents},
		{source: models.FactoryIntakeSourceWebhook},
	}
	for _, tc := range cases {
		source := tc.source
		name := source
		if tc.restrictAuthors {
			name += "/authors-with-access"
		}
		if tc.paused {
			name += "/paused"
		}
		t.Run(name, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			labels := []any{"triage"}
			if tc.paused {
				labels = []any{}
			}
			if source == models.FactoryIntakeSourceGitHubIssues && !tc.paused {
				require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryTaskLabels))
			}
			settings := intakeSettingsOrDefault(source, intakeSettings{})
			settings.DefaultOwnerID = r.User.String()
			switch source {
			case models.FactoryIntakeSourceGitHubIssues:
				if tc.restrictAuthors {
					settings.DefaultOwnerID = r.User.String()
				}
				settings.Labels = []string{"urgent"}
				settings.LabelFilterMode = intakeLabelFilterExclude
				settings.Assignment = intakeAssignmentUnassigned
				settings.AuthorsWithAccess = tc.restrictAuthors
				settings.NewIssues, settings.ReopenedIssues = true, false
				settings.SuperplaneLabelAdded = false
			case models.FactoryIntakeSourceJiraIssues:
				settings.Labels = []string{"urgent"}
				settings.NewIssues, settings.ReopenedIssues = false, true
				settings.JiraMoveOnComplete = false
				settings.JiraCompletionColumn = "QA"
			case models.FactoryIntakeSourceSentryExceptions:
				settings.DefaultOwnerID = r.User.String()
				settings.SentryNewIssues, settings.SentryRegressedIssues, settings.SentryAssignedIssues = false, false, true
				settings.SentryLevels = []string{"fatal", "warning"}
				settings.SentryProjectIDs = []string{"payments", "checkout"}
			case models.FactoryIntakeSourceDependabotAlerts:
				settings.DependabotSeverities = []string{"high"}
			case models.FactoryIntakeSourceDatadog:
				settings.DatadogTriggeredAlerts, settings.DatadogRetriggeredAlerts = false, true
				settings.DatadogEnvironments = []string{"production"}
			case models.FactoryIntakeSourceLinearIssues:
				settings.LinearTeamID = "team-one"
				settings.LinearProjectIDs = []string{"project-one"}
				settings.LinearIncludeNoProject = false
				settings.LinearLabels = []string{"bug"}
			case models.FactoryIntakeSourceWebhook:
				settings.WebhookTitlePath = "issue.summary"
				settings.WebhookDescriptionPath = ""
				settings.WebhookLinkPath = "issue.links.html"
			}
			binding := &intakeBinding{Configuration: map[string]any{"repository": "acme/app", "project": "APP"}}
			var sentryIntegrationID string
			if source == models.FactoryIntakeSourceGitHubIssues {
				id := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
				binding.Integration = &yaml.IntegrationRef{ID: id}
			}
			if source == models.FactoryIntakeSourceSentryExceptions {
				sentryIntegrationID = createReadyOnboardingIntegration(t, r.Organization.ID, "sentry")
				binding.Integration = &yaml.IntegrationRef{ID: sentryIntegrationID}
			}
			doc, err := buildIntakeCanvas(intakeCanvasRequest{
				OrganizationID: r.Organization.ID, FactoryID: factory.ID, Source: source,
				Settings: settings, Binding: binding,
			})
			require.NoError(t, err)
			if source != models.FactoryIntakeSourcePagerDutyIncidents {
				findYAMLNode(t, doc, intakeCreateNodeID).Configuration["labels"] = labels
			}
			if source == models.FactoryIntakeSourceGitHubIssues {
				// Older installations can use different generated node ids.
				for i := range doc.Spec.Nodes {
					if doc.Spec.Nodes[i].ID == intakeTriggerNodeID {
						doc.Spec.Nodes[i].ID = "legacy-trigger"
					}
				}
				for i := range doc.Spec.Edges {
					if doc.Spec.Edges[i].SourceID == intakeTriggerNodeID {
						doc.Spec.Edges[i].SourceID = "legacy-trigger"
					}
				}
			}
			if source == models.FactoryIntakeSourceSentryExceptions {
				useUnconditionalSentryRequests(doc)
			}
			canvas := support.CreateFactoryCanvas(t, r, factory.ID, source)
			resetTestPublishCanvas(t, r, canvas, doc)
			intake, err := factory.CreateIntake(database.DB(t.Context()), canvas.ID, source)
			require.NoError(t, err)
			ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
			var paused *bool
			if source == models.FactoryIntakeSourceGitHubIssues || source == models.FactoryIntakeSourceSentryExceptions {
				paused = &tc.paused
			}
			settings.ConfidencePct = 23
			updated, err := UpdateFactoryIntake(ctx, IntakeDependencies{Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000"}, r.Organization.ID.String(), &pb.UpdateFactoryIntakeRequest{
				FactoryId: factory.ID.String(), IntakeId: intake.ID.String(), Settings: serializeIntakeSettings(source, settings), Paused: paused,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.paused, updated.Intake.GetPaused())
			assert.EqualValues(t, 23, updated.Intake.Settings.GetConfidencePct())
			if source == models.FactoryIntakeSourceSentryExceptions {
				version := resetTestLiveVersion(t, canvas)
				assert.Nil(t, findIntakeNode(version.Nodes, intakeSentryEventHasStackNodeID), "settings updates preserve saved workflows")
			}
			expected := updated.Intake.Settings
			if source == models.FactoryIntakeSourceGitHubIssues || source == models.FactoryIntakeSourceJiraIssues {
				// The editor action historically retains filters, but restores
				// default completion behavior and does not keep an author gate.
				response, err := MaterializeFactoryAutomationDefaults(ctx, r.Organization.ID.String(), &pb.MaterializeFactoryAutomationDefaultsRequest{
					FactoryId: factory.ID.String(), AutomationId: canvas.ID.String(),
				})
				require.NoError(t, err)
				defaults, err := yaml.CanvasFromYAML([]byte(response.CanvasYaml))
				require.NoError(t, err)
				defaultSpec := models.LiveCanvasSpec{Nodes: defaults.Nodes(), Edges: defaults.Edges()}
				restored := serializeIntakeSettings(source, intakeSettingsFromGraph(source, resolveIntakeGraph(source, defaultSpec), defaultSpec))
				assert.Equal(t, settings.DefaultOwnerID, restored.GetDefaultOwnerId())
				assert.Equal(t, expected.GetLabels(), restored.GetLabels())
				assert.Equal(t, expected.GetLabelFilterMode(), restored.GetLabelFilterMode())
				assert.Equal(t, expected.GetAssignment(), restored.GetAssignment())
				assert.Equal(t, expected.GetReopenedIssues(), restored.GetReopenedIssues())
				if source == models.FactoryIntakeSourceJiraIssues {
					assert.True(t, restored.GetJiraMoveOnComplete())
					assert.Empty(t, restored.GetJiraCompletionColumn())
				} else {
					assert.False(t, restored.GetAuthorsWithAccess())
				}
			}
			require.NoError(t, resetTestOrganization(t, r))
			listed, err := ListFactoryIntakes(ctx, r.Organization.ID.String(), &pb.ListFactoryIntakesRequest{FactoryId: factory.ID.String()})
			require.NoError(t, err)
			require.Len(t, listed.Intakes, 1)
			assert.Equal(t, tc.paused, listed.Intakes[0].GetPaused())
			version := resetTestLiveVersion(t, canvas)
			spec := models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
			graph := resolveIntakeGraph(source, spec)
			actual := intakeSettingsFromGraph(source, graph, spec)
			assert.Equal(t, expected, serializeIntakeSettings(source, actual))
			create := findIntakeNode(version.Nodes, graph.CreateNodeID)
			require.NotNil(t, create)
			if source == models.FactoryIntakeSourcePagerDutyIncidents {
				assert.NotContains(t, create.Configuration, "labels")
			} else {
				assert.Equal(t, labels, create.Configuration["labels"])
			}
			if source == models.FactoryIntakeSourceGitHubIssues && !tc.paused {
				payload, err := gitHubIssueEvent(&github.Issue{Number: github.Ptr(42), HTMLURL: github.Ptr("https://github.com/acme/app/issues/42"), Title: github.Ptr("Community issue"), State: github.Ptr("open"), User: &github.User{Login: github.Ptr("community")}}, "acme/app")
				require.NoError(t, err)
				if tc.restrictAuthors {
					payload["action"] = "labeled"
					payload["label"] = map[string]any{"name": "superplane"}
					payload["sender"] = map[string]any{"login": "maintainer"}
				}
				db := database.DB(t.Context())
				events, err := models.ListCanvasEvents(db, canvas.ID, intakeTriggerNodeID, 200, nil)
				require.NoError(t, err)
				require.Empty(t, events, "reset does not replay settings")
				require.NoError(t, emitIntakeEvents(db, canvas.ID, "github.issue", []map[string]any{payload}))
				events, err = models.ListCanvasEvents(db, canvas.ID, intakeTriggerNodeID, 1, nil)
				require.NoError(t, err)
				host := gitHubTestResponses(`{"permission":"none"}`, `{"permission":"write"}`)
				executeGitHubIntakeRun(t, r, canvas, &events[0], host)
				if !tc.restrictAuthors {
					require.Empty(t, host.Requests, "disabled gate does not check permissions after reset")
				}
				orders, err := models.ListWorkOrdersBySourceRunIDs(db, factory.ID, []uuid.UUID{events[0].RunID})
				require.NoError(t, err)
				require.Len(t, orders, 1)
				filtered, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
					FactoryId: factory.ID.String(), LabelNames: []string{"triage"},
				})
				require.NoError(t, err)
				require.Len(t, filtered.Orders, 1)
				assert.Equal(t, orders[events[0].RunID].ID.String(), filtered.Orders[0].Id)
			}
			if source == models.FactoryIntakeSourceLinearIssues {
				assertResetLinearIntakeScope(t, version)
			}
			if source == models.FactoryIntakeSourceSentryExceptions {
				assert.Equal(t, r.User.String(), listed.Intakes[0].GetSettings().GetDefaultOwnerId())
				create := findIntakeNode(version.Nodes, resolveIntakeGraph(source, spec).CreateNodeID)
				require.NotNil(t, create)
				assert.Equal(t, r.User.String(), create.Configuration["defaultOwnerId"])
				trigger := findIntakeNode(version.Nodes, intakeTriggerNodeID)
				require.NotNil(t, trigger)
				require.NotNil(t, trigger.IntegrationID)
				assert.Equal(t, sentryIntegrationID, *trigger.IntegrationID)
				integration, err := models.FindIntegrationInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(sentryIntegrationID))
				require.NoError(t, err)
				gate := findIntakeNode(version.Nodes, intakeSentryEventHasStackNodeID)
				require.NotNil(t, gate)
				assert.Equal(t, intakeFilterComponent, gate.ComponentName())
				assert.Equal(t, `sentryEventHasStack($["Get Sentry Event"].data?.body)`, gate.Configuration["expression"])
				for _, edge := range []models.Edge{
					{SourceID: intakeSentryEventRequestNodeID, TargetID: gate.ID, Channel: "success"},
					{SourceID: intakeSentryEventRequestNodeID, TargetID: gate.ID, Channel: "failure"},
					{SourceID: gate.ID, TargetID: create.ID, Channel: "true"},
					{SourceID: gate.ID, TargetID: intakeSentryRecommendedEventRequestNodeID, Channel: "false"},
				} {
					assert.Contains(t, spec.Edges, edge)
				}
				previous := intakeFilterNodeID
				for _, id := range []string{intakeSentryIssueRequestNodeID, intakeSentryEventRequestNodeID, intakeSentryRecommendedEventRequestNodeID} {
					request := findIntakeNode(version.Nodes, id)
					require.NotNil(t, request)
					assert.Equal(t, true, request.Configuration["redactSensitiveHeaders"])
					authorization := request.Configuration["authorization"].(map[string]any)
					assert.Equal(t, map[string]any{"name": integration.InstallationName}, authorization["integration"])
					assert.True(t, hasCanvasPath(spec.Edges, previous, request.ID))
					previous = request.ID
				}
				assert.True(t, hasCanvasPath(spec.Edges, previous, create.ID))
			}
			if tc.restrictAuthors {
				require.NotNil(t, findIntakeNode(version.Nodes, intakeAuthorPermissionNodeID))
				assert.True(t, hasCanvasPath(spec.Edges, intakeFilterNodeID, intakeAuthorPermissionNodeID))
				assert.True(t, hasCanvasPath(spec.Edges, intakeAuthorFilterNodeID, intakeCreateNodeID))
				assert.False(t, slices.ContainsFunc(spec.Edges, func(edge models.Edge) bool {
					return edge.SourceID == intakeFilterNodeID && edge.TargetID == intakeCreateNodeID
				}))
			}
		})
	}
}

func TestPRFeedbackManifestAndResetWithScopedGitHubConnection(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	vcsID := uuid.MustParse(f.factory.OnboardingConfigValue().VCSIntegrationID)
	integration, err := models.FindIntegrationInTransaction(db, f.r.Organization.ID, vcsID)
	require.NoError(t, err)
	const checkComponent = "github.setPullRequestCheckRun"
	require.True(t, integration.HasCapabilityEnabled(checkComponent))
	capabilities := integration.Capabilities
	scopedCapabilities := slices.DeleteFunc(slices.Clone(capabilities), func(capability models.CapabilityState) bool {
		return capability.Name == checkComponent
	})
	require.NoError(t, db.Model(integration).Update("capabilities", scopedCapabilities).Error)

	bundle := f.export(t)
	var manifest factoryConfigurationManifest
	require.NoError(t, goyaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
	const name = "Handle pull request feedback"
	manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, factoryConfigurationAutomation{
		ID: "handle-feedback", Name: name, Uses: "@superplane/pr-discussion",
		With: map[string]any{"pr_feedback": map[string]any{"publish_check": true}},
	})
	content, err := goyaml.Marshal(manifest)
	require.NoError(t, err)
	bundle.Files[0].Content = string(content)
	applyConfigurationBundle(t, f, bundle)
	canvas, err := models.FindCanvasByName(db, f.r.Organization.ID, &f.factory.ID, name)
	require.NoError(t, err)
	require.NoError(t, resetTestOrganization(t, f.r))
	live := resetTestLiveVersion(t, canvas)
	require.Contains(t, live.Edges, models.Edge{SourceID: prFeedbackActivityNodeID, TargetID: prFeedbackRunnerNodeID, Channel: "default"})
	require.Nil(t, findIntakeNode(live.Nodes, prFeedbackRunnerNodeID+"-check"))
	bundle = f.export(t)
	require.Contains(t, bundle.Files[0].Content, "publish_check: true")

	require.NoError(t, db.Model(integration).Update("capabilities", capabilities).Error)
	applyConfigurationBundle(t, f, bundle)
	live = resetTestLiveVersion(t, canvas)
	require.NotNil(t, findIntakeNode(live.Nodes, prFeedbackRunnerNodeID+"-check"))
	require.NoError(t, db.Model(integration).Update("capabilities", scopedCapabilities).Error)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
	applied, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.NotEmpty(t, applied.Changes)
	live = resetTestLiveVersion(t, canvas)
	require.Nil(t, findIntakeNode(live.Nodes, prFeedbackRunnerNodeID+"-check"))
	configurationUpdateCatalogAutomation(t, bundle, "handle-feedback", func(automation *factoryConfigurationAutomation) {
		automation.With["pr_feedback"] = map[string]any{"publish_check": false}
	})
	applyConfigurationBundle(t, f, bundle)
	require.NotContains(t, f.export(t).Files[0].Content, "publish_check: true")
}

func TestResetPRFeedbackPreservesEachRunnerAndGeneralSettings(t *testing.T) {
	nonDefaultModel := models.FormatHostedLLMModelKey(models.UsageProviderOpenRouter, "anthropic/claude-opus-5")
	for _, model := range []string{nonDefaultModel, ""} {
		for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
			for _, source := range []string{models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion, models.FactoryPRFeedbackHandlerSourcePullRequestChecks} {
				t.Run(model+"/"+provider+"/"+source, func(t *testing.T) {
					r, factory := resetTestFactory(t)
					repository := "acme/app"
					require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{VCSProvider: &provider, AppRepository: &repository}))
					checkNames := []string{"required-ci"}
					request := prFeedbackBuildRequest{
						Repository: "acme/app", Mention: "@review", IgnoreBots: false, AddressAllBots: true, AllowedBots: []string{},
						FixSuperPlaneReviews: provider == models.ProviderGitHub && source == models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion,
						PublishCheck:         provider == models.ProviderGitHub && source == models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion,
						CheckNames:           checkNames, MaximumAttempts: 8, VCSProvider: provider,
						Agent: &intakeAgent{Component: models.SuperPlaneRunnerComponent},
					}
					doc := buildDiscussionPRFeedbackCanvas(request)
					if source == models.FactoryPRFeedbackHandlerSourcePullRequestChecks {
						doc = buildChecksPRFeedbackCanvas(request)
					}
					canvas := support.CreateFactoryCanvas(t, r, factory.ID, source)
					expected := map[string]int{}
					evidence := map[string]bool{}
					for i := range doc.Spec.Nodes {
						node := &doc.Spec.Nodes[i]
						if isFactoryAgentHarness(node.Component) {
							node.Configuration["executionTimeoutSeconds"] = 1200 + i
							node.Configuration["machineType"] = "team-builds"
							node.Configuration["includeVisualEvidence"] = i%2 == 0
							node.Configuration["model"] = model
							expected[node.ID] = 1200 + i
							evidence[node.ID] = i%2 == 0
							for _, item := range node.Configuration["steps"].([]any) {
								step := item.(map[string]any)
								if step["type"] == "prompt" {
									step["prompt"] = "Do not set git user.email, and do not add Co-authored-by or Signed-off-by trailers."
									if source == models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion {
										step["prompt"] = "Post one pull request comment after you address all feedback.\nSummarize the changes in this comment."
									}
								}
							}
							if source == models.FactoryPRFeedbackHandlerSourcePullRequestChecks {
								original := node.ID
								node.ID = "legacy-repair"
								for j := range doc.Spec.Edges {
									if doc.Spec.Edges[j].SourceID == original {
										doc.Spec.Edges[j].SourceID = node.ID
									}
									if doc.Spec.Edges[j].TargetID == original {
										doc.Spec.Edges[j].TargetID = node.ID
									}
								}
							}
						}
					}
					resetTestPublishCanvas(t, r, canvas, doc)
					handler, err := factory.CreatePRFeedbackHandler(database.DB(t.Context()), canvas.ID, models.FactoryPRFeedbackHandlerSubjectGitHubPullRequest, source)
					require.NoError(t, err)
					require.NoError(t, handler.SetMaximumAttempts(database.DB(t.Context()), 8))
					require.NoError(t, resetTestOrganization(t, r))
					version := resetTestLiveVersion(t, canvas)
					spec := models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
					actual := prFeedbackSettingsFromGraph(resolvePRFeedbackGraph(spec), spec).withRepositoryDefaults(factory, nil)
					assert.Equal(t, request.PublishCheck, actual.PublishCheck)
					assert.Equal(t, "acme/app", actual.Repository)
					if source == models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion {
						assert.Equal(t, "@review", actual.Mention)
						assert.False(t, actual.IgnoreBots)
						assert.True(t, actual.AddressAllBots)
						assert.Equal(t, provider == models.ProviderGitHub, actual.FixSuperPlaneReviews)
						assert.Empty(t, actual.AllowedBots)
						prompt := ""
						runner := findIntakeNode(version.Nodes, prFeedbackRunnerNodeID)
						require.NotNil(t, runner)
						steps, _ := runner.Configuration["steps"].([]any)
						for _, item := range steps {
							step, _ := item.(map[string]any)
							if step["name"] == "Address PR feedback" {
								prompt, _ = step["prompt"].(string)
							}
						}
						assert.Contains(t, prompt, "Read every bot comment, including comments with no mention.")
						assert.Contains(t, prompt, "Ignore comments SuperPlane already wrote.")
					} else {
						assert.Equal(t, checkNames, actual.CheckNames)
					}
					if provider == models.ProviderGitHub {
						scoped := workspaceScopeNodeIDs(spec, provider, true)
						require.NotEmpty(t, scoped)
						for _, id := range scoped {
							node := findIntakeNode(version.Nodes, id)
							assert.True(t, prFeedbackWorkspaceScope(node.Configuration), "node %s must listen on all workspace repositories", id)
							if node.ComponentName() == prFeedbackWaitChecksComponent {
								assert.Equal(t, prFeedbackEventRepositoryExpression, node.Configuration["repository"])
							}
						}
					}
					reloaded, err := models.FindPRFeedbackHandlerByCanvasID(database.DB(t.Context()), canvas.ID)
					require.NoError(t, err)
					assert.Equal(t, 8, *reloaded.MaximumAttempts)
					for id, timeout := range expected {
						node := findIntakeNode(version.Nodes, id)
						require.NotNil(t, node)
						steps, ok := node.Configuration["steps"].([]any)
						require.True(t, ok)
						var hasGitUser, hasDCOSigning bool
						for _, item := range steps {
							step, ok := item.(map[string]any)
							require.True(t, ok)
							hasGitUser = hasGitUser || step["name"] == "Set Up Git User"
							hasDCOSigning = hasDCOSigning || step["name"] == "Set Up DCO Signing"
							if step["type"] == "prompt" {
								prompt := step["prompt"]
								if request.FixSuperPlaneReviews && id == prFeedbackReviewRunnerNodeID {
									expression := templateExpressionSource(t, prompt.(string))
									assert.Contains(t, evalRootDataExpression(t, expression, map[string]any{"superplane_review_batch": "batch"}), "review-findings")
									prompt = evalRootDataExpression(t, expression, map[string]any{})
								}
								assert.Contains(t, prompt, "Do not remove or override the automatic sign-off.")
								assert.Contains(t, prompt, "Do not bypass the Git wrapper, repository hooks, or push verification.")
								if source == models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion {
									assert.Contains(t, prompt, prFeedbackCompletionInstructions)
								}
							}
						}
						assert.True(t, hasGitUser)
						assert.True(t, hasDCOSigning)
						assert.EqualValues(t, timeout, node.Configuration["executionTimeoutSeconds"])
						assert.Equal(t, "team-builds", node.Configuration["machineType"])
						assert.Equal(t, evidence[id], node.Configuration["includeVisualEvidence"])
						assert.Equal(t, model, node.Configuration["model"])
					}
				})
			}
		}
	}
}

func TestResetPreservesRunnerProviderAndCredentials(t *testing.T) {
	cases := []struct{ component, app, model, llmProvider string }{
		{component: "runnerClaudeCode", app: "claude", model: "claude-sonnet-4-6"},
		{component: "runnerCodex", app: "openai", model: "gpt-5"},
		{component: "runnerOpenRouter", app: "openrouter", model: "anthropic/claude-sonnet-4-6"},
		{component: "runnerOpenRouter", app: models.CustomLLMAppName, model: "local-model", llmProvider: models.UsageProviderCustom},
	}
	for _, tc := range cases {
		t.Run(tc.app, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, tc.app, "selected-agent", nil)
			require.NoError(t, err)
			credentials := map[string]any{"source": "integration", "integration": map[string]any{"name": integration.InstallationName}}
			canvas := resetTestTemplate(t, r, factory, "line-implementation", models.ProviderGitHub, func(doc *yaml.Canvas) {
				agent := findYAMLNode(t, doc, implementationAgentNodeID)
				agent.Component = tc.component
				agent.Configuration["credentials"] = credentials
				agent.Configuration["model"] = tc.model
				if tc.llmProvider != "" {
					agent.Configuration["llmProvider"] = tc.llmProvider
				}
			})
			enableInstanceSuperPlaneDefault(t)
			require.NoError(t, resetTestOrganization(t, r))
			node := findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, implementationAgentNodeID)
			require.NotNil(t, node)
			assert.Equal(t, tc.component, node.ComponentName())
			assert.Equal(t, tc.model, node.Configuration["model"])
			assert.Equal(t, credentials, node.Configuration["credentials"])
			if tc.llmProvider != "" {
				assert.Equal(t, tc.llmProvider, node.Configuration["llmProvider"])
			}
			// An older saved option can become invalid under the current runner.
			version := resetTestLiveVersion(t, canvas)
			findIntakeNode(version.Nodes, implementationAgentNodeID).Configuration["thinkingLevel"] = "obsolete"
			require.NoError(t, database.DB(t.Context()).Model(version).Update("nodes", datatypes.NewJSONSlice(version.Nodes)).Error)
			err = resetTestOrganization(t, r)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "thinkingLevel")
			assert.Equal(t, version.ID, resetTestLiveVersion(t, canvas).ID)

		})
	}
}

func TestResetPlannerKeepsSettingsWhenGeneratedIDsChange(t *testing.T) {
	for _, tc := range []struct {
		name         string
		instructions string
	}{
		{name: "instructions", instructions: "Include rollout risks. Keep {{ example }} literal."},
		{name: "cleared instructions", instructions: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			doc := buildBacklogCanvas(backlogCanvasRequest{Agent: &intakeAgent{Component: models.SuperPlaneRunnerComponent}})
			agent := findYAMLNode(t, doc, backlogRefinementNodeID)
			agent.ID = "legacy-refiner"
			agent.Configuration["additionalInstructions"] = tc.instructions
			agent.Configuration["steps"].([]any)[0].(map[string]any)["prompt"] = "Retired planning prompt"
			max := 7
			agent.Concurrency = &yaml.ConcurrencySpec{Max: &max, Key: "planning-team"}
			model := models.FormatHostedLLMModelKey(models.UsageProviderOpenRouter, "anthropic/claude-sonnet-4-6")
			agent.Configuration["model"] = model
			agent.Configuration["thinkingLevel"] = "low"
			agent.Configuration["executionTimeoutSeconds"] = 1250
			agent.Configuration["machineType"] = "team-builds"
			agent.Configuration["disabledAgentResourceIds"] = []any{"skill-to-disable"}
			for i := range doc.Spec.Edges {
				if doc.Spec.Edges[i].SourceID == backlogRefinementNodeID {
					doc.Spec.Edges[i].SourceID = agent.ID
				}
				if doc.Spec.Edges[i].TargetID == backlogRefinementNodeID {
					doc.Spec.Edges[i].TargetID = agent.ID
				}
			}
			canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Planner")
			resetTestPublishCanvas(t, r, canvas, doc)
			require.NoError(t, resetTestOrganization(t, r))
			current := findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, backlogRefinementNodeID)
			require.NotNil(t, current)
			assert.Equal(t, tc.instructions, current.Configuration["additionalInstructions"])
			assert.NotContains(t, liveCanvasJSON(t, canvas), "Retired planning prompt")
			assert.Equal(t, model, current.Configuration["model"])
			assert.Equal(t, "low", current.Configuration["thinkingLevel"])
			require.NotNil(t, current.Concurrency)
			assert.Equal(t, max, current.Concurrency.EffectiveMax())
			assert.Equal(t, "planning-team", current.Concurrency.Key)
			assert.EqualValues(t, 1250, current.Configuration["executionTimeoutSeconds"])
			assert.Equal(t, "team-builds", current.Configuration["machineType"])
			assert.Equal(t, []any{"skill-to-disable"}, current.Configuration["disabledAgentResourceIds"])
		})
	}
}

func TestResetSupportsLegacyHostedRunnerSettings(t *testing.T) {
	r, factory := resetTestFactory(t)
	canvas := resetTestTemplate(t, r, factory, "line-implementation", models.ProviderGitHub, func(*yaml.Canvas) {})
	version := resetTestLiveVersion(t, canvas)
	agent := findIntakeNode(version.Nodes, implementationAgentNodeID)
	agent.Ref.Component.Name = "runnerCodex"
	agent.Configuration["credentials"] = map[string]any{"source": "hosted"}
	agent.Configuration["model"] = "gpt-5"
	agent.Configuration["executionTimeoutSeconds"] = 1500
	require.NoError(t, database.DB(t.Context()).Model(version).Update("nodes", datatypes.NewJSONSlice(version.Nodes)).Error)
	require.NoError(t, resetTestOrganization(t, r))
	current := findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, implementationAgentNodeID)
	assert.Equal(t, models.SuperPlaneRunnerComponent, current.ComponentName())
	assert.Equal(t, models.FormatSelectableLLMModelKey(models.UsageFundingSourceHosted, models.UsageProviderOpenAI, "gpt-5"), current.Configuration["model"])
	assert.EqualValues(t, 1500, current.Configuration["executionTimeoutSeconds"])
	assert.NotContains(t, current.Configuration, "credentials")
}

func TestResetUsesTemplateDefaultsForMissingSettings(t *testing.T) {
	r, factory := resetTestFactory(t)
	canvas := resetTestTemplate(t, r, factory, "line-implementation", models.ProviderGitHub, func(doc *yaml.Canvas) {
		agent := findYAMLNode(t, doc, implementationAgentNodeID)
		delete(agent.Configuration, "executionTimeoutSeconds")
		agent.Concurrency = nil
		delete(factoryEnvironmentEntry(agent.Configuration, factoryDraftPullRequestsEnv), "value")
	})
	require.NoError(t, resetTestOrganization(t, r))
	version := resetTestLiveVersion(t, canvas)
	agent := findIntakeNode(version.Nodes, implementationAgentNodeID)
	require.NotNil(t, agent)
	assert.EqualValues(t, 3600, agent.Configuration["executionTimeoutSeconds"])
	require.NotNil(t, agent.Concurrency)
	assert.Equal(t, 5, agent.Concurrency.EffectiveMax())
	assert.False(t, resetTestDraftPullRequests(t, version.Nodes))
}

func TestResetMigratesLegacyImplementationTemplates(t *testing.T) {
	// Only the saved settings and retired pull request node matter to reset.
	const legacyImplementation = `apiVersion: v1
kind: Canvas
metadata:
  name: Implement
spec:
  edges:
    - sourceId: onrun-implement
      targetId: implementation-agent-no-issue
      channel: default
    - sourceId: implementation-agent-no-issue
      targetId: create-pr
      channel: passed
  nodes:
    - id: onrun-implement
      name: Start Implementation
      type: TYPE_TRIGGER
      component: onRun
      configuration: {}
    - id: implementation-agent-no-issue
      name: Implement From Task Description
      type: TYPE_ACTION
      component: runnerSuperPlane
      configuration:
        model: claude-opus-5-5
        machineType: e1-large-amd64
        steps:
          - name: Implementation
            type: prompt
            prompt: Retired implementation prompt
    - id: create-pr
      name: Create Pull Request
      type: TYPE_ACTION
      component: github.createPullRequest
      configuration:
        repository: "{{ task().repository }}"
        base: "{{ task().default_branch }}"
        head: task-branch
        title: Implement task
        draft: true
`
	for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
		t.Run(provider, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Implement")
			doc, err := yaml.CanvasFromYAML([]byte(legacyImplementation))
			require.NoError(t, err)
			findYAMLNode(t, doc, "onrun-implement").Metadata = models.FactoryAppTemplateMetadataFor(lineImplementationTemplateID, 1, provider)
			findYAMLNode(t, doc, "create-pr").Component = provider + ".createPullRequest"
			agent := findYAMLNode(t, doc, implementationAgentNodeID)
			rewriteFactoryAgent(agent, &factoryTemplateAgent{component: models.SuperPlaneRunnerComponent, credentialSource: "hosted"})
			agent.Configuration["additionalInstructions"] = "Keep public APIs compatible."
			agent.Configuration["thinkingLevel"] = "low"
			setResetTestDraftPullRequests(t, doc, true)
			resetTestPublishCanvas(t, r, canvas, doc)
			hasPullRequestNode := func(nodes []models.Node) bool {
				return slices.ContainsFunc(nodes, func(node models.Node) bool { return isFactoryPullRequestComponent(node.ComponentName()) })
			}

			require.NoError(t, resetTestOrganization(t, r))
			current := resetTestLiveVersion(t, canvas)
			assert.False(t, hasPullRequestNode(current.Nodes), "multi-repo agents open their own pull requests")
			assert.True(t, resetTestDraftPullRequests(t, current.Nodes))
			publishedAgent := findIntakeNode(current.Nodes, implementationAgentNodeID)
			assert.Equal(t, "Keep public APIs compatible.", publishedAgent.Configuration["additionalInstructions"])
			assert.Equal(t, "low", publishedAgent.Configuration["thinkingLevel"])
			assert.NotContains(t, liveCanvasJSON(t, canvas), "Retired implementation prompt")
		})
	}
}

func TestResetMergeConfidencePreservesDisabledChecks(t *testing.T) {
	for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
		t.Run(provider, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			canvas := resetTestTemplate(t, r, factory, "risk-score", provider, func(doc *yaml.Canvas) {
				findYAMLNode(t, doc, "assess-risk").Configuration["steps"] = []any{
					map[string]any{
						"name": "Review", "type": "prompt",
						"prompt": "Enabled checks: none.\nDo not call the report_merge_check tool.\nRetired system instruction",
					},
				}
			})
			require.NoError(t, resetTestOrganization(t, r))
			node := findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, "assess-risk")
			require.NotNil(t, node)
			var steps []runner.AgentStep
			decoder, err := runner.NewSpecDecoder(&steps)
			require.NoError(t, err)
			require.NoError(t, decoder.Decode(node.Configuration["steps"]))
			require.NotEmpty(t, steps)
			checks, _ := mergeconfidence.MergeConfidenceChecksFromSteps(steps)
			assert.Empty(t, checks)
			assert.NotContains(t, liveCanvasJSON(t, canvas), "Retired system instruction")
		})
	}
}

// assertResetLinearIntakeScope checks that a reset keeps the saved Linear team,
// project filter, and "no project" choice in the published trigger and filter.
func assertResetLinearIntakeScope(t *testing.T, version *models.CanvasVersion) {
	t.Helper()

	trigger := findIntakeNode(version.Nodes, intakeTriggerNodeID)
	require.NotNil(t, trigger)
	assert.Equal(t, "team-one", trigger.Configuration["team"])
	assert.Equal(t, []any{}, trigger.Configuration["projects"])
	assert.Equal(t, []any{"project-one"}, trigger.Configuration["intakeProjects"])
	assert.Equal(t, false, trigger.Configuration["includeIssuesWithoutProject"])

	filter := findIntakeNode(version.Nodes, intakeFilterNodeID)
	require.NotNil(t, filter)
	expression, _ := filter.Configuration["expression"].(string)
	inProject := linearIntakeEvent("create", map[string]any{"projectId": "project-one"}, nil)
	withoutProject := linearIntakeEvent("create", nil, nil)
	assert.True(t, evalLinearIntakeFilter(t, expression, inProject))
	assert.False(t, evalLinearIntakeFilter(t, expression, withoutProject))
}

func TestResetSubscriptionAgentsKeepSubscriptionWhenHostedModelsExist(t *testing.T) {
	r, factory := resetTestFactory(t)
	db := database.DB(t.Context())
	enableHostedSuperPlaneAgent(t, db)
	otherOwner := support.CreateUser(t, r, r.Organization.ID)
	otherConnection, err := models.CreateCodexConnection(db, r.Organization.ID, otherOwner.ID, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(otherConnection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("other-bundle")}).Error)
	scheduled := resetTestTemplate(t, r, factory, scheduledIntakeTemplateID, models.ProviderGitHub, func(doc *yaml.Canvas) {
		findYAMLNode(t, doc, "create-task").Configuration["defaultOwnerId"] = otherOwner.ID.String()
	})
	planner := support.CreateFactoryCanvas(t, r, factory.ID, "Planner")
	resetTestPublishCanvas(t, r, planner, buildBacklogCanvas(backlogCanvasRequest{Agent: &intakeAgent{Component: models.SuperPlaneRunnerComponent}}))
	repository := "acme/app"
	subscription := true
	defaultOwnerID := r.User.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription, CodexDefaultOwnerID: &defaultOwnerID, AppRepository: &repository}))
	connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "native-allowed"}, {Model: "native-excluded"}}, time.Now()))
	mode := models.FactoryCodexAssignmentModeRoundRobin
	members := []string{otherOwner.ID.String(), r.User.String()}
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexAssignmentMode: &mode, CodexAssignmentMemberIDs: &members}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := factory.NextSubscriptionAssignee(tx, false)
		return err
	}))
	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceSubscription, datatypes.JSONSlice[string]{"native-allowed"}, &inherit)
	require.NoError(t, err)
	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceHosted, nil, &inherit)
	require.NoError(t, err)
	require.NoError(t, resetTestOrganization(t, r))
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	policy, err := ListFactoryLLMModels(ctx, r.Organization.ID.String(), &pb.ListFactoryLLMModelsRequest{FactoryId: factory.ID.String(), Provider: models.UsageProviderOpenAI, FundingSource: models.UsageFundingSourceSubscription})
	require.NoError(t, err)
	assert.False(t, policy.InheritParent)
	assert.Equal(t, []string{"native-allowed"}, codexLineModelIDs(policy.Selected))
	hostedPolicy, err := ListFactoryLLMModels(ctx, r.Organization.ID.String(), &pb.ListFactoryLLMModelsRequest{FactoryId: factory.ID.String(), Provider: models.UsageProviderOpenAI, FundingSource: models.UsageFundingSourceHosted})
	require.NoError(t, err)
	assert.False(t, hostedPolicy.InheritParent)
	assert.Empty(t, hostedPolicy.Selected)
	for _, canvas := range []*models.Canvas{scheduled, planner} {
		for _, node := range resetTestLiveVersion(t, canvas).Nodes {
			if !isFactoryAgentHarness(node.ComponentName()) {
				continue
			}
			assert.Equal(t, "runnerCodex", node.ComponentName())
			assert.Equal(t, map[string]any{"source": "subscription"}, node.Configuration["credentials"])
		}
	}
	assert.Equal(t, otherOwner.ID.String(), findIntakeNode(resetTestLiveVersion(t, scheduled).Nodes, "create-task").Configuration["defaultOwnerId"])
	reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.Equal(t, defaultOwnerID, reloaded.OnboardingConfigValue().CodexDefaultOwnerID)
	assert.Equal(t, mode, reloaded.OnboardingConfigValue().CodexAssignmentMode)
	assert.Equal(t, members, reloaded.OnboardingConfigValue().CodexAssignmentMemberIDs)
	rotation, err := models.FindFactoryAssignmentRotation(db, factory.ID, models.AssignmentPurposeCodexSubscription)
	require.NoError(t, err)
	assert.EqualValues(t, 1, rotation.Cursor)
}

func TestResetRestoresCompatibleSubscriptionThinkingLevels(t *testing.T) {
	for _, tc := range []struct{ saved, want string }{
		{saved: "minimal", want: ""},
		{saved: "high", want: "high"},
	} {
		t.Run(tc.saved, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			db := database.DB(t.Context())
			planner := support.CreateFactoryCanvas(t, r, factory.ID, "Planner")
			doc := buildBacklogCanvas(backlogCanvasRequest{Agent: &intakeAgent{Component: "runnerCodex"}})
			findYAMLNode(t, doc, backlogRefinementNodeID).Configuration["thinkingLevel"] = tc.saved
			resetTestPublishCanvas(t, r, planner, doc)

			enabled, provider := true, string(models.SubscriptionProviderClaude)
			owner, repository := r.User.String(), "acme/app"
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
				CodexSubscription: &enabled, MemberSubscriptionProvider: &provider, CodexDefaultOwnerID: &owner, AppRepository: &repository,
			}))
			connectClaudeForTest(t, db, r.Organization.ID, r.User)

			require.NoError(t, resetTestOrganization(t, r))
			node := findIntakeNode(resetTestLiveVersion(t, planner).Nodes, backlogRefinementNodeID)
			require.NotNil(t, node)
			assert.Equal(t, "runnerClaudeCode", node.ComponentName())
			assert.Equal(t, tc.want, configString(node.Configuration, "thinkingLevel"))
		})
	}
}

func TestCursorResetKeepsSavedModelInstructionsAndOwner(t *testing.T) {
	r, factory := resetTestFactory(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	repository := "acme/app"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &repository}))
	connectCursorForTest(t, db, r.Organization.ID, r.User, cursor.Model{ID: "custom-model", Default: true, Variants: []cursor.Variant{{Name: "High", Params: []cursor.Parameter{{ID: "effort", Value: "high"}}}}})
	canvas := resetTestTemplate(t, r, factory, lineImplementationTemplateID, models.ProviderGitHub, func(doc *yaml.Canvas) {
		agent := findYAMLNode(t, doc, implementationAgentNodeID)
		agent.Configuration[models.AutomationRequestedModelKey] = "custom-model"
		agent.Configuration["additionalInstructions"] = "Run the integration tests."
		agent.Configuration["thinkingLevel"] = "high"
	})
	_, _, err := SwitchFactoryModelSourceInTransaction(onboardingContext(r), r.Registry, r.Organization.ID.String(), factory.ID.String(), "cursor-subscription", "", "", "", r.User.String())
	require.NoError(t, err)
	intake := resetTestTemplate(t, r, factory, scheduledIntakeTemplateID, models.ProviderGitHub, func(doc *yaml.Canvas) {
		agent := findYAMLNode(t, doc, "scheduled-agent")
		agent.Component = models.CursorRunnerComponent
		agent.Configuration["credentials"] = map[string]any{"source": "subscription"}
		agent.Configuration[models.AutomationRequestedModelKey] = "custom-model"
		agent.Configuration["model"] = "custom-model"
		agent.Configuration["cursorVariant"] = "effort=high"
		delete(agent.Configuration, "thinkingLevel")
		findYAMLNode(t, doc, "create-task").Configuration["defaultOwnerId"] = r.User.String()
	})
	other := support.CreateUser(t, r, r.Organization.ID)
	members := []string{other.ID.String(), r.User.String()}
	_, err = UpdateFactoryOnboarding(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryOnboardingRequest{
		Id: factory.ID.String(), CodexAssignmentMode: proto.String(models.FactoryCodexAssignmentModeRoundRobin),
		CodexAssignmentMemberIds: members,
	})
	require.NoError(t, err)
	require.NoError(t, resetTestOrganization(t, r))
	reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.True(t, reloaded.UsesSubscriptionRoundRobin())
	require.Equal(t, members, reloaded.OnboardingConfigValue().CodexAssignmentMemberIDs)
	savedIntake := resetTestLiveVersion(t, intake)
	require.Equal(t, "effort=high", findIntakeNode(savedIntake.Nodes, "scheduled-agent").Configuration["cursorVariant"])
	require.Equal(t, r.User.String(), findIntakeNode(savedIntake.Nodes, "create-task").Configuration["defaultOwnerId"])
	node := findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, implementationAgentNodeID)
	require.NotNil(t, node)
	require.Equal(t, models.CursorRunnerComponent, node.ComponentName())
	require.Equal(t, "custom-model", node.Configuration[models.AutomationRequestedModelKey])
	require.Equal(t, "Run the integration tests.", node.Configuration["additionalInstructions"])
	require.Empty(t, node.Configuration["thinkingLevel"])

	// The same model ID on a different account can lack the saved option.
	connectCursorForTest(t, db, r.Organization.ID, other.ID, cursor.Model{ID: "custom-model", Default: true})
	_, _, err = SwitchFactoryModelSourceInTransaction(onboardingContext(r), r.Registry, r.Organization.ID.String(), factory.ID.String(), "cursor-subscription", "", "", "", other.ID.String())
	require.ErrorContains(t, err, "variant")
	require.Equal(t, savedIntake.ID, resetTestLiveVersion(t, intake).ID)
	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.Equal(t, r.User.String(), saved.OnboardingConfigValue().CodexDefaultOwnerID)
}

func TestResetPreservesClaudeSubscriptionModelAndEffort(t *testing.T) {
	r, factory := resetTestFactory(t)
	support.SetHostedDefaultModel(t, "sonnet")
	db := database.DB(t.Context())
	enabled, provider := true, string(models.SubscriptionProviderClaude)
	owner, repository := r.User.String(), "acme/app"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: &enabled, MemberSubscriptionProvider: &provider, CodexDefaultOwnerID: &owner, AppRepository: &repository,
	}))
	connectClaudeForTest(t, db, r.Organization.ID, r.User)
	cases := []struct {
		template string
		node     string
		effort   string
		canvas   *models.Canvas
	}{
		{template: lineImplementationTemplateID, node: implementationAgentNodeID, effort: "max"},
		{template: scheduledIntakeTemplateID, node: "scheduled-agent", effort: "xhigh"},
	}
	for i := range cases {
		tc := &cases[i]
		tc.canvas = resetTestTemplate(t, r, factory, tc.template, models.ProviderGitHub, func(doc *yaml.Canvas) {
			agent := findYAMLNode(t, doc, tc.node)
			agent.Component = "runnerClaudeCode"
			agent.Configuration["credentials"] = map[string]any{"source": "subscription"}
			agent.Configuration[models.AutomationRequestedModelKey] = "opus"
			agent.Configuration["thinkingLevel"] = tc.effort
			if tc.template == scheduledIntakeTemplateID {
				findYAMLNode(t, doc, "create-task").Configuration["defaultOwnerId"] = owner
			}
		})
	}
	require.NoError(t, resetTestOrganization(t, r))
	for _, tc := range cases {
		t.Run(tc.template, func(t *testing.T) {
			node := findIntakeNode(resetTestLiveVersion(t, tc.canvas).Nodes, tc.node)
			require.NotNil(t, node)
			assert.Equal(t, "runnerClaudeCode", node.ComponentName())
			assert.Equal(t, map[string]any{"source": "subscription"}, node.Configuration["credentials"])
			assert.Equal(t, "opus", node.Configuration[models.AutomationRequestedModelKey])
			assert.Equal(t, tc.effort, node.Configuration["thinkingLevel"])
		})
	}
}

func TestInstallationResetPreservesMergeConfidencePublishing(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	var saved []*models.Canvas
	for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
		factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		canvas := resetTestTemplate(t, r, factory, "risk-score", provider, func(doc *yaml.Canvas) {
			findYAMLNode(t, doc, "publish-merge-confidence").Configuration["enabled"] = false
		})
		saved = append(saved, canvas)
	}
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	result, err := resetBuiltInAutomationForOrganizations(ctx, []models.Organization{*r.Organization}, "risk-score", testIntakeDependencies(r))
	require.NoError(t, err)
	require.Empty(t, result.Failed)
	assert.Equal(t, 2, result.Reset)
	for _, canvas := range saved {
		version := resetTestLiveVersion(t, canvas)
		assert.Equal(t, false, findIntakeNode(version.Nodes, "publish-merge-confidence").Configuration["enabled"])
		source := "publish-merge-confidence"
		if findIntakeNode(version.Nodes, "comment-merge-confidence") != nil {
			source = "comment-merge-confidence"
		}
		assert.Contains(t, version.Edges, models.Edge{SourceID: source, TargetID: "complete-merge-confidence", Channel: "default"})
		assert.Contains(t, version.Edges, models.Edge{SourceID: "complete-merge-confidence", TargetID: "broadcast-merge-confidence", Channel: "default"})
		assert.Equal(t, "filter", findIntakeNode(version.Nodes, "complete-merge-confidence").ComponentName())
		assert.Equal(t, "broadcastMessage", findIntakeNode(version.Nodes, "broadcast-merge-confidence").ComponentName())
		factory, err := models.FindFactory(db, canvas.OrganizationID, *canvas.FactoryID)
		require.NoError(t, err)
		// The user-facing restore-defaults path supplies no saved settings.
		restored, err := materializeNonIntakeFactoryAppDefaults(db, factory, canvas, version, nil)
		require.NoError(t, err)
		doc, err := yaml.CanvasFromYAML([]byte(restored.canvasYAML))
		require.NoError(t, err)
		assert.Equal(t, true, findYAMLNode(t, doc, "publish-merge-confidence").Configuration["enabled"])
	}
}

func TestInstallationResetMergeConfidenceSetupCommands(t *testing.T) {
	for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
		t.Run(provider, func(t *testing.T) {
			for _, tc := range []struct {
				name     string
				saved    any
				expected bool
			}{
				{name: "legacy installation", expected: true},
				{name: "skip setup", saved: true, expected: true},
				{name: "run setup", saved: false, expected: false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					r, factory := resetTestFactory(t)
					canvas := resetTestTemplate(t, r, factory, "risk-score", provider, func(doc *yaml.Canvas) {
						config := findYAMLNode(t, doc, "assess-risk").Configuration
						delete(config, "skipSetupCommands")
						if tc.saved != nil {
							config["skipSetupCommands"] = tc.saved
						}
					})
					version := resetTestLiveVersion(t, canvas)
					agent := findIntakeNode(version.Nodes, "assess-risk")
					require.NotNil(t, agent)
					saved, present := agent.Configuration["skipSetupCommands"]
					require.Equal(t, tc.saved != nil, present)
					require.Equal(t, tc.saved, saved)

					ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
					result, err := resetBuiltInAutomationForOrganizations(ctx, []models.Organization{*r.Organization}, "risk-score", testIntakeDependencies(r))
					require.NoError(t, err)
					require.Empty(t, result.Failed)
					require.Equal(t, 1, result.Reset)
					version = resetTestLiveVersion(t, canvas)
					agent = findIntakeNode(version.Nodes, "assess-risk")
					require.NotNil(t, agent)
					require.Equal(t, tc.expected, agent.Configuration["skipSetupCommands"])

					if tc.saved != false {
						return
					}
					// The user-facing restore-defaults path supplies no saved settings.
					restored, err := materializeNonIntakeFactoryAppDefaults(database.DB(t.Context()), factory, canvas, version, nil)
					require.NoError(t, err)
					doc, err := yaml.CanvasFromYAML([]byte(restored.canvasYAML))
					require.NoError(t, err)
					require.Equal(t, true, findYAMLNode(t, doc, "assess-risk").Configuration["skipSetupCommands"])
				})
			}
		})
	}
}

func TestResetMergeConfidencePreservesPublicationDestinations(t *testing.T) {
	for name, settings := range map[string]reviewFindingsSettings{"off": {}, "off with comment": {comment: true}, "comment": {publish: true, comment: true}} {
		t.Run(name, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			canvas := resetTestTemplate(t, r, factory, "risk-score", models.ProviderGitHub, func(doc *yaml.Canvas) {
				config := findYAMLNode(t, doc, "assess-risk").Configuration
				config["publishPRCheck"] = settings.publish
				config["publishResults"], config["resultsBody"], config["resultsComment"] = settings.publish, false, settings.comment
				config["resultsBodyActivationGeneration"], config["resultsCommentActivationGeneration"] = 3, 4
			})
			// Seed an already enabled check, as saved before permission validation existed.
			saved := resetTestLiveVersion(t, canvas)
			start := findIntakeNode(saved.Nodes, "start-assessment-check")
			start.Configuration["enabled"] = settings.publish
			db := database.DB(t.Context())
			require.NoError(t, db.Model(saved).Update("nodes", datatypes.NewJSONSlice(saved.Nodes)).Error)
			require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ? AND node_id = ?", canvas.ID, start.ID).Update("configuration", datatypes.NewJSONType(start.Configuration)).Error)
			_, err := ResetOrganizationBuiltInAutomations(context.Background(), r.Organization.ID, testIntakeDependencies(r))
			require.NoError(t, err)
			version := resetTestLiveVersion(t, canvas)
			agent := findIntakeNode(version.Nodes, "assess-risk").Configuration
			assert.Equal(t, settings.publish, agent["publishPRCheck"])
			assert.Equal(t, settings.publish, agent["publishResults"])
			assert.Equal(t, false, agent["resultsBody"])
			assert.Equal(t, settings.comment, agent["resultsComment"])
			assert.Equal(t, settings.publish, findIntakeNode(version.Nodes, "start-assessment-check").Configuration["enabled"])
			assert.Equal(t, false, findIntakeNode(version.Nodes, "publish-merge-confidence").Configuration["enabled"])
			comment := findIntakeNode(version.Nodes, "comment-merge-confidence").Configuration
			assert.Equal(t, settings.publish && settings.comment, comment["enabled"])
			assert.EqualValues(t, 4, comment["activationGeneration"])
		})
	}
}
