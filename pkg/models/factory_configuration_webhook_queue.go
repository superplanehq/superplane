package models

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const FactoryConfigurationSyncTriggerWebhookReady = "webhook_ready"

type FactoryConfigurationWebhookDelivery struct {
	WebhookID uuid.UUID `gorm:"primaryKey"`
	Delivery  string    `gorm:"primaryKey"`
	CreatedAt time.Time
}

func ListFactoryIDsForConfigurationWebhook(db *gorm.DB, webhook *Webhook) ([]uuid.UUID, error) {
	selection, err := configurationWebhookSources(db, webhook)
	if err != nil {
		return nil, err
	}
	var factoryIDs []uuid.UUID
	err = selection.Pluck("factory_id", &factoryIDs).Error
	return factoryIDs, err
}

func EnqueueFactoryConfigurationSyncForWebhook(tx *gorm.DB, webhook *Webhook) error {
	selection, err := configurationWebhookSources(tx, webhook)
	if err != nil {
		return err
	}
	_, err = enqueueFactoryConfigurationSources(tx, selection, FactoryConfigurationSyncTriggerWebhookReady, time.Now(), nil)
	return err
}

// EnqueueFactoryConfigurationWebhookDelivery returns the workspaces updated by the push.
func EnqueueFactoryConfigurationWebhookDelivery(tx *gorm.DB, webhook *Webhook, branch, delivery string, now time.Time) ([]uuid.UUID, error) {
	selection, err := configurationWebhookSources(tx, webhook)
	if err != nil {
		return nil, err
	}
	var receipt *FactoryConfigurationWebhookDelivery
	if delivery != "" {
		receipt = &FactoryConfigurationWebhookDelivery{WebhookID: webhook.ID, Delivery: delivery, CreatedAt: now}
	}
	return enqueueFactoryConfigurationSources(tx, selection.Where("branch = ?", branch), FactoryConfigurationSyncTriggerPush, now, receipt)
}

// DeleteExpiredFactoryConfigurationWebhookDeliveries bounds receipt storage while
// retaining recent deliveries for duplicate suppression.
func DeleteExpiredFactoryConfigurationWebhookDeliveries(tx *gorm.DB, before time.Time, limit int) error {
	return tx.Exec(`
 DELETE FROM factory_configuration_webhook_deliveries
 WHERE (webhook_id, delivery) IN (
   SELECT webhook_id, delivery FROM factory_configuration_webhook_deliveries
   WHERE created_at < ? ORDER BY created_at
   LIMIT ? FOR UPDATE SKIP LOCKED
 )`, before, limit).Error
}

func configurationWebhookSources(tx *gorm.DB, webhook *Webhook) (*gorm.DB, error) {
	config, err := webhook.ConfigurationSyncConfig()
	if err != nil {
		return nil, err
	}
	if !webhook.IsConfigurationSync() || webhook.OrganizationID == nil || webhook.AppInstallationID == nil || (config.Provider != ProviderBitbucket && (config.InstallationID <= 0 || config.RepositoryID <= 0)) || (config.Provider == ProviderBitbucket && (config.InstallationExternalID == "" || config.RepositoryExternalID == "")) {
		return nil, fmt.Errorf("invalid configuration sync webhook")
	}
	provider := config.Provider
	if provider == "" {
		provider = ProviderGitHub
	}
	return tx.Model(&FactoryConfigurationSource{}).
		Where("enabled = TRUE AND organization_id = ? AND integration_id = ? AND installation_id = ? AND repository_id = ?", *webhook.OrganizationID, *webhook.AppInstallationID, config.InstallationID, config.RepositoryID).
		Where("provider = ? AND installation_external_id = ? AND repository_external_id = ?", provider, config.InstallationExternalID, config.RepositoryExternalID).
		Where("EXISTS (SELECT 1 FROM webhooks WHERE id = ? AND deleted_at IS NULL)", webhook.ID).
		Where("EXISTS (SELECT 1 FROM app_installations WHERE id = ? AND organization_id = ? AND deleted_at IS NULL)", *webhook.AppInstallationID, *webhook.OrganizationID).
		Where("EXISTS (SELECT 1 FROM organizations WHERE id = ? AND deleted_at IS NULL)", *webhook.OrganizationID), nil
}

func enqueueFactoryConfigurationSources(tx, selection *gorm.DB, trigger string, now time.Time, receipt *FactoryConfigurationWebhookDelivery) ([]uuid.UUID, error) {
	var updated []FactoryConfigurationSource
	err := tx.Transaction(func(tx *gorm.DB) error {
		// Match source edits and worker claims: lock workspaces before sources.
		var factoryIDs []string
		err := tx.Model(&Factory{}).
			Where("id IN (?)", selection.Select("factory_id")).
			Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).
			Pluck("id", &factoryIDs).Error
		if err != nil || len(factoryIDs) == 0 {
			return err
		}
		// The receipt's foreign key locks the hook. Acquire workspace locks first,
		// as source edits and webhook retirement do, to avoid a lock cycle.
		if receipt != nil {
			result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(receipt)
			if result.Error != nil || result.RowsAffected == 0 {
				return result.Error
			}
		}
		// Recheck selection after waiting for workspace locks.
		return tx.Model(&updated).
			Clauses(clause.Returning{Columns: []clause.Column{{Name: "factory_id"}}}).
			Where("factory_id IN (?)", selection.Select("factory_id")).
			Where("factory_id = ANY(?::uuid[])", pq.Array(factoryIDs)).
			Updates(map[string]any{
				"run_at":  gorm.Expr("LEAST(run_at, ?)", now),
				"trigger": trigger, "initiating_user_id": nil, "retry_count": 0,
				"status":     gorm.Expr("CASE WHEN claim_expires_at > ? THEN status ELSE ? END", now, FactoryConfigurationSyncStatusPending),
				"updated_at": now,
			}).Error
	})
	if err != nil {
		return nil, err
	}
	factoryIDs := make([]uuid.UUID, 0, len(updated))
	for _, source := range updated {
		factoryIDs = append(factoryIDs, source.FactoryID)
	}
	return factoryIDs, nil
}
