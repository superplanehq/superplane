package models

import (
	"fmt"
	"time"

	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const FactoryConfigurationSyncTriggerWebhookReady = "webhook_ready"

func EnqueueFactoryConfigurationSyncForWebhook(tx *gorm.DB, webhook *Webhook) error {
	selection, err := configurationWebhookSources(tx, webhook)
	if err != nil {
		return err
	}
	return enqueueFactoryConfigurationSources(tx, selection, FactoryConfigurationSyncTriggerWebhookReady, time.Now())
}

func EnqueueFactoryConfigurationWebhookPush(tx *gorm.DB, webhook *Webhook, branch string, now time.Time) error {
	selection, err := configurationWebhookSources(tx, webhook)
	if err != nil {
		return err
	}
	return enqueueFactoryConfigurationSources(tx, selection.Where("branch = ?", branch), FactoryConfigurationSyncTriggerPush, now)
}

func configurationWebhookSources(tx *gorm.DB, webhook *Webhook) (*gorm.DB, error) {
	config, err := webhook.ConfigurationSyncConfig()
	if err != nil {
		return nil, err
	}
	if !webhook.IsConfigurationSync() || webhook.OrganizationID == nil || webhook.AppInstallationID == nil || config.InstallationID <= 0 || config.RepositoryID <= 0 {
		return nil, fmt.Errorf("invalid configuration sync webhook")
	}
	return tx.Model(&FactoryConfigurationSource{}).
		Where("enabled = TRUE AND organization_id = ? AND integration_id = ? AND installation_id = ? AND repository_id = ?", *webhook.OrganizationID, *webhook.AppInstallationID, config.InstallationID, config.RepositoryID).
		Where("EXISTS (SELECT 1 FROM webhooks WHERE id = ? AND deleted_at IS NULL)", webhook.ID).
		Where("EXISTS (SELECT 1 FROM app_installations WHERE id = ? AND organization_id = ? AND deleted_at IS NULL)", *webhook.AppInstallationID, *webhook.OrganizationID).
		Where("EXISTS (SELECT 1 FROM organizations WHERE id = ? AND deleted_at IS NULL)", *webhook.OrganizationID), nil
}

func enqueueFactoryConfigurationSources(tx, selection *gorm.DB, trigger string, now time.Time) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		// Match source edits and worker claims: lock workspaces before sources.
		var factoryIDs []string
		err := tx.Model(&Factory{}).
			Where("id IN (?)", selection.Select("factory_id")).
			Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).
			Pluck("id", &factoryIDs).Error
		if err != nil || len(factoryIDs) == 0 {
			return err
		}
		// Recheck selection after waiting for workspace locks.
		return tx.Model(&FactoryConfigurationSource{}).
			Where("factory_id IN (?)", selection.Select("factory_id")).
			Where("factory_id = ANY(?::uuid[])", pq.Array(factoryIDs)).
			Updates(map[string]any{
				"run_at":  gorm.Expr("LEAST(run_at, ?)", now),
				"trigger": trigger, "initiating_user_id": nil, "retry_count": 0,
				"status":     gorm.Expr("CASE WHEN claim_expires_at > ? THEN status ELSE ? END", now, FactoryConfigurationSyncStatusPending),
				"updated_at": now,
			}).Error
	})
}
