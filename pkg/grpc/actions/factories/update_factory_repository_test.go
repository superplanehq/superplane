package factories

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases/changesets"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestReconcileFactoryRepositoryPublishesManagedRunnerCredentials(t *testing.T) {
	for _, testCase := range []struct {
		templateID           string
		provider             string
		runnerID             string
		repositoryExpression string
		pinnedBinding        bool
	}{
		{"line-implementation", models.ProviderBitbucket, implementationAgentNodeID, orderRepositoryExpression, false},
		{"risk-score", models.ProviderGitHub, "assess-risk", "new-workspace/api", false},
		{"visual-evidence", models.ProviderGitHub, "capture-visual-evidence", "new-workspace/api", false},
		{"risk-score", models.ProviderGitHub, "assess-risk", "old-workspace/api", true},
	} {
		t.Run(testCase.templateID, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			previousID := createReadyOnboardingIntegration(t, r.Organization.ID, testCase.provider)
			selectedID := createReadyOnboardingIntegration(t, r.Organization.ID, testCase.provider)
			previousName := integrationName(t, r.Organization.ID, previousID)
			selectedName := integrationName(t, r.Organization.ID, selectedID)
			unrelatedID := createReadyOnboardingIntegration(t, r.Organization.ID, testCase.provider)
			unrelatedName := integrationName(t, r.Organization.ID, unrelatedID)
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			provider, repository, branch := testCase.provider, "new-workspace/api", "main"
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
				VCSProvider: &provider, VCSIntegrationID: &selectedID,
				AppRepository: &repository, BacklogRepository: &repository, DefaultBranch: &branch,
			}))
			canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Implement")
			if testCase.pinnedBinding {
				line, err := factory.CreateLine(db, "Delivery", nil)
				require.NoError(t, err)
				owner := models.FactoryConfigurationAutomation{
					OrganizationID: r.Organization.ID, FactoryID: factory.ID, LineID: line.ID,
					StageKey: "verify", ManifestID: "risk", CanvasID: canvas.ID,
					Binding: datatypes.JSONMap{"resource_id": "old-workspace/api", "integration_id": previousID},
				}
				require.NoError(t, owner.Save(db))
			}
			nodes := []models.Node{
				{
					ID: "find-pr", Name: "Find Pull Request", Type: models.NodeTypeComponent,
					Ref:           models.NodeRef{Component: &models.ComponentRef{Name: testCase.provider + ".findPullRequest"}},
					IntegrationID: &previousID,
					Configuration: map[string]any{"repository": "old-workspace/api", "head": "task-branch"},
					Metadata:      models.FactoryAppTemplateMetadataFor(testCase.templateID, 1, testCase.provider),
				},
				{
					ID: testCase.runnerID, Name: "Implement", Type: models.NodeTypeComponent,
					Ref: models.NodeRef{Component: &models.ComponentRef{Name: "runnerBash"}},
					Configuration: map[string]any{
						"machineType": "e1-large-amd64",
						"script":      "echo " + previousName,
						"environmentFrom": []any{
							map[string]any{"source": "integration", "integration": map[string]any{"name": previousName}},
							map[string]any{"source": "integration", "integration": map[string]any{"name": unrelatedName}},
						},
					},
				},
				{
					ID: "custom-runner", Name: "Clone another repository", Type: models.NodeTypeComponent,
					Ref: models.NodeRef{Component: &models.ComponentRef{Name: "runnerBash"}},
					Configuration: map[string]any{
						"machineType": "e1-large-amd64",
						"script":      "git clone https://" + testCase.provider + ".org/other-workspace/tools.git",
						"environmentFrom": []any{
							map[string]any{"source": "integration", "integration": map[string]any{"name": previousName}},
						},
					},
				},
			}
			deps := IntakeDependencies{Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000"}
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				return canvases.PublishGeneratedCanvasNodes(t.Context(), tx, canvas, r.User, "Install implementation", nodes, nil,
					changesets.CanvasPublisherOptions{
						Registry: r.Registry, OrgID: r.Organization.ID, Encryptor: r.Encryptor,
						AuthService: r.AuthService, WebhookBaseURL: deps.WebhookBaseURL,
					})
			}))
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				return reconcileFactoryRepository(t.Context(), tx, deps, factory, r.User,
					previousID, selectedID, "old-workspace/api", "old-workspace/api", branch, repository, true)
			}))
			reloaded, err := models.FindCanvasInTransaction(db, r.Organization.ID, canvas.ID)
			require.NoError(t, err)
			version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, reloaded)
			require.NoError(t, err)
			require.Len(t, version.Nodes, 3)
			findPR := findIntakeNode(version.Nodes, "find-pr")
			managedRunner := findIntakeNode(version.Nodes, testCase.runnerID)
			custom := findIntakeNode(version.Nodes, "custom-runner")
			require.NotNil(t, findPR)
			require.NotNil(t, managedRunner)
			require.NotNil(t, custom)
			expectedIntegrationID, expectedIntegrationName := selectedID, selectedName
			if testCase.pinnedBinding {
				expectedIntegrationID, expectedIntegrationName = previousID, previousName
			}
			assert.Equal(t, expectedIntegrationID, *findPR.IntegrationID)
			assert.Equal(t, testCase.repositoryExpression, findPR.Configuration["repository"])
			assert.Equal(t, []any{
				map[string]any{"source": "integration", "integration": map[string]any{"name": expectedIntegrationName}},
				map[string]any{"source": "integration", "integration": map[string]any{"name": unrelatedName}},
			}, managedRunner.Configuration["environmentFrom"])
			assert.Equal(t, "echo "+previousName, managedRunner.Configuration["script"])
			assert.Equal(t, nodes[2].Configuration, custom.Configuration)
		})
	}
}

func TestReconcileFactoryRepositoryMovesFeedbackChecks(t *testing.T) {
	for _, scenario := range []string{"inherited", "pinned", "without check capability"} {
		t.Run(scenario, func(t *testing.T) {
			f := newConfigurationFixture(t)
			db := database.DB(t.Context())
			previous := f.factory.OnboardingConfigValue()
			bundle := f.export(t)
			const name = "Handle pull request feedback"
			editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
				manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, factoryConfigurationAutomation{
					ID: "handle-feedback", Name: name, Uses: "@superplane/pr-discussion",
					With: map[string]any{"pr_feedback": map[string]any{"publish_check": true}},
				})
			})
			applyConfigurationBundle(t, f, bundle)
			canvas := configurationCanvasByName(t, f, name)
			before := resetTestLiveVersion(t, canvas)
			if scenario == "pinned" {
				owner := configurationMapping(t, canvas)
				owner.Binding = datatypes.JSONMap{"integration_id": previous.VCSIntegrationID, "resource_id": previous.AppRepository}
				require.NoError(t, owner.Save(db))
			}
			connection := createReadyOnboardingIntegration(t, f.factory.OrganizationID, models.ProviderGitHub)
			if scenario == "without check capability" {
				old, err := models.FindIntegrationInTransaction(db, f.factory.OrganizationID, uuid.MustParse(previous.VCSIntegrationID))
				require.NoError(t, err)
				capabilities := slices.DeleteFunc(slices.Clone(old.Capabilities), func(capability models.CapabilityState) bool {
					return capability.Name == prFeedbackCheckComponent
				})
				require.NotEmpty(t, capabilities)
				require.NoError(t, db.Model(&models.Integration{ID: uuid.MustParse(connection)}).Update("capabilities", capabilities).Error)
			}
			repository := "new-org/new-repo"
			require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &connection, AppRepository: &repository}))
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				return reconcileFactoryRepository(f.ctx, tx, testIntakeDependencies(f.r), f.factory, f.r.User,
					previous.VCSIntegrationID, connection, previous.AppRepository, previous.BacklogRepository, previous.DefaultBranch, repository, false)
			}))
			live := resetTestLiveVersion(t, canvas)
			wantConnection := connection
			if scenario == "pinned" {
				wantConnection = previous.VCSIntegrationID
			}
			for _, flow := range []struct{ activity, runner string }{
				{prFeedbackActivityNodeID, prFeedbackRunnerNodeID},
				{prFeedbackReviewActivityNodeID, prFeedbackReviewRunnerNodeID},
				{prFeedbackReplyActivityNodeID, prFeedbackReplyRunnerNodeID},
			} {
				checkID := flow.runner + "-check"
				require.NotNil(t, findIntakeNode(before.Nodes, checkID))
				check := findIntakeNode(live.Nodes, checkID)
				if scenario == "without check capability" {
					require.Nil(t, check)
					require.Contains(t, live.Edges, models.Edge{SourceID: flow.activity, TargetID: flow.runner, Channel: "default"})
					continue
				}
				require.NotNil(t, check)
				require.NotNil(t, check.IntegrationID)
				require.Equal(t, wantConnection, *check.IntegrationID)
			}
			require.Contains(t, f.export(t).Files[0].Content, "publish_check: true")
		})
	}
}

func TestUpdateFactoryRepositorySynchronizesHostedBindingAccess(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "123")
	t.Setenv(config.EnvGitHubAppSlug, "superplane-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, "test-private-key")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "test-webhook-secret")

	r := support.Setup(t)
	db := database.DB(t.Context())
	const githubUserID = int64(42)
	const installationID = int64(101)
	repositories := []models.VCSProviderRepository{
		{RepositoryID: 201, FullName: "acme/api", DefaultBranch: "main"},
		{RepositoryID: 202, FullName: "acme/web", DefaultBranch: "trunk"},
	}

	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(
		r.Account.ID,
		models.ProviderGitHub,
		"42",
		"octocat",
		"The Octocat",
		"https://github.com/octocat.png",
	)))
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider:       models.ProviderGitHub,
		InstallationID: installationID,
		AccountLogin:   "acme",
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, installationID, repositories))
	for _, repository := range repositories {
		require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(
			db,
			models.ProviderGitHub,
			repository.RepositoryID,
			[]models.VCSProviderRepositoryCollaborator{{ProviderUserID: githubUserID, ProviderLogin: "octocat"}},
		))
	}

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	selected, err := SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
		Id:           factory.ID.String(),
		Provider:     models.ProviderGitHub,
		RepositoryId: 201,
	})
	require.NoError(t, err)

	updated, err := UpdateFactoryRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.UpdateFactoryRepositoryRequest{
		Id:         factory.ID.String(),
		Repository: "ACME/WEB",
	})
	require.NoError(t, err)
	assert.Equal(t, "acme/web", updated.Factory.Onboarding.AppRepository)
	assert.Equal(t, int64(202), updated.Factory.Onboarding.AppRepositoryId)
	assert.Equal(t, "trunk", updated.Factory.Onboarding.DefaultBranch)

	integrationID := selected.Factory.Onboarding.VcsIntegrationId
	granted, err := models.ListVCSProviderBindingRepositories(db, uuid.MustParse(integrationID))
	require.NoError(t, err)
	require.Len(t, granted, 1)
	assert.Equal(t, int64(202), granted[0].RepositoryID)
}

func TestReconcileFactoryRepositoryUpdatesLegacyEvidenceComments(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	previousID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	selectedID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	provider, repository, branch := models.ProviderGitHub, "new-workspace/api", "main"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSProvider: &provider, VCSIntegrationID: &selectedID,
		AppRepository: &repository, BacklogRepository: &repository, DefaultBranch: &branch,
	}))
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Implement")
	comment := func(id string) models.Node {
		return models.Node{
			ID: id, Name: "Comment Visual Evidence", Type: models.NodeTypeComponent,
			Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "github.createIssueComment"}},
			IntegrationID: &previousID,
			Configuration: map[string]any{
				"repository":  "{{ task().repository }}",
				"issueNumber": "1",
				"body":        "evidence",
			},
			Metadata: models.FactoryAppTemplateMetadataFor("line-implementation", 1, models.ProviderGitHub),
		}
	}
	customID := previousID
	nodes := []models.Node{
		comment("comment-visual-evidence"),
		comment("comment-visual-evidence-updated"),
		{
			ID: "custom-comment", Name: "Custom comment", Type: models.NodeTypeComponent,
			Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "github.createIssueComment"}},
			IntegrationID: &customID,
			Configuration: map[string]any{
				"repository":  "{{ task().repository }}",
				"issueNumber": "1",
				"body":        "custom",
			},
		},
	}
	deps := IntakeDependencies{Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000"}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return canvases.PublishGeneratedCanvasNodes(t.Context(), tx, canvas, r.User, "Install implementation", nodes, nil,
			changesets.CanvasPublisherOptions{
				Registry: r.Registry, OrgID: r.Organization.ID, Encryptor: r.Encryptor,
				AuthService: r.AuthService, WebhookBaseURL: deps.WebhookBaseURL,
			})
	}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return reconcileFactoryRepository(t.Context(), tx, deps, factory, r.User,
			previousID, selectedID, "old-workspace/api", "old-workspace/api", branch, repository, true)
	}))

	reloaded, err := models.FindCanvasInTransaction(db, r.Organization.ID, canvas.ID)
	require.NoError(t, err)
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, reloaded)
	require.NoError(t, err)
	assert.Equal(t, selectedID, *findIntakeNode(version.Nodes, "comment-visual-evidence").IntegrationID)
	assert.Equal(t, selectedID, *findIntakeNode(version.Nodes, "comment-visual-evidence-updated").IntegrationID)
	assert.Equal(t, previousID, *findIntakeNode(version.Nodes, "custom-comment").IntegrationID)
}

func TestReplaceConfigurationValues(t *testing.T) {
	configuration := map[string]any{
		"repository": "acme/old",
		"environment": []any{
			map[string]any{"name": "REPO", "value": "acme/old"},
			map[string]any{"name": "BASE", "value": "main"},
		},
		"command": "git clone --branch ${BASE:-main} https://github.com/acme/main-service.git",
	}

	replaced, changed := replaceConfigurationValues(configuration, []configurationReplacement{
		{from: "acme/old", to: "{{ task().repository }}"},
		{from: "main", to: "{{ task().default_branch }}"},
	})

	assert.True(t, changed)
	assert.Equal(t, "acme/old", configuration["repository"])
	assert.Equal(t, "{{ task().repository }}", replaced.(map[string]any)["repository"])
	assert.Equal(t, "{{ task().default_branch }}", replaced.(map[string]any)["environment"].([]any)[1].(map[string]any)["value"])
	assert.Equal(t, configuration["command"], replaced.(map[string]any)["command"])
}

func TestReplaceLiteralCheckoutBase(t *testing.T) {
	nodes := []models.Node{
		{
			ID: "scheduled-agent",
			Configuration: map[string]any{
				"environment": []any{
					map[string]any{"name": "REPO_URL", "value": "https://github.com/acme/api.git"},
					map[string]any{"name": "BASE", "value": "main"},
				},
				"repository": "main",
			},
		},
		{
			ID: "other",
			Configuration: map[string]any{
				"environment": []any{map[string]any{"name": "BASE", "value": "release"}},
			},
		},
	}

	assert.False(t, replaceLiteralCheckoutBase(nodes, "main", "main"))
	assert.True(t, replaceLiteralCheckoutBase(nodes, "main", "master"))
	assert.Equal(t, "master", nodes[0].Configuration["environment"].([]any)[1].(map[string]any)["value"])
	assert.Equal(t, "https://github.com/acme/api.git", nodes[0].Configuration["environment"].([]any)[0].(map[string]any)["value"])
	assert.Equal(t, "main", nodes[0].Configuration["repository"])
	assert.Equal(t, "release", nodes[1].Configuration["environment"].([]any)[0].(map[string]any)["value"])
}

func TestReplaceLegacyCheckoutBaseToken(t *testing.T) {
	nodes := []models.Node{
		{
			ID: implementationAgentNodeID,
			Configuration: map[string]any{
				"steps": []any{
					map[string]any{"command": "git clone --branch ${BASE:-main} https://github.com/acme/main-service.git"},
					map[string]any{"prompt": "Keep the main branch name in this prompt."},
				},
			},
		},
		{
			ID:            "custom-runner",
			Configuration: map[string]any{"command": "git clone --branch ${BASE:-main} https://example.com/repo.git"},
		},
	}

	assert.True(t, replaceLegacyCheckoutBaseToken(nodes, map[string]bool{implementationAgentNodeID: true}))
	command := nodes[0].Configuration["steps"].([]any)[0].(map[string]any)["command"]
	assert.Equal(t, "git clone --branch ${BASE:-$(git symbolic-ref -q --short refs/remotes/origin/HEAD | sed 's#^origin/##' || true)} https://github.com/acme/main-service.git", command)
	assert.Equal(t, "Keep the main branch name in this prompt.", nodes[0].Configuration["steps"].([]any)[1].(map[string]any)["prompt"])
	assert.Contains(t, nodes[1].Configuration["command"], "${BASE:-main}")
	assert.False(t, replaceLegacyCheckoutBaseToken(nodes, map[string]bool{implementationAgentNodeID: true}))
}

func TestReplaceWorkspaceCheckoutTargetKeepsRepositoryAndBranchTogether(t *testing.T) {
	previousURL := runner.WorkspaceContextRepoURL(models.ProviderGitHub, "acme/api", "")
	nextURL := runner.WorkspaceContextRepoURL(models.ProviderGitHub, "acme/web", "")
	nodes := []models.Node{
		{
			ID: "scheduled-agent",
			Configuration: map[string]any{
				"environment": []any{
					map[string]any{"name": "REPO", "value": "acme/api"},
					map[string]any{"name": "SOURCE_REPO", "value": "acme/api"},
					map[string]any{"name": "REPO_URL", "value": previousURL},
					map[string]any{"name": "BASE", "value": "main"},
				},
				"repository": "acme/api",
				"command":    "git clone https://github.com/acme/api.git",
			},
		},
		{
			ID: "other-repo",
			Configuration: map[string]any{
				"repository": "acme/other",
				"environment": []any{
					map[string]any{"name": "BASE", "value": "release"},
				},
			},
		},
	}

	assert.True(t, replaceWorkspaceCheckoutTarget(nodes, models.ProviderGitHub, "acme/api", "acme/web", "main", "develop", "", ""))
	environment := nodes[0].Configuration["environment"].([]any)
	assert.Equal(t, "acme/web", environment[0].(map[string]any)["value"])
	assert.Equal(t, "acme/web", environment[1].(map[string]any)["value"])
	assert.Equal(t, nextURL, environment[2].(map[string]any)["value"])
	assert.Equal(t, "develop", environment[3].(map[string]any)["value"])
	assert.Equal(t, "acme/web", nodes[0].Configuration["repository"])
	assert.Equal(t, "git clone https://github.com/acme/api.git", nodes[0].Configuration["command"])
	assert.Equal(t, "acme/other", nodes[1].Configuration["repository"])
	assert.Equal(t, "release", nodes[1].Configuration["environment"].([]any)[0].(map[string]any)["value"])

	assert.True(t, replaceWorkspaceCheckoutTarget(nodes, models.ProviderGitHub, "acme/web", "acme/web", "develop", "trunk", "", ""))
	assert.Equal(t, nextURL, nodes[0].Configuration["environment"].([]any)[2].(map[string]any)["value"])
	assert.Equal(t, "trunk", nodes[0].Configuration["environment"].([]any)[3].(map[string]any)["value"])
}

func TestReplaceWorkspaceCheckoutTargetRewritesGitHubEnterpriseHost(t *testing.T) {
	gheHost := "acme.ghe.com"
	otherHost := "other.ghe.com"
	previousURL := runner.WorkspaceContextRepoURL(models.ProviderGitHub, "acme/api", gheHost)
	nextGHEURL := runner.WorkspaceContextRepoURL(models.ProviderGitHub, "acme/web", gheHost)
	nextDotComURL := runner.WorkspaceContextRepoURL(models.ProviderGitHub, "acme/web", "")
	otherGHEURL := runner.WorkspaceContextRepoURL(models.ProviderGitHub, "acme/web", otherHost)

	t.Run("rewrites a repository on the same GitHub Enterprise host", func(t *testing.T) {
		nodes := checkoutTargetNodes(previousURL, "main")
		assert.True(t, replaceWorkspaceCheckoutTarget(nodes, models.ProviderGitHub, "acme/api", "acme/web", "main", "develop", gheHost, gheHost))
		assert.Equal(t, "acme/web", checkoutEnvironmentValue(t, nodes[0], "REPO"))
		assert.Equal(t, nextGHEURL, checkoutEnvironmentValue(t, nodes[0], "REPO_URL"))
		assert.Equal(t, "develop", checkoutEnvironmentValue(t, nodes[0], "BASE"))
		assert.NotEqual(t, nextDotComURL, checkoutEnvironmentValue(t, nodes[0], "REPO_URL"))
	})

	t.Run("rewrites a GitHub Enterprise clone URL onto github.com", func(t *testing.T) {
		nodes := checkoutTargetNodes(previousURL, "main")
		assert.True(t, replaceWorkspaceCheckoutTarget(nodes, models.ProviderGitHub, "acme/api", "acme/web", "main", "develop", gheHost, ""))
		assert.Equal(t, nextDotComURL, checkoutEnvironmentValue(t, nodes[0], "REPO_URL"))
		assert.NotEqual(t, otherGHEURL, checkoutEnvironmentValue(t, nodes[0], "REPO_URL"))
	})

	t.Run("rewrites only BASE when the repository is unchanged", func(t *testing.T) {
		nodes := checkoutTargetNodes(previousURL, "main")
		assert.True(t, replaceWorkspaceCheckoutTarget(nodes, models.ProviderGitHub, "acme/api", "acme/api", "main", "develop", gheHost, gheHost))
		assert.Equal(t, "acme/api", checkoutEnvironmentValue(t, nodes[0], "REPO"))
		assert.Equal(t, previousURL, checkoutEnvironmentValue(t, nodes[0], "REPO_URL"))
		assert.Equal(t, "develop", checkoutEnvironmentValue(t, nodes[0], "BASE"))
	})
}

func TestReconcileFactoryRepositoryRewritesGitHubEnterpriseCheckoutURLs(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	integrationID := createReadyGitHubEnterpriseIntegration(t, r.Organization.ID, "acme.ghe.com")
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	provider, previousRepo, nextRepo, branch := models.ProviderGitHub, "acme/old", "acme/new", "main"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSProvider: &provider, VCSIntegrationID: &integrationID,
		AppRepository: &nextRepo, BacklogRepository: &nextRepo, DefaultBranch: &branch,
	}))
	previousURL := runner.WorkspaceContextRepoURL(provider, previousRepo, "acme.ghe.com")
	nextURL := runner.WorkspaceContextRepoURL(provider, nextRepo, "acme.ghe.com")
	deps := IntakeDependencies{Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000"}

	scheduledCanvas := support.CreateFactoryCanvas(t, r, factory.ID, "Scheduled intake")
	customCanvas := support.CreateFactoryCanvas(t, r, factory.ID, "Custom automation")
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := canvases.PublishGeneratedCanvasNodes(t.Context(), tx, scheduledCanvas, r.User, "Install scheduled intake", []models.Node{
			checkoutTemplateNode("scheduled-agent", scheduledIntakeTemplateID, previousRepo, previousURL, branch),
		}, nil, changesets.CanvasPublisherOptions{
			Registry: r.Registry, OrgID: r.Organization.ID, Encryptor: r.Encryptor,
			AuthService: r.AuthService, WebhookBaseURL: deps.WebhookBaseURL,
		}); err != nil {
			return err
		}
		return canvases.PublishGeneratedCanvasNodes(t.Context(), tx, customCanvas, r.User, "Install custom automation", []models.Node{
			checkoutTemplateNode(customAutomationRunnerID, models.FactoryAppTemplateCustomAutomationID, previousRepo, previousURL, branch),
		}, nil, changesets.CanvasPublisherOptions{
			Registry: r.Registry, OrgID: r.Organization.ID, Encryptor: r.Encryptor,
			AuthService: r.AuthService, WebhookBaseURL: deps.WebhookBaseURL,
		})
	}))

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return reconcileFactoryRepository(t.Context(), tx, deps, factory, r.User,
			integrationID, integrationID, previousRepo, previousRepo, branch, nextRepo, true)
	}))

	for _, canvas := range []*models.Canvas{scheduledCanvas, customCanvas} {
		reloaded, err := models.FindCanvasInTransaction(db, r.Organization.ID, canvas.ID)
		require.NoError(t, err)
		version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, reloaded)
		require.NoError(t, err)
		require.Len(t, version.Nodes, 1)
		assert.Equal(t, nextRepo, checkoutEnvironmentValue(t, version.Nodes[0], "REPO"))
		assert.Equal(t, nextURL, checkoutEnvironmentValue(t, version.Nodes[0], "REPO_URL"))
		assert.NotContains(t, checkoutEnvironmentValue(t, version.Nodes[0], "REPO_URL"), "github.com")
	}
}

func TestReconcileFactoryRepositoryPreservesPinnedCheckoutTargets(t *testing.T) {
	for _, templateID := range []string{scheduledIntakeTemplateID, models.FactoryAppTemplateCustomAutomationID} {
		for _, repository := range []string{"acme/old", "acme/new"} {
			t.Run(templateID+"/"+repository, func(t *testing.T) {
				r := support.Setup(t)
				db := database.DB(t.Context())
				integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
				factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
				require.NoError(t, err)
				provider, branch := models.ProviderGitHub, "develop"
				require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
					VCSProvider: &provider, VCSIntegrationID: &integrationID,
					AppRepository: &repository, BacklogRepository: &repository, DefaultBranch: &branch,
				}))
				canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Pinned automation")
				line, err := factory.CreateLine(db, "Delivery", nil)
				require.NoError(t, err)
				owner := models.FactoryConfigurationAutomation{
					OrganizationID: r.Organization.ID, FactoryID: factory.ID, LineID: line.ID,
					StageKey: "plan", ManifestID: "pinned", CanvasID: canvas.ID,
					Binding: datatypes.JSONMap{"resource_id": "acme/old"},
				}
				require.NoError(t, owner.Save(db))
				deps := IntakeDependencies{Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000"}
				const repoURL = "https://github.com/acme/old.git"
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					return canvases.PublishGeneratedCanvasNodes(t.Context(), tx, canvas, r.User, "Install pinned automation", []models.Node{
						checkoutTemplateNode("scheduled-agent", templateID, "acme/old", repoURL, "main"),
					}, nil, changesets.CanvasPublisherOptions{
						Registry: r.Registry, OrgID: r.Organization.ID, Encryptor: r.Encryptor,
						AuthService: r.AuthService, WebhookBaseURL: deps.WebhookBaseURL,
					})
				}))
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					return reconcileFactoryRepository(t.Context(), tx, deps, factory, r.User,
						integrationID, integrationID, "acme/old", "acme/old", "main", repository, true)
				}))
				live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
				require.NoError(t, err)
				require.Len(t, live.Nodes, 1)
				assert.Equal(t, "main", checkoutEnvironmentValue(t, live.Nodes[0], "BASE"))
				assert.Equal(t, "acme/old", checkoutEnvironmentValue(t, live.Nodes[0], "REPO"))
				assert.Equal(t, repoURL, checkoutEnvironmentValue(t, live.Nodes[0], "REPO_URL"))
			})
		}
	}
}

func TestReconcileFactoryRepositoryPreservesIndependentCanvasEdit(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	const source = `apiVersion: v2
kind: Automation
name: Inspect repository
triggers: [{uses: schedule, config: {cron: "0 9 * * *"}}]
steps: [{name: Inspect, bash: pwd}]
`
	created, err := service.Create(ctx, automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyDone}, r.User, source)
	require.NoError(t, err)

	moveRepository := func(repository string) {
		t.Helper()
		previous := factory.OnboardingConfigValue()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := factory.UpdateOnboarding(tx, models.FactoryOnboardingPatch{AppRepository: &repository}); err != nil {
				return err
			}
			return reconcileFactoryRepository(ctx, tx, deps, factory, r.User, vcsID, vcsID, previous.AppRepository, previous.BacklogRepository, previous.DefaultBranch, repository, false)
		}))
	}
	moveRepository("acme/second")
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, source, nil)
	require.NoError(t, err)

	edit, err := models.CreateCommitVersionWithSpecInTransaction(db, created.ID, r.User, "Edit timeout", nil, nil)
	require.NoError(t, err)
	selectCustomAutomationAgent(edit.Nodes).Configuration["executionTimeoutSeconds"] = 900
	require.NoError(t, models.PromoteToLiveInTransaction(db, edit, edit.Nodes, edit.Edges))
	moveRepository("acme/third")
	live, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	require.Equal(t, "acme/third", checkoutEnvironmentValue(t, *selectCustomAutomationAgent(live.Nodes), "REPO"))
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, source, nil)
	require.ErrorContains(t, err, "automation changed")
}

func checkoutTargetNodes(repoURL, branch string) []models.Node {
	return []models.Node{
		{
			ID: "scheduled-agent",
			Configuration: map[string]any{
				"environment": []any{
					map[string]any{"name": "REPO", "value": "acme/api"},
					map[string]any{"name": "SOURCE_REPO", "value": "acme/api"},
					map[string]any{"name": "REPO_URL", "value": repoURL},
					map[string]any{"name": "BASE", "value": branch},
				},
			},
		},
	}
}

func checkoutTemplateNode(id, templateID, repository, repoURL, branch string) models.Node {
	return models.Node{
		ID:   id,
		Name: id,
		Type: models.NodeTypeComponent,
		Ref:  models.NodeRef{Component: &models.ComponentRef{Name: "runnerClaudeCode"}},
		Configuration: map[string]any{
			"environment": []any{
				map[string]any{"name": "REPO", "value": repository},
				map[string]any{"name": "SOURCE_REPO", "value": repository},
				map[string]any{"name": "REPO_URL", "value": repoURL},
				map[string]any{"name": "BASE", "value": branch},
			},
		},
		Metadata: models.FactoryAppTemplateMetadataFor(templateID, 1, models.ProviderGitHub),
	}
}

func checkoutEnvironmentValue(t *testing.T, node models.Node, name string) string {
	t.Helper()
	environment, ok := node.Configuration["environment"].([]any)
	require.True(t, ok)
	for _, item := range environment {
		entry, ok := item.(map[string]any)
		if !ok || entry["name"] != name {
			continue
		}
		value, _ := entry["value"].(string)
		return value
	}
	t.Fatalf("environment %s not found", name)
	return ""
}

func TestReplaceTriggerRepository(t *testing.T) {
	nodes := []models.Node{
		{Ref: models.NodeRef{Trigger: &models.TriggerRef{Name: "github.onIssue"}}, Configuration: map[string]any{"repository": "acme/old"}},
		{Ref: models.NodeRef{Trigger: &models.TriggerRef{Name: "github.onIssue"}}, Configuration: map[string]any{"repository": "acme/custom"}},
	}

	changed := replaceTriggerRepository(nodes, "github.onIssue", "acme/old", "acme/new")

	assert.True(t, changed)
	assert.Equal(t, "acme/new", nodes[0].Configuration["repository"])
	assert.Equal(t, "acme/custom", nodes[1].Configuration["repository"])
}

func TestReplaceVCSNodeIntegration(t *testing.T) {
	previousID := "old-integration"
	unrelatedID := "other-integration"
	nodes := []models.Node{
		{ID: "managed", Ref: models.NodeRef{Trigger: &models.TriggerRef{Name: "github.onIssue"}}, Configuration: map[string]any{"repository": "acme/custom"}, IntegrationID: &previousID},
		{ID: "matching-repository", Ref: models.NodeRef{Component: &models.ComponentRef{Name: "github.createIssue"}}, Configuration: map[string]any{"repository": "acme/old"}, IntegrationID: &previousID},
		{ID: "updated-repository", Ref: models.NodeRef{Component: &models.ComponentRef{Name: "github.createIssue"}}, Configuration: map[string]any{"repository": "acme/new"}, IntegrationID: &previousID},
		{ID: "custom", Ref: models.NodeRef{Component: &models.ComponentRef{Name: "github.createIssue"}}, Configuration: map[string]any{"repository": "acme/custom", "title": "acme/new"}, IntegrationID: &previousID},
		{ID: "other-integration", Ref: models.NodeRef{Component: &models.ComponentRef{Name: "github.createIssue"}}, IntegrationID: &unrelatedID},
		{ID: "other-provider", Ref: models.NodeRef{Component: &models.ComponentRef{Name: "jira.createIssue"}}, IntegrationID: &previousID},
	}

	changed := replaceVCSNodeIntegration(
		nodes,
		map[string]bool{"managed": true},
		previousID,
		"new-integration",
		"acme/old",
		"acme/old",
		"acme/new",
	)

	assert.True(t, changed)
	assert.Equal(t, "new-integration", *nodes[0].IntegrationID)
	assert.Equal(t, "new-integration", *nodes[1].IntegrationID)
	assert.Equal(t, "new-integration", *nodes[2].IntegrationID)
	assert.Equal(t, previousID, *nodes[3].IntegrationID)
	assert.Equal(t, unrelatedID, *nodes[4].IntegrationID)
	assert.Equal(t, previousID, *nodes[5].IntegrationID)
}

func TestFactoryDefaultBranchFromNodes(t *testing.T) {
	nodes := []models.Node{
		{
			Configuration: map[string]any{
				"environment": []any{
					map[string]any{"name": "BASE", "value": "develop"},
				},
			},
		},
	}

	assert.Equal(t, "develop", factoryDefaultBranchFromNodes(nodes))
}

func TestFactoryDefaultBranchFromNodesIgnoresExpressions(t *testing.T) {
	nodes := []models.Node{
		{Configuration: map[string]any{"base": orderDefaultBranchExpression}},
	}

	assert.Empty(t, factoryDefaultBranchFromNodes(nodes))
}

func TestUpdateFactoryRepositoryKeepsRequestedGitHubBranch(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "123")
	t.Setenv(config.EnvGitHubAppSlug, "superplane-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, "test-private-key")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "test-webhook-secret")

	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := githubCatalogFactory(t, r, db)
	started, err := factory.CreateWorkOrder(db, "Started", "", &r.User, nil, nil)
	require.NoError(t, err)
	integrationID := factory.OnboardingConfigValue().VCSIntegrationID
	deps := IntakeDependencies{
		Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000",
	}
	implement := support.CreateFactoryCanvas(t, r, factory.ID, "Implement")
	closure := support.CreateFactoryCanvas(t, r, factory.ID, "Close")
	publishRepositoryCanvas(t, r, deps, implement, []models.Node{{
		ID: "create-pr", Name: "Create pull request", Type: models.NodeTypeComponent,
		Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "github.createPullRequest"}},
		IntegrationID: &integrationID,
		Configuration: map[string]any{"repository": "{{ task().repository }}", "base": "main"},
		Metadata:      models.FactoryAppTemplateMetadataFor("line-implementation", 1, models.ProviderGitHub),
	}})
	publishRepositoryCanvas(t, r, deps, closure, []models.Node{{
		ID: "on-pr-closed", Name: "On pull request closed", Type: models.NodeTypeComponent,
		Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "github.createIssueComment"}},
		IntegrationID: &integrationID,
		Configuration: map[string]any{"repository": "acme/api"},
		Metadata:      models.FactoryAppTemplateMetadataFor("pr-closure", 1, models.ProviderGitHub),
	}})

	ctx := withRepositoryBranchResolver(
		authentication.SetUserIdInMetadata(context.Background(), r.User.String()),
		repositoryBranchResolver{gitHubBranches: func(string) ([]string, error) {
			return []string{"main", "develop"}, nil
		}},
	)
	updated, err := UpdateFactoryRepository(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryRepositoryRequest{
		Id:            factory.ID.String(),
		Repository:    "acme/api",
		DefaultBranch: "develop",
	})
	require.NoError(t, err)
	assert.Equal(t, "acme/api", updated.Factory.Onboarding.AppRepository)
	assert.Equal(t, int64(201), updated.Factory.Onboarding.AppRepositoryId)
	assert.Equal(t, "develop", updated.Factory.Onboarding.DefaultBranch)

	var kept models.FactoryWorkOrder
	require.NoError(t, db.First(&kept, "id = ?", started.ID).Error)
	require.NotNil(t, kept.DefaultBranch)
	assert.Equal(t, "develop", *kept.DefaultBranch)
	assert.Equal(t, "acme/api", *kept.Repository)

	reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	created, err := reloaded.CreateWorkOrder(db, "Next", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, created.DefaultBranch)
	assert.Equal(t, "develop", *created.DefaultBranch)
	assert.Equal(t, "acme/api", *created.Repository)

	implementVersion := liveRepositoryCanvas(t, db, r.Organization.ID, implement)
	assert.Equal(t, orderDefaultBranchExpression, findIntakeNode(implementVersion.Nodes, "create-pr").Configuration["base"])
	assert.Len(t, canvasVersions(t, implement.ID), 3)
	assert.Equal(t, models.WorkspaceRepositoriesExpression, findIntakeNode(liveRepositoryCanvas(t, db, r.Organization.ID, closure).Nodes, "on-pr-closed").Configuration["repository"])
	assert.Len(t, canvasVersions(t, closure.ID), 3)

	_, err = UpdateFactoryRepository(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryRepositoryRequest{
		Id:            factory.ID.String(),
		Repository:    "acme/api",
		DefaultBranch: "develop",
	})
	require.NoError(t, err)
	assert.Len(t, canvasVersions(t, implement.ID), 3)
	assert.Len(t, canvasVersions(t, closure.ID), 3)
}

func TestUpdateFactoryRepositoryCanKeepTasksOnThePreviousBranch(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "123")
	t.Setenv(config.EnvGitHubAppSlug, "superplane-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, "test-private-key")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "test-webhook-secret")

	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := githubCatalogFactory(t, r, db)
	started, err := factory.CreateWorkOrder(db, "Started", "", &r.User, nil, nil)
	require.NoError(t, err)
	ctx := withRepositoryBranchResolver(
		authentication.SetUserIdInMetadata(context.Background(), r.User.String()),
		repositoryBranchResolver{gitHubBranches: func(string) ([]string, error) {
			return []string{"main", "develop"}, nil
		}},
	)
	keepTasks := false
	updated, err := UpdateFactoryRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.UpdateFactoryRepositoryRequest{
		Id:            factory.ID.String(),
		Repository:    "acme/api",
		DefaultBranch: "develop",
		RetargetTasks: &keepTasks,
	})
	require.NoError(t, err)
	assert.Equal(t, "develop", updated.Factory.Onboarding.DefaultBranch)

	var kept models.FactoryWorkOrder
	require.NoError(t, db.First(&kept, "id = ?", started.ID).Error)
	require.NotNil(t, kept.DefaultBranch)
	assert.Equal(t, "main", *kept.DefaultBranch)
	assert.Equal(t, "acme/api", *kept.Repository)
}

func TestUpdateFactoryRepositoryRejectsUnknownGitHubBranch(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "123")
	t.Setenv(config.EnvGitHubAppSlug, "superplane-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, "test-private-key")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "test-webhook-secret")

	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := githubCatalogFactory(t, r, db)
	ctx := withRepositoryBranchResolver(
		authentication.SetUserIdInMetadata(context.Background(), r.User.String()),
		repositoryBranchResolver{gitHubBranches: func(string) ([]string, error) {
			return []string{"main"}, nil
		}},
	)
	_, err := UpdateFactoryRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.UpdateFactoryRepositoryRequest{
		Id:            factory.ID.String(),
		Repository:    "acme/api",
		DefaultBranch: "develop",
	})
	require.ErrorContains(t, err, "branch does not exist")
	reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.Equal(t, "main", reloaded.OnboardingConfigValue().DefaultBranch)
}

func TestUpdateFactoryRepositoryRejectsGitHubBranchWhenCheckCannotRun(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "123")
	t.Setenv(config.EnvGitHubAppSlug, "superplane-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, "test-private-key")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "test-webhook-secret")

	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := githubCatalogFactory(t, r, db)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	_, err := UpdateFactoryRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.UpdateFactoryRepositoryRequest{
		Id:            factory.ID.String(),
		Repository:    "acme/api",
		DefaultBranch: "develop",
	})
	require.ErrorContains(t, err, "could not verify the branch")
	reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.Equal(t, "main", reloaded.OnboardingConfigValue().DefaultBranch)
	assert.Equal(t, "acme/api", reloaded.OnboardingConfigValue().AppRepository)
}

func githubCatalogFactory(t *testing.T, r *support.ResourceRegistry, db *gorm.DB) *models.Factory {
	t.Helper()
	const githubUserID = int64(42)
	const installationID = int64(101)
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(
		r.Account.ID, models.ProviderGitHub, "42", "octocat", "The Octocat", "https://github.com/octocat.png",
	)))
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider: models.ProviderGitHub, InstallationID: installationID, AccountLogin: "acme",
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, installationID, []models.VCSProviderRepository{
		{RepositoryID: 201, FullName: "acme/api", DefaultBranch: "main"},
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 201, []models.VCSProviderRepositoryCollaborator{
		{ProviderUserID: githubUserID, ProviderLogin: "octocat"},
	}))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	selected, err := SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
		Id: factory.ID.String(), Provider: models.ProviderGitHub, RepositoryId: 201,
	})
	require.NoError(t, err)
	require.Equal(t, "main", selected.Factory.Onboarding.DefaultBranch)
	reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	return reloaded
}

func publishRepositoryCanvas(t *testing.T, r *support.ResourceRegistry, deps IntakeDependencies, canvas *models.Canvas, nodes []models.Node) {
	t.Helper()
	require.NoError(t, database.DB(t.Context()).Transaction(func(tx *gorm.DB) error {
		return canvases.PublishGeneratedCanvasNodes(t.Context(), tx, canvas, r.User, "Install", nodes, nil, changesets.CanvasPublisherOptions{
			Registry: r.Registry, OrgID: r.Organization.ID, Encryptor: r.Encryptor,
			AuthService: r.AuthService, WebhookBaseURL: deps.WebhookBaseURL,
		})
	}))
}

func liveRepositoryCanvas(t *testing.T, db *gorm.DB, organizationID uuid.UUID, canvas *models.Canvas) *models.CanvasVersion {
	t.Helper()
	reloaded, err := models.FindCanvasInTransaction(db, organizationID, canvas.ID)
	require.NoError(t, err)
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, reloaded)
	require.NoError(t, err)
	return version
}

func canvasVersions(t *testing.T, canvasID uuid.UUID) []models.CanvasVersion {
	t.Helper()
	versions, err := models.ListCanvasVersions(canvasID)
	require.NoError(t, err)
	return versions
}
