package models

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestFactoryConfigurationSyncRetainsQueuedPushAcrossCompletion(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.Conn()
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NoError(t, EnqueueFactoryConfigurationPush(db, source.InstallationID, source.RepositoryID, source.Branch, now.Add(time.Second)))
	require.NoError(t, claim.Complete(db, "first", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(2*time.Second)))

	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, FactoryConfigurationSyncStatusPending, stored.Status)
	assert.True(t, stored.Queued)
	assert.Equal(t, "first", stored.SuccessfulCommit)

	next, err := ClaimFactoryConfigurationSync(db, now.Add(3*time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, next)
	assert.Equal(t, FactoryConfigurationSyncTriggerPush, next.Attempt.Trigger)
	assert.NotEqual(t, claim.ClaimID, next.ClaimID)
	require.NoError(t, next.Complete(db, "latest", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(4*time.Second)))
	stored, err = FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, FactoryConfigurationSyncStatusSuccessful, stored.Status)
	assert.False(t, stored.Queued)
	assert.Equal(t, "latest", stored.SuccessfulCommit)
}

func TestFactoryConfigurationSyncReclaimsExpiredLeaseAndFencesOldWorker(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.Conn()
	now := time.Now().UTC().Truncate(time.Microsecond)
	first, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, first)
	second, err := ClaimFactoryConfigurationSync(db, now.Add(2*time.Minute), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.NotEqual(t, first.ClaimID, second.ClaimID)
	assert.ErrorIs(t, first.Complete(db, "old", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(2*time.Minute)), ErrFactoryConfigurationClaimExpired)
	require.NoError(t, second.Complete(db, "current", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(2*time.Minute+time.Second)))

	var previous FactoryConfigurationSyncAttempt
	require.NoError(t, db.First(&previous, "id = ?", first.Attempt.ID).Error)
	assert.Equal(t, FactoryConfigurationSyncStatusFailed, previous.Outcome)
	assert.NotNil(t, previous.FinishedAt)
	assert.JSONEq(t, `[]`, string(previous.Changes))
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, "current", stored.SuccessfulCommit)
}

func TestFactoryConfigurationSourceRetainsSuccessfulSourceOnChange(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.Conn()
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NoError(t, claim.Complete(db, "previous-source-commit", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(time.Second)))
	source.Repository = "acme/another-config"
	source.RepositoryID++
	require.NoError(t, source.SaveConfiguration(db, now.Add(2*time.Second)))
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, "previous-source-commit", stored.SuccessfulCommit)
	assert.JSONEq(t, string(claim.Attempt.SourceSnapshot), string(stored.SuccessfulSourceSnapshot))
	assert.Equal(t, "acme/another-config", stored.Repository)
}

func TestFactoryConfigurationSourceKeepsConfigurerWhenPushCoalesces(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.Conn()
	require.NotNil(t, source.ConfiguredByUserID)
	configurer := *source.ConfiguredByUserID
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, EnqueueFactoryConfigurationPush(db, source.InstallationID, source.RepositoryID, source.Branch, now))
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	require.NotNil(t, stored.ConfiguredByUserID)
	assert.Equal(t, configurer, *stored.ConfiguredByUserID)
	claim, err := ClaimFactoryConfigurationSync(db, now.Add(time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	assert.Nil(t, claim.Attempt.InitiatingUserID)
	assert.Equal(t, FactoryConfigurationSyncTriggerPush, claim.Attempt.Trigger)
	var snapshot map[string]any
	require.NoError(t, json.Unmarshal(claim.Attempt.SourceSnapshot, &snapshot))
	assert.Equal(t, configurer.String(), snapshot["configured_by_user_id"])
}

func TestFactoryConfigurationSyncInvalidationPreservesHistory(t *testing.T) {
	for _, action := range []string{"disable", "change source"} {
		t.Run(action, func(t *testing.T) {
			require.NoError(t, database.TruncateTables())
			source := configurationSourceFixture(t)
			db := database.Conn()
			now := time.Now().UTC().Truncate(time.Microsecond)
			claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
			require.NoError(t, err)
			require.NotNil(t, claim)
			originalSnapshot := string(claim.Attempt.SourceSnapshot)
			if action == "disable" {
				require.NoError(t, source.Disable(db, now.Add(time.Second)))
			} else {
				source.Repository = "acme/another-config"
				source.RepositoryID++
				require.NoError(t, source.SaveConfiguration(db, now.Add(time.Second)))
			}
			assert.ErrorIs(t, claim.Complete(db, "stale", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(2*time.Second)), ErrFactoryConfigurationClaimExpired)
			var attempt FactoryConfigurationSyncAttempt
			require.NoError(t, db.First(&attempt, "id = ?", claim.Attempt.ID).Error)
			assert.JSONEq(t, originalSnapshot, string(attempt.SourceSnapshot))
			assert.Equal(t, FactoryConfigurationSyncStatusFailed, attempt.Outcome)
			assert.NotNil(t, attempt.FinishedAt)
		})
	}
}

func TestFactoryConfigurationSyncFailureDoesNotDiscardNewWork(t *testing.T) {
	for _, transient := range []bool{false, true} {
		t.Run(map[bool]string{false: "invalid configuration", true: "transient failure"}[transient], func(t *testing.T) {
			require.NoError(t, database.TruncateTables())
			source := configurationSourceFixture(t)
			db := database.Conn()
			now := time.Now().UTC().Truncate(time.Microsecond)
			claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
			require.NoError(t, err)
			require.NotNil(t, claim)
			var retryAt *time.Time
			if transient {
				retry := now.Add(time.Hour)
				retryAt = &retry
			}
			diagnostic := datatypes.JSON(`[{"path":".superplane/main.yml","message":"Cannot read configuration."}]`)
			require.NoError(t, claim.Fail(db, "bad", diagnostic, retryAt, now.Add(time.Second)))
			stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
			require.NoError(t, err)
			assert.True(t, stored.Enabled)
			assert.Equal(t, FactoryConfigurationSyncStatusFailed, stored.Status)
			assert.Equal(t, transient, stored.Queued)
			assert.JSONEq(t, string(diagnostic), string(stored.Diagnostics))
			next, err := ClaimFactoryConfigurationSync(db, now.Add(2*time.Second), time.Minute)
			require.NoError(t, err)
			assert.Nil(t, next)
			require.NoError(t, EnqueueFactoryConfigurationPush(db, source.InstallationID, source.RepositoryID, source.Branch, now.Add(3*time.Second)))
			next, err = ClaimFactoryConfigurationSync(db, now.Add(4*time.Second), time.Minute)
			require.NoError(t, err)
			require.NotNil(t, next)
			assert.Equal(t, FactoryConfigurationSyncTriggerPush, next.Attempt.Trigger)
		})
	}
}

func TestFactoryConfigurationSyncSuccessRollsBackWithApplyTransaction(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.Conn()
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	rollback := errors.New("apply failed")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := claim.Complete(tx, "uncommitted", datatypes.JSON(`[{"type":"add"}]`), datatypes.JSON(`[]`), now.Add(time.Second)); err != nil {
			return err
		}
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Empty(t, stored.SuccessfulCommit)
	assert.Equal(t, FactoryConfigurationSyncStatusSyncing, stored.Status)
	attempt, err := stored.LatestAttempt(db)
	require.NoError(t, err)
	require.NotNil(t, attempt)
	assert.Nil(t, attempt.FinishedAt)
	assert.JSONEq(t, `[]`, string(attempt.Changes))
	require.NoError(t, claim.Fail(db, "uncommitted", datatypes.JSON(`[{"message":"Apply failed."}]`), nil, now.Add(2*time.Second)))
	attempt, err = stored.LatestAttempt(db)
	require.NoError(t, err)
	assert.Equal(t, FactoryConfigurationSyncStatusFailed, attempt.Outcome)
	assert.JSONEq(t, `[]`, string(attempt.Changes))
}

func TestFactoryConfigurationSourceGrantsFollowEnabledUse(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceGrantFixture(t)
	db := database.Conn()
	grants, err := ListVCSProviderBindingRepositories(db, source.IntegrationID)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	assert.Equal(t, source.RepositoryID, grants[0].RepositoryID)
	count, err := CountFactoriesUsingVCSIntegration(db, source.OrganizationID, source.IntegrationID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return source.ValidateAccess(tx) }))

	require.NoError(t, db.Where("integration_id = ?", source.IntegrationID).Delete(&VCSProviderIntegrationRepository{}).Error)
	err = db.Transaction(func(tx *gorm.DB) error { return source.ValidateAccess(tx) })
	assert.ErrorIs(t, err, ErrFactoryConfigurationSourceUnavailable)
	require.NoError(t, SyncVCSProviderBindingRepositories(db, source.IntegrationID, ProviderGitHub))
	otherFactory, err := CreateFactory(db, source.OrganizationID, "Shared source "+uuid.NewString(), "", "")
	require.NoError(t, err)
	otherLine, err := otherFactory.CreateLine(db, "Main", nil)
	require.NoError(t, err)
	other := &FactoryConfigurationSource{OrganizationID: source.OrganizationID, FactoryID: otherFactory.ID, LineID: otherLine.ID, IntegrationID: source.IntegrationID, InstallationID: source.InstallationID, RepositoryID: source.RepositoryID, Repository: source.Repository, Branch: source.Branch, ManifestPath: source.ManifestPath}
	require.NoError(t, other.SaveConfiguration(db, time.Now()))
	require.NoError(t, source.Disable(db, time.Now()))
	require.NoError(t, SyncVCSProviderBindingRepositories(db, source.IntegrationID, ProviderGitHub))
	grants, err = ListVCSProviderBindingRepositories(db, source.IntegrationID)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	assert.Equal(t, source.RepositoryID, grants[0].RepositoryID)
	count, err = CountFactoriesUsingVCSIntegration(db, source.OrganizationID, source.IntegrationID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
	require.NoError(t, other.Disable(db, time.Now()))
	require.NoError(t, SyncVCSProviderBindingRepositories(db, source.IntegrationID, ProviderGitHub))
	grants, err = ListVCSProviderBindingRepositories(db, source.IntegrationID)
	require.NoError(t, err)
	assert.Empty(t, grants)
	count, err = CountFactoriesUsingVCSIntegration(db, source.OrganizationID, source.IntegrationID)
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestFactoryConfigurationSourceRetiresOnWorkspaceDeletion(t *testing.T) {
	for _, organizationDeletion := range []bool{false, true} {
		t.Run(map[bool]string{false: "one workspace", true: "organization workspaces"}[organizationDeletion], func(t *testing.T) {
			require.NoError(t, database.TruncateTables())
			source := configurationSourceGrantFixture(t)
			db := database.Conn()
			now := time.Now().UTC().Truncate(time.Microsecond)
			claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
			require.NoError(t, err)
			require.NotNil(t, claim)
			if organizationDeletion {
				require.NoError(t, SoftDeleteOrganizationFactories(db, source.OrganizationID))
			} else {
				factory, err := FindFactory(db, source.OrganizationID, source.FactoryID)
				require.NoError(t, err)
				require.NoError(t, factory.SoftDelete(db))
			}
			stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
			require.NoError(t, err)
			assert.False(t, stored.Enabled)
			assert.Equal(t, FactoryConfigurationSyncStatusDisabled, stored.Status)
			assert.Greater(t, stored.Generation, source.Generation)
			assert.ErrorIs(t, claim.Complete(db, "deleted", datatypes.JSON(`[]`), datatypes.JSON(`[]`), time.Now()), ErrFactoryConfigurationClaimExpired)
			attempt, err := stored.LatestAttempt(db)
			require.NoError(t, err)
			require.NotNil(t, attempt)
			assert.Equal(t, FactoryConfigurationSyncStatusFailed, attempt.Outcome)
			assert.NotNil(t, attempt.FinishedAt)
			var actor User
			require.NoError(t, db.Unscoped().First(&actor, "id = ?", source.ServiceActorID).Error)
			assert.True(t, actor.DeletedAt.Valid)
			grants, err := ListVCSProviderBindingRepositories(db, source.IntegrationID)
			require.NoError(t, err)
			assert.Empty(t, grants)
		})
	}
}

func TestFactoryConfigurationServiceActorCannotReceiveCredentials(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.Conn()
	actor, err := FindActiveUserByIDAnyOrg(db, source.ServiceActorID)
	require.NoError(t, err)
	assert.True(t, actor.IsManagedService())
	assert.Nil(t, actor.AccountID)
	assert.Empty(t, actor.TokenHash)
	assert.False(t, actor.IsOwner)
	assert.ErrorIs(t, actor.UpdateTokenHash("ordinary-token"), ErrManagedServiceCredentials)
	assert.ErrorIs(t, CreateUserAPIToken(db, NewUserAPIToken(actor.ID, "impersonate", "personal-token")), ErrManagedServiceCredentials)
	_, err = FindActiveUserByTokenHashInTransaction(db, "")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	before := source.ServiceActorID
	require.NoError(t, source.Disable(db, time.Now()))
	require.NoError(t, source.SaveConfiguration(db, time.Now()))
	assert.Equal(t, before, source.ServiceActorID)
}

func configurationSourceFixture(t *testing.T) *FactoryConfigurationSource {
	t.Helper()
	org, userID, factory := setupFactoryWithUser(t, "configuration-source")
	line, err := factory.CreateLine(database.Conn(), "Main", nil)
	require.NoError(t, err)
	source := &FactoryConfigurationSource{OrganizationID: org.ID, FactoryID: factory.ID, LineID: line.ID, IntegrationID: uuid.New(), InstallationID: 101, RepositoryID: 201, Repository: "acme/config", Branch: "main", ManifestPath: ".superplane/main.yml", InitiatingUserID: &userID}
	require.NoError(t, source.SaveConfiguration(database.Conn(), time.Now().Add(-time.Second)))
	return source
}

func configurationSourceGrantFixture(t *testing.T) *FactoryConfigurationSource {
	t.Helper()
	source := configurationSourceFixture(t)
	db := database.Conn()
	require.NoError(t, UpsertVCSProviderInstallation(db, &VCSProviderInstallation{Provider: ProviderGitHub, InstallationID: source.InstallationID, AccountLogin: "acme"}))
	require.NoError(t, ReplaceVCSProviderRepositories(db, ProviderGitHub, source.InstallationID, []VCSProviderRepository{{RepositoryID: source.RepositoryID, FullName: source.Repository}}))
	integration, err := FindOrCreateVCSProviderBinding(db, source.OrganizationID, ProviderGitHub, source.InstallationID, "acme")
	require.NoError(t, err)
	source.IntegrationID = integration.ID
	require.NoError(t, source.SaveConfiguration(db, time.Now()))
	require.NoError(t, SyncVCSProviderBindingRepositories(db, source.IntegrationID, ProviderGitHub))
	return source
}
