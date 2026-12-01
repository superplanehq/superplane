package factories

import (
	"encoding/json"
	"errors"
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
	"gorm.io/gorm"
)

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
				require.NoError(t, models.DisableExperimentalFeature(fixture.r.Organization.ID, features.FeatureFactoryAsCode))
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
