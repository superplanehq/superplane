package models

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/datatypes"
)

func TestConfigurationPushWaitsForWorkspaceWithoutBlockingHookRetirement(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceGrantFixture(t)
	db := database.DB(t.Context())
	hook := &Webhook{ID: uuid.New(), State: WebhookStateReady, Secret: []byte("test-secret"), OrganizationID: &source.OrganizationID, AppInstallationID: &source.IntegrationID,
		Configuration: datatypes.NewJSONType[any](FactoryConfigurationSyncWebhookConfiguration{Type: WebhookTypeFactoryConfigurationSync, InstallationID: source.InstallationID, RepositoryID: source.RepositoryID, Repository: source.Repository})}
	require.NoError(t, db.Create(hook).Error)
	edit := db.Begin()
	require.NoError(t, edit.Error)
	defer edit.Rollback()
	require.NoError(t, (&Factory{ID: source.FactoryID, OrganizationID: source.OrganizationID}).LockForUpdate(edit))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	delivery := db.WithContext(ctx).Begin()
	require.NoError(t, delivery.Error)
	defer delivery.Rollback()
	var pid int
	require.NoError(t, delivery.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	done := make(chan struct{})
	var deliveryErr error
	var updated []uuid.UUID
	go func() {
		defer close(done)
		updated, deliveryErr = EnqueueFactoryConfigurationWebhookDelivery(delivery, hook, source.Branch, "delivery-1", time.Now())
		if deliveryErr != nil {
			return
		}
		deliveryErr = delivery.Commit().Error
	}()
	t.Cleanup(func() { edit.Rollback(); cancel(); <-done })
	require.Eventually(t, func() bool {
		var waiting bool
		err := db.Raw("SELECT cardinality(pg_blocking_pids(?)) > 0", pid).Scan(&waiting).Error
		return err == nil && waiting
	}, time.Second, 10*time.Millisecond)
	require.NoError(t, edit.Exec("SET LOCAL lock_timeout = '200ms'").Error)
	// Retirement must still acquire the hook while the push waits for this edit.
	_, err := LockUnscopedWebhook(edit, hook.ID)
	require.NoError(t, err)
	require.NoError(t, source.Disable(edit, time.Now()))
	require.NoError(t, edit.Commit().Error)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("delivery did not finish after the edit committed")
	}
	require.NoError(t, deliveryErr)
	require.Empty(t, updated, "the push must not report a source disabled while it waited for the workspace lock")
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	require.False(t, stored.Enabled)
	require.Nil(t, stored.RunAt)
}

func TestConfigurationWebhookDeliveryCleanupKeepsRecentReceiptsAndLimitsBatch(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceGrantFixture(t)
	db := database.DB(t.Context())
	hook := &Webhook{ID: uuid.New(), State: WebhookStateReady, Secret: []byte("test-secret"), OrganizationID: &source.OrganizationID, AppInstallationID: &source.IntegrationID,
		Configuration: datatypes.NewJSONType[any](FactoryConfigurationSyncWebhookConfiguration{Type: WebhookTypeFactoryConfigurationSync, InstallationID: source.InstallationID, RepositoryID: source.RepositoryID, Repository: source.Repository})}
	require.NoError(t, db.Create(hook).Error)
	now := time.Now().UTC().Truncate(time.Microsecond)
	cutoff := now.Add(-30 * 24 * time.Hour)
	for _, receipt := range []FactoryConfigurationWebhookDelivery{
		{WebhookID: hook.ID, Delivery: "oldest", CreatedAt: cutoff.Add(-2 * time.Hour)},
		{WebhookID: hook.ID, Delivery: "expired", CreatedAt: cutoff.Add(-time.Hour)},
		{WebhookID: hook.ID, Delivery: "boundary", CreatedAt: cutoff},
	} {
		_, err := EnqueueFactoryConfigurationWebhookDelivery(db, hook, source.Branch, receipt.Delivery, receipt.CreatedAt)
		require.NoError(t, err)
	}
	require.NoError(t, DeleteExpiredFactoryConfigurationWebhookDeliveries(db, cutoff, 1))
	var receipts []FactoryConfigurationWebhookDelivery
	require.NoError(t, db.Order("created_at").Find(&receipts).Error)
	require.Len(t, receipts, 2)
	require.Equal(t, "expired", receipts[0].Delivery)
	require.NoError(t, DeleteExpiredFactoryConfigurationWebhookDeliveries(db, cutoff, 1))
	require.NoError(t, DeleteExpiredFactoryConfigurationWebhookDeliveries(db, cutoff, 1))
	require.NoError(t, db.Find(&receipts).Error)
	require.Len(t, receipts, 1)
	require.Equal(t, "boundary", receipts[0].Delivery)
	// A retained receipt still prevents a duplicate push from changing the queue.
	require.NoError(t, source.Disable(db, now))
	require.NoError(t, source.SaveConfiguration(db, now))
	_, err := EnqueueFactoryConfigurationWebhookDelivery(db, hook, source.Branch, "boundary", now)
	require.NoError(t, err)
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	require.Equal(t, FactoryConfigurationSyncTriggerConfigure, stored.Trigger)
}
