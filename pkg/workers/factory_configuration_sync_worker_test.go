package workers

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestFactoryConfigurationWorkerRecordsPermanentAndRetryableFailures(t *testing.T) {
	for _, transient := range []bool{false, true} {
		name := "revoked source grant"
		if transient {
			name = "transient database failure"
		}
		t.Run(name, func(t *testing.T) {
			resources := support.Setup(t)
			t.Cleanup(resources.Close)
			db := database.DB(t.Context())
			factory, err := models.CreateFactory(db, resources.Organization.ID, "Synced workspace", "", "SYNC")
			require.NoError(t, err)
			line, err := factory.CreateLine(db, "Delivery", nil)
			require.NoError(t, err)
			require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 801, AccountLogin: "acme"}))
			require.NoError(t, models.UpsertVCSProviderRepositories(db, models.ProviderGitHub, 801, []models.VCSProviderRepository{{RepositoryID: 802, FullName: "acme/config"}}))
			integration, err := models.FindOrCreateVCSProviderBinding(db, factory.OrganizationID, models.ProviderGitHub, 801, "acme")
			require.NoError(t, err)
			require.NoError(t, models.GrantVCSProviderBindingRepository(db, integration.ID, models.ProviderGitHub, 802))
			source := &models.FactoryConfigurationSource{OrganizationID: factory.OrganizationID, FactoryID: factory.ID, LineID: line.ID, IntegrationID: integration.ID, InstallationID: 801, RepositoryID: 802, Repository: "acme/config", Branch: "main", ManifestPath: ".superplane/main.yml"}
			require.NoError(t, source.SaveConfiguration(db, time.Now()))
			claim, err := models.ClaimFactoryConfigurationSync(db, time.Now(), factoryConfigurationSyncLease)
			require.NoError(t, err)
			require.NotNil(t, claim)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return source.ValidateAccess(tx) }))
			if transient {
				failed := false
				callback := "configuration_sync_database_failure"
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
					if !failed && tx.Statement.Table == "vcs_provider_installations" {
						failed = true
						tx.AddError(errors.New("database connection interrupted"))
					}
				}))
				t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
			} else {
				require.NoError(t, db.Where("integration_id = ?", integration.ID).Delete(&models.VCSProviderIntegrationRepository{}).Error)
			}
			worker := NewFactoryConfigurationSyncWorker(factories.IntakeDependencies{Encryptor: resources.Encryptor})
			worker.processClaim(t.Context(), claim)
			source, err = models.FindFactoryConfigurationSource(db, factory.OrganizationID, factory.ID)
			require.NoError(t, err)
			require.True(t, source.Enabled, "a failed source remains available for retry and disable")
			require.Equal(t, models.FactoryConfigurationSyncStatusFailed, source.Status)
			require.Nil(t, source.ClaimID)
			require.Equal(t, transient, source.Queued)
			if transient {
				require.NotNil(t, source.RunAt)
				require.True(t, source.RunAt.After(time.Now()))
			} else {
				require.Nil(t, source.RunAt)
			}
			attempt, err := source.LatestAttempt(db)
			require.NoError(t, err)
			require.Equal(t, models.FactoryConfigurationSyncStatusFailed, attempt.Outcome)
			require.NotNil(t, attempt.FinishedAt)
			require.NotEqual(t, "[]", string(attempt.Diagnostics))
			require.JSONEq(t, `[]`, string(attempt.Changes))
			require.Empty(t, source.SuccessfulCommit)
		})
	}
}
