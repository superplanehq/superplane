package workers

import (
	"errors"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"net/http"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestFactoryConfigurationWorkerRecordsPermanentAndRetryableFailures(t *testing.T) {
	privateCause := errors.New("database connection interrupted")
	for _, failure := range []struct {
		name        string
		err         error
		loggedCause error
	}{
		{name: "revoked source grant"},
		{name: "transient database failure", err: privateCause},
		{name: "sanitized internal error", err: grpcerrors.Internal(privateCause, "Failed to plan stage configuration."), loggedCause: privateCause},
	} {
		t.Run(failure.name, func(t *testing.T) {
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
			if failure.err != nil {
				failed := false
				callback := "configuration_sync_database_failure"
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
					if !failed && tx.Statement.Table == "vcs_provider_installations" {
						failed = true
						tx.AddError(failure.err)
					}
				}))
				t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
			} else {
				require.NoError(t, db.Where("integration_id = ?", integration.ID).Delete(&models.VCSProviderIntegrationRepository{}).Error)
			}
			worker := NewFactoryConfigurationSyncWorker(factories.IntakeDependencies{Encryptor: resources.Encryptor})
			logger, logs := logtest.NewNullLogger()
			worker.logger = log.NewEntry(logger)
			worker.processClaim(t.Context(), claim)
			source, err = models.FindFactoryConfigurationSource(db, factory.OrganizationID, factory.ID)
			require.NoError(t, err)
			require.True(t, source.Enabled, "a failed source remains available for retry and disable")
			require.Equal(t, models.FactoryConfigurationSyncStatusFailed, source.Status)
			require.Nil(t, source.ClaimExpiresAt)
			if failure.err != nil {
				require.NotNil(t, source.RunAt)
				require.True(t, source.RunAt.After(time.Now()))
			} else {
				require.Nil(t, source.RunAt)
			}
			attempt, err := source.LatestAttempt(db)
			require.NoError(t, err)
			require.Equal(t, models.FactoryConfigurationSyncStatusFailed, attempt.Outcome)
			require.NotNil(t, attempt.FinishedAt)
			diagnostics := string(attempt.Diagnostics)
			if failure.err != nil {
				require.Contains(t, diagnostics, "Select Sync now to try again.")
				require.Contains(t, diagnostics, "sync attempt ID "+attempt.ID.String())
				require.NotContains(t, diagnostics, privateCause.Error())
			} else {
				require.Contains(t, diagnostics, "The repository source is unavailable.")
			}
			if failure.loggedCause != nil {
				entry := logs.LastEntry()
				require.NotNil(t, entry)
				require.Equal(t, attempt.ID, entry.Data["attempt_id"])
				require.Equal(t, failure.loggedCause, entry.Data["cause"])
			}
			require.JSONEq(t, `[]`, string(attempt.Changes))
			require.Nil(t, source.LastSuccessfulAttemptID)
		})
	}
}

func TestConfigurationSyncRetriesOnlyTransientBitbucketFailures(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		failure := &bitbucket.APIError{StatusCode: status, Message: "provider failure"}
		require.Equal(t, status == http.StatusTooManyRequests || status >= http.StatusInternalServerError, configurationSyncRetryable(failure))
		diagnostic := configurationSyncDiagnostic(failure, "main.yml", "attempt")
		require.NotContains(t, diagnostic.Message, "GitHub")
	}
}
