package workers

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func Test__WebhookCleanupWorker_DeletesWebhookWhenProviderCleanupFails(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	logger := logrus.NewEntry(logrus.New())
	cleanupCalls := 0
	worker, webhookID := setupWebhookCleanupWorker(t, r, func(ctx core.WebhookHandlerContext) error {
		cleanupCalls++
		return errors.New("provider unavailable")
	})

	err := worker.LockAndProcessWebhook(logger, models.Webhook{ID: webhookID})
	require.NoError(t, err)

	assertWebhookHardDeleted(t, webhookID)
	assert.Equal(t, 1, cleanupCalls)
}

func TestConfigurationSyncWebhookCleanupRetainsFailuresForRetry(t *testing.T) {
	r := support.Setup(t)
	t.Cleanup(r.Close)
	calls := 0
	worker, id := setupWebhookCleanupWorker(t, r, func(ctx core.WebhookHandlerContext) error {
		calls++
		if calls == 1 {
			return errors.New("GitHub permission denied")
		}
		return nil
	})
	require.NoError(t, database.Conn().Unscoped().Model(&models.Webhook{}).Where("id = ?", id).
		Update("configuration", datatypes.NewJSONType[any](models.FactoryConfigurationSyncWebhookConfiguration{Type: models.WebhookTypeFactoryConfigurationSync})).Error)
	logger := logrus.NewEntry(logrus.New())
	require.Error(t, worker.LockAndProcessWebhook(logger, models.Webhook{ID: id}))
	var retained models.Webhook
	require.NoError(t, database.Conn().Unscoped().First(&retained, id).Error)
	require.NoError(t, worker.LockAndProcessWebhook(logger, models.Webhook{ID: id}))
	assertWebhookHardDeleted(t, id)
	require.Equal(t, 2, calls)
}

func TestConfigurationSyncWebhookCleanupRecoversExpiredClaimWithoutHoldingLock(t *testing.T) {
	r := support.Setup(t)
	t.Cleanup(r.Close)
	logger := logrus.NewEntry(logrus.New())
	calls := 0
	var worker *WebhookCleanupWorker
	var id uuid.UUID
	worker, id = setupWebhookCleanupWorker(t, r, func(ctx core.WebhookHandlerContext) error {
		calls++
		// A provider call must leave the row available to other transactions.
		err := database.Conn().Transaction(func(tx *gorm.DB) error {
			return tx.Exec("SELECT id FROM webhooks WHERE id = ? FOR UPDATE NOWAIT", id).Error
		})
		require.NoError(t, err)
		if err != nil {
			return err
		}
		require.NoError(t, worker.LockAndProcessWebhook(logger, models.Webhook{ID: id}))
		return nil
	})
	require.NoError(t, database.Conn().Unscoped().Model(&models.Webhook{}).Where("id = ?", id).
		Updates(map[string]any{
			"configuration": datatypes.NewJSONType[any](models.FactoryConfigurationSyncWebhookConfiguration{Type: models.WebhookTypeFactoryConfigurationSync}),
			"state":         models.WebhookStateProvisioning,
			"updated_at":    time.Now().Add(-3 * time.Minute),
		}).Error)

	require.NoError(t, worker.LockAndProcessWebhook(logger, models.Webhook{ID: id}))
	assertWebhookHardDeleted(t, id)
	require.Equal(t, 1, calls)
}

func TestConfigurationSyncWebhookCleanupPreservesReplacementClaim(t *testing.T) {
	for _, cleanupErr := range []error{nil, errors.New("provider unavailable")} {
		t.Run(fmt.Sprint(cleanupErr), func(t *testing.T) {
			r := support.Setup(t)
			t.Cleanup(r.Close)
			var id uuid.UUID
			var replacement models.Webhook
			worker, webhookID := setupWebhookCleanupWorker(t, r, func(ctx core.WebhookHandlerContext) error {
				// Simulate another worker reclaiming the lease after this attempt stalls.
				err := database.Conn().Transaction(func(tx *gorm.DB) error {
					if err := tx.Exec("SET LOCAL lock_timeout = '1s'").Error; err != nil {
						return err
					}
					return tx.Unscoped().Model(&models.Webhook{}).Where("id = ?", id).
						Update("updated_at", time.Now().Add(time.Minute)).Error
				})
				require.NoError(t, err)
				require.NoError(t, database.Conn().Unscoped().First(&replacement, id).Error)
				return cleanupErr
			})
			id = webhookID
			require.NoError(t, database.Conn().Unscoped().Model(&models.Webhook{}).Where("id = ?", id).
				Update("configuration", datatypes.NewJSONType[any](models.FactoryConfigurationSyncWebhookConfiguration{Type: models.WebhookTypeFactoryConfigurationSync})).Error)
			err := worker.LockAndProcessWebhook(logrus.NewEntry(logrus.New()), models.Webhook{ID: id})
			require.ErrorIs(t, err, cleanupErr)
			var stored models.Webhook
			require.NoError(t, database.Conn().Unscoped().First(&stored, id).Error)
			require.Equal(t, replacement, stored)
		})
	}
}

func Test__WebhookCleanupWorker_DeletesUnregisteredWebhookWithoutProviderCleanup(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	cleanupCalls := 0
	worker, webhookID := setupWebhookCleanupWorker(t, r, func(ctx core.WebhookHandlerContext) error {
		cleanupCalls++
		return nil
	})
	delete(r.Registry.Integrations, "dummy")

	require.NoError(t, worker.LockAndProcessWebhook(logrus.NewEntry(logrus.New()), models.Webhook{ID: webhookID}))

	assertWebhookHardDeleted(t, webhookID)
	assert.Zero(t, cleanupCalls)
}

func Test__WebhookCleanupWorker_PreservesWebhookWithMissingRegisteredHandler(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	worker, webhookID := setupWebhookCleanupWorker(t, r, nil)
	delete(r.Registry.WebhookHandlers, "dummy")
	var before models.Webhook
	require.NoError(t, database.Conn().Unscoped().First(&before, webhookID).Error)

	require.Error(t, worker.LockAndProcessWebhook(logrus.NewEntry(logrus.New()), before))

	var after models.Webhook
	require.NoError(t, database.Conn().Unscoped().First(&after, webhookID).Error)
	assert.Equal(t, before, after)
}

func Test__WebhookCleanupWorker_PreservesActiveUnregisteredWebhook(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	worker, webhookID := setupWebhookCleanupWorker(t, r, nil)
	delete(r.Registry.Integrations, "dummy")
	var stale models.Webhook
	require.NoError(t, database.Conn().Unscoped().First(&stale, webhookID).Error)
	require.NoError(t, database.Conn().Unscoped().Model(&models.Webhook{}).
		Where("id = ?", webhookID).
		Update("deleted_at", nil).Error)
	var before models.Webhook
	require.NoError(t, database.Conn().First(&before, webhookID).Error)

	require.NoError(t, worker.LockAndProcessWebhook(logrus.NewEntry(logrus.New()), stale))

	var after models.Webhook
	require.NoError(t, database.Conn().First(&after, webhookID).Error)
	assert.Equal(t, before, after)
}

func Test__WebhookCleanupWorker_PersistsIntegrationMetadataClearedByCleanup(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	logger := logrus.NewEntry(logrus.New())
	worker, webhookID := setupWebhookCleanupWorker(t, r, func(ctx core.WebhookHandlerContext) error {
		ctx.Integration.SetMetadata(map[string]any{})
		return nil
	})

	integrationID := integrationIDForWebhook(t, webhookID)
	require.NoError(t, database.Conn().Model(&models.Integration{}).
		Where("id = ?", integrationID).
		Update("metadata", datatypes.NewJSONType(map[string]any{"webhookId": 34})).Error)

	require.NoError(t, worker.LockAndProcessWebhook(logger, models.Webhook{ID: webhookID}))

	var stored models.Integration
	require.NoError(t, database.Conn().Where("id = ?", integrationID).First(&stored).Error)
	assert.NotContains(t, stored.Metadata.Data(), "webhookId")
}

func integrationIDForWebhook(t *testing.T, webhookID uuid.UUID) uuid.UUID {
	t.Helper()

	var webhook models.Webhook
	require.NoError(t, database.Conn().Unscoped().Where("id = ?", webhookID).First(&webhook).Error)
	require.NotNil(t, webhook.AppInstallationID)
	return *webhook.AppInstallationID
}

func setupWebhookCleanupWorker(
	t *testing.T,
	r *support.ResourceRegistry,
	cleanupFunc func(ctx core.WebhookHandlerContext) error,
) (*WebhookCleanupWorker, uuid.UUID) {
	t.Helper()

	r.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{})
	r.Registry.WebhookHandlers["dummy"] = impl.NewDummyWebhookHandler(impl.DummyWebhookHandlerOptions{
		CleanupFunc: cleanupFunc,
	})

	integration, err := models.CreateIntegration(
		uuid.New(),
		r.Organization.ID,
		"dummy",
		support.RandomName("integration"),
		nil,
	)
	require.NoError(t, err)

	now := time.Now()
	webhook := models.Webhook{
		ID:                uuid.New(),
		State:             models.WebhookStateReady,
		Secret:            []byte("encrypted-secret"),
		AppInstallationID: &integration.ID,
		RetryCount:        3,
		MaxRetries:        3,
		CreatedAt:         &now,
	}
	require.NoError(t, database.Conn().Create(&webhook).Error)
	require.NoError(t, database.Conn().Delete(&webhook).Error)

	return NewWebhookCleanupWorker(r.Encryptor, r.Registry, "https://example.com"), webhook.ID
}

func assertWebhookHardDeleted(t *testing.T, webhookID uuid.UUID) {
	t.Helper()

	var webhook models.Webhook
	err := database.Conn().
		Unscoped().
		Where("id = ?", webhookID).
		First(&webhook).
		Error
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}
