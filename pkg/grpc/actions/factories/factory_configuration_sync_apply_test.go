package factories

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestFactoryConfigurationSyncKeepsActiveReviewCheck(t *testing.T) {
	f := configurationCatalogFixture(t)
	enableInstanceSuperPlaneDefault(t)
	review := configurationCatalogEntry(t, reviewRequestTemplateID)
	review.With = map[string]any{"template": map[string]any{"publish_pr_check": true}}
	bundle := configurationCatalogBundle(t, f, review, reviewRequestTemplateID)
	configurationUpdateCatalogAutomation(t, bundle, "confidence", func(a *factoryConfigurationAutomation) {
		a.With = map[string]any{"template": map[string]any{"enabled_checks": []string{"security"}}}
	})
	applyConfigurationBundle(t, f, bundle)
	consumer := configurationCanvasByName(t, f, review.Name)
	producer := configurationCanvasByName(t, f, "Confidence")
	check := startReviewCheckForConfigurationSync(t, f, producer, consumer)
	installed := resetTestLiveVersion(t, consumer)

	source, claim := claimConfigurationFixture(t, f)
	db := database.DB(t.Context())
	sync := func(commit string, changed bool) {
		t.Helper()
		if claim == nil {
			require.NoError(t, source.Enqueue(db, models.FactoryConfigurationSyncTriggerPush, nil, time.Now()))
			var err error
			claim, err = models.ClaimFactoryConfigurationSync(db, time.Now(), 5*time.Minute)
			require.NoError(t, err)
			require.NotNil(t, claim)
		}
		plan := f.plan(t, bundle)
		require.Empty(t, plan.Diagnostics)
		result, err := ApplyFactoryConfigurationSync(f.ctx, testIntakeDependencies(f.r), claim, bundle, plan.BaseStateToken, commit)
		require.NoError(t, err)
		require.Equal(t, changed, result.Changed)
		claim = nil
	}
	editReviewSettings := func(key string, value any) {
		configurationUpdateCatalogAutomation(t, bundle, review.ID, func(a *factoryConfigurationAutomation) {
			a.With["template"].(map[string]any)[key] = value
		})
	}
	editReviewSettings("fallback_reviewer", "fallback-user")
	sync("changed-reviewer", true)
	live := resetTestLiveVersion(t, consumer)
	require.NotEqual(t, installed.ID, live.ID)
	require.Equal(t, "fallback-user", findIntakeNode(live.Nodes, reviewRequestAgentNodeID).Configuration["fallbackReviewer"])
	assertConfigurationPublicationGeneration(t, live, reviewRequestAgentNodeID, "prCheckActivationGeneration", "pr-check-pending", true, 2)
	check.verifyApproval(t)
	sync("same-configuration", false)
	require.Equal(t, live.ID, resetTestLiveVersion(t, consumer).ID)

	editReviewSettings("publish_pr_check", false)
	sync("disable-check", true)
	assertConfigurationPublicationGeneration(t, resetTestLiveVersion(t, consumer), reviewRequestAgentNodeID, "prCheckActivationGeneration", "pr-check-pending", false, 2)
	editReviewSettings("fallback_reviewer", "")
	sync("change-reviewer-while-disabled", true)
	assertConfigurationPublicationGeneration(t, resetTestLiveVersion(t, consumer), reviewRequestAgentNodeID, "prCheckActivationGeneration", "pr-check-pending", false, 2)
	editReviewSettings("publish_pr_check", true)
	sync("enable-check", true)
	assertConfigurationPublicationGeneration(t, resetTestLiveVersion(t, consumer), reviewRequestAgentNodeID, "prCheckActivationGeneration", "pr-check-pending", true, 3)
	check.verifyStaleAttemptSkipped(t)
}

func TestFactoryConfigurationApplyKeepsDestinationGenerations(t *testing.T) {
	type destination struct {
		node, field string
		// A zero agent generation represents an older graph with only the node value.
		agentGeneration, nodeGeneration int
	}
	for _, test := range []struct {
		template, provider, agent, master string
		settings                          map[string]any
		destinations                      []destination
	}{
		{reviewRequestTemplateID, models.ProviderGitHub, reviewRequestAgentNodeID, "publish_review_findings",
			map[string]any{"publish_review_findings": true, "review_findings_body": true, "review_findings_comment": true},
			[]destination{{"findings-body", "reviewFindingsBodyActivationGeneration", 0, 4}, {"findings-comment", "reviewFindingsCommentActivationGeneration", 7, 6}}},
		{"risk-score", models.ProviderGitHub, "assess-risk", "publish_results",
			map[string]any{"publish_pr_check": false, "publish_results": true, "results_body": true, "results_comment": true},
			[]destination{{"start-assessment-check", "prCheckActivationGeneration", 2, 3}, {"publish-merge-confidence", "resultsBodyActivationGeneration", 4, 4}, {"comment-merge-confidence", "resultsCommentActivationGeneration", 5, 5}}},
		{"risk-score", models.ProviderBitbucket, "assess-risk", "publish_results",
			map[string]any{"publish_results": true, "results_body": true},
			[]destination{{"publish-merge-confidence", "resultsBodyActivationGeneration", 6, 6}}},
	} {
		t.Run(fmt.Sprintf("%s/%s", test.provider, test.template), func(t *testing.T) {
			f := configurationCatalogFixture(t)
			db := database.DB(t.Context())
			if test.provider == models.ProviderBitbucket {
				integrationID := createReadyOnboardingIntegration(t, f.r.Organization.ID, test.provider)
				configureConfigurationCatalogIntegration(t, f, integrationID, test.provider)
				require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSProvider: &test.provider, VCSIntegrationID: &integrationID}))
			}
			automation := configurationCatalogEntry(t, test.template)
			automation.With = map[string]any{"template": test.settings}
			bundle := configurationCatalogBundle(t, f, automation, test.template)
			applyConfigurationBundle(t, f, bundle)
			canvas := configurationCanvasByName(t, f, automation.Name)
			live := resetTestLiveVersion(t, canvas)
			agent := findIntakeNode(live.Nodes, test.agent)
			for _, dest := range test.destinations {
				if dest.agentGeneration == 0 {
					delete(agent.Configuration, dest.field)
				} else {
					agent.Configuration[dest.field] = dest.agentGeneration
				}
				node := findIntakeNode(live.Nodes, dest.node)
				node.Configuration["activationGeneration"] = dest.nodeGeneration
				if dest.node == "start-assessment-check" {
					// Model an already-enabled check without changing GitHub App permissions.
					agent.Configuration["publishPRCheck"], node.Configuration["enabled"] = true, true
					require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ? AND node_id = ?", canvas.ID, node.ID).
						Update("configuration", datatypes.NewJSONType(node.Configuration)).Error)
					configurationUpdateCatalogAutomation(t, bundle, automation.ID, func(a *factoryConfigurationAutomation) {
						a.With["template"].(map[string]any)["publish_pr_check"] = true
					})
				}
			}
			require.NoError(t, db.Model(live).Update("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)

			for _, enabled := range []bool{false, true} {
				configurationUpdateCatalogAutomation(t, bundle, automation.ID, func(a *factoryConfigurationAutomation) {
					a.With["template"].(map[string]any)[test.master] = enabled
				})
				applyConfigurationBundle(t, f, bundle)
				live = resetTestLiveVersion(t, canvas)
				for _, dest := range test.destinations {
					isCheck := dest.node == "start-assessment-check"
					generation := max(dest.agentGeneration, dest.nodeGeneration)
					if enabled && !isCheck {
						generation++
					}
					assertConfigurationPublicationGeneration(t, live, test.agent, dest.field, dest.node, enabled || isCheck, generation)
				}
				if test.provider == models.ProviderBitbucket {
					require.Nil(t, findIntakeNode(live.Nodes, "start-assessment-check"))
					require.Nil(t, findIntakeNode(live.Nodes, "comment-merge-confidence"))
				}
			}
		})
	}
}

func assertConfigurationPublicationGeneration(t *testing.T, live *models.CanvasVersion, agentID, agentField, nodeID string, enabled bool, generation int) {
	t.Helper()
	agent := findIntakeNode(live.Nodes, agentID)
	node := findIntakeNode(live.Nodes, nodeID)
	require.NotNil(t, agent, agentID)
	require.NotNil(t, node, nodeID)
	require.EqualValues(t, generation, node.Configuration["activationGeneration"], nodeID)
	require.EqualValues(t, generation, agent.Configuration[agentField], agentField)
	require.Equal(t, enabled, node.Configuration["enabled"], nodeID)
}

func TestFactoryConfigurationSyncCommitsNoOpAndUsesIndependentServiceActor(t *testing.T) {
	fixture := newConfigurationFixture(t)
	bundle := fixture.export(t)
	source, claim := claimConfigurationFixture(t, fixture)
	versions := configurationRevisionCount(t, fixture.canvas)
	plan := fixture.plan(t, bundle)
	result, err := ApplyFactoryConfigurationSync(fixture.ctx, testIntakeDependencies(fixture.r), claim, bundle, plan.BaseStateToken, "matching-export")
	require.NoError(t, err)
	require.False(t, result.Changed)
	require.Equal(t, versions, configurationRevisionCount(t, fixture.canvas))
	db := database.DB(t.Context())
	source, err = models.FindFactoryConfigurationSource(db, fixture.factory.OrganizationID, fixture.factory.ID)
	require.NoError(t, err)
	attempt, err := source.LatestAttempt(db)
	require.NoError(t, err)
	require.Equal(t, &attempt.ID, source.LastSuccessfulAttemptID)
	require.Equal(t, "matching-export", attempt.Commit)
	require.NotNil(t, attempt.FinishedAt)
	require.Equal(t, models.FactoryConfigurationSyncStatusSuccessful, attempt.Outcome)
	require.JSONEq(t, `[]`, string(attempt.Changes))

	user, err := models.FindActiveUserByIDAnyOrg(db, fixture.r.User)
	require.NoError(t, err)
	require.NoError(t, user.SoftDelete(db, time.Now(), ""))
	require.NoError(t, source.Enqueue(db, models.FactoryConfigurationSyncTriggerPush, nil, time.Now()))
	claim, err = models.ClaimFactoryConfigurationSync(db, time.Now(), 5*time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	bundle.Files[0].Content = strings.ReplaceAll(bundle.Files[0].Content, "Original instructions", "Managed instructions")
	plan = fixture.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	result, err = ApplyFactoryConfigurationSync(fixture.ctx, testIntakeDependencies(fixture.r), claim, bundle, plan.BaseStateToken, "managed-edit")
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Equal(t, versions+1, configurationRevisionCount(t, fixture.canvas))
	live := resetTestLiveVersion(t, fixture.canvas)
	require.Equal(t, &source.ServiceActorID, live.OwnerID)
	source, err = models.FindFactoryConfigurationSource(db, fixture.factory.OrganizationID, fixture.factory.ID)
	require.NoError(t, err)
	attempt, err = source.LatestAttempt(db)
	require.NoError(t, err)
	var changes []*pb.FactoryConfigurationChange
	require.NoError(t, json.Unmarshal(attempt.Changes, &changes))
	require.Equal(t, result.Changes, changes)
	require.Equal(t, &attempt.ID, source.LastSuccessfulAttemptID)
	require.Equal(t, "managed-edit", attempt.Commit)
}

func TestFactoryConfigurationSyncRollsBackWhenHistoryCannotCommit(t *testing.T) {
	fixture := newConfigurationFixture(t)
	bundle := fixture.export(t)
	_, claim := claimConfigurationFixture(t, fixture)
	bundle.Files[0].Content = strings.ReplaceAll(bundle.Files[0].Content, "Original instructions", "Must roll back")
	plan := fixture.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	before := configurationRevisionCount(t, fixture.canvas)
	db := database.DB(t.Context())
	failure := errors.New("success history write failed")
	callback := "configuration_sync_success_failure"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "factory_configuration_sources" {
			return
		}
		current, ok := tx.Statement.Dest.(*models.FactoryConfigurationSource)
		if ok && current.Status == models.FactoryConfigurationSyncStatusSuccessful {
			tx.AddError(failure)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Update().Remove(callback) })
	_, err := ApplyFactoryConfigurationSync(fixture.ctx, testIntakeDependencies(fixture.r), claim, bundle, plan.BaseStateToken, "uncommitted")
	require.ErrorIs(t, err, failure)
	require.Equal(t, before, configurationRevisionCount(t, fixture.canvas))
	require.Equal(t, "Original instructions", findIntakeNode(resetTestLiveVersion(t, fixture.canvas).Nodes, implementationAgentNodeID).Configuration["additionalInstructions"])
	source, err := models.FindFactoryConfigurationSource(db, fixture.factory.OrganizationID, fixture.factory.ID)
	require.NoError(t, err)
	require.Nil(t, source.LastSuccessfulAttemptID)
	attempt, err := source.LatestAttempt(db)
	require.NoError(t, err)
	require.Equal(t, models.FactoryConfigurationSyncStatusSyncing, attempt.Outcome)
	require.JSONEq(t, `[]`, string(attempt.Changes))
}

func TestFactoryConfigurationSyncRechecksAuthorityBeforeApplying(t *testing.T) {
	for _, action := range []string{"revoke source grant", "disable feature"} {
		t.Run(action, func(t *testing.T) {
			fixture := newConfigurationFixture(t)
			bundle := fixture.export(t)
			source, claim := claimConfigurationFixture(t, fixture)
			bundle.Files[0].Content = strings.ReplaceAll(bundle.Files[0].Content, "Original instructions", "Unauthorized edit")
			plan := fixture.plan(t, bundle)
			before := configurationRevisionCount(t, fixture.canvas)
			db := database.DB(t.Context())
			if action == "disable feature" {
				require.NoError(t, models.DisableExperimentalFeature(fixture.r.Organization.ID, features.FeatureFactories))
			} else {
				require.NoError(t, db.Where("integration_id = ? AND repository_id = ?", source.IntegrationID, source.RepositoryID).Delete(&models.VCSProviderIntegrationRepository{}).Error)
			}
			_, err := ApplyFactoryConfigurationSync(fixture.ctx, testIntakeDependencies(fixture.r), claim, bundle, plan.BaseStateToken, "unauthorized-commit")
			if action == "disable feature" {
				require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
			} else {
				require.ErrorIs(t, err, models.ErrFactoryConfigurationSourceUnavailable)
			}
			require.Equal(t, before, configurationRevisionCount(t, fixture.canvas))
			require.Equal(t, "Original instructions", findIntakeNode(resetTestLiveVersion(t, fixture.canvas).Nodes, implementationAgentNodeID).Configuration["additionalInstructions"])
		})
	}
}

func TestFactoryConfigurationSyncCannotApplyAfterSourceControlInvalidatesClaim(t *testing.T) {
	for _, action := range []string{"disable", "change"} {
		t.Run(action, func(t *testing.T) {
			fixture := newConfigurationFixture(t)
			bundle := fixture.export(t)
			_, claim := claimConfigurationFixture(t, fixture)
			bundle.Files[0].Content = strings.ReplaceAll(bundle.Files[0].Content, "Original instructions", "Late worker instructions")
			plan := fixture.plan(t, bundle)
			require.Empty(t, plan.Diagnostics)
			before := configurationRevisionCount(t, fixture.canvas)
			deps := testIntakeDependencies(fixture.r)
			if action == "disable" {
				_, err := DisableFactoryConfigurationSource(fixture.ctx, deps, fixture.r.Organization.ID.String(), &pb.DisableFactoryConfigurationSourceRequest{FactoryId: fixture.factory.ID.String()})
				require.NoError(t, err)
			} else {
				req := configurationSourceRequest(t, fixture)
				_, err := ConfigureFactoryConfigurationSource(fixture.ctx, deps, fixture.r.Organization.ID.String(), req)
				require.NoError(t, err)
			}
			_, err := ApplyFactoryConfigurationSync(fixture.ctx, deps, claim, bundle, plan.BaseStateToken, "late-commit")
			require.ErrorIs(t, err, models.ErrFactoryConfigurationClaimExpired)
			require.Equal(t, before, configurationRevisionCount(t, fixture.canvas))
			require.Equal(t, "Original instructions", findIntakeNode(resetTestLiveVersion(t, fixture.canvas).Nodes, implementationAgentNodeID).Configuration["additionalInstructions"])
		})
	}
}

func claimConfigurationFixture(t *testing.T, fixture configurationFixture) (*models.FactoryConfigurationSource, *models.FactoryConfigurationSyncClaim) {
	t.Helper()
	db := database.DB(t.Context())
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 901, AccountLogin: "acme"}))
	require.NoError(t, models.UpsertVCSProviderRepositories(db, models.ProviderGitHub, 901, []models.VCSProviderRepository{{RepositoryID: 902, FullName: "acme/configuration"}}))
	integration, err := models.FindOrCreateVCSProviderBinding(db, fixture.factory.OrganizationID, models.ProviderGitHub, 901, "acme")
	require.NoError(t, err)
	require.NoError(t, models.GrantVCSProviderBindingRepository(db, integration.ID, models.ProviderGitHub, 902))
	source := &models.FactoryConfigurationSource{OrganizationID: fixture.factory.OrganizationID, FactoryID: fixture.factory.ID, LineID: fixture.line.ID, IntegrationID: integration.ID, InstallationID: 901, RepositoryID: 902, Repository: "acme/configuration", Branch: "main", ManifestPath: ".superplane/main.yml", InitiatingUserID: &fixture.r.User}
	require.NoError(t, source.SaveConfiguration(db, time.Now()))
	claim, err := models.ClaimFactoryConfigurationSync(db, time.Now(), 5*time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NotEqual(t, uuid.Nil, source.ServiceActorID)
	return source, claim
}
