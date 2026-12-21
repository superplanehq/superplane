package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/crypto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const WebhookTypeFactoryConfigurationSync = "factory_configuration_sync"

type FactoryConfigurationSyncWebhookConfiguration struct {
	Type                   string   `json:"type"`
	Provider               string   `json:"provider,omitempty"`
	InstallationExternalID string   `json:"installationExternalID,omitempty" mapstructure:"installationExternalID"`
	RepositoryExternalID   string   `json:"repositoryExternalID,omitempty" mapstructure:"repositoryExternalID"`
	EventTypes             []string `json:"eventTypes,omitempty"`
	InstallationID         int64    `json:"installationID"`
	RepositoryID           int64    `json:"repositoryID"`
	Repository             string   `json:"repository"`
	EventType              string   `json:"eventType"`
}

func (w *Webhook) ConfigurationSyncConfig() (FactoryConfigurationSyncWebhookConfiguration, error) {
	var config FactoryConfigurationSyncWebhookConfiguration
	raw, err := json.Marshal(w.Configuration.Data())
	if err != nil {
		return config, err
	}
	err = json.Unmarshal(raw, &config)
	return config, err
}

func (w *Webhook) IsConfigurationSync() bool {
	config, err := w.ConfigurationSyncConfig()
	return err == nil && config.Type == WebhookTypeFactoryConfigurationSync
}

// EnsureFactoryConfigurationSyncWebhook shares one hook across branches and
// workspaces. Its caller must bind encryption to the source transaction.
func EnsureFactoryConfigurationSyncWebhook(ctx context.Context, tx *gorm.DB, encryptor crypto.Encryptor, source *FactoryConfigurationSource) (*Webhook, error) {
	if err := lockConfigurationSyncBinding(tx, source.IntegrationID); err != nil {
		return nil, err
	}
	hook, err := FindFactoryConfigurationSyncWebhook(tx, source)
	if err == nil {
		if err := hook.RetrySetup(tx); err != nil {
			return nil, err
		}
		return hook, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	id := uuid.New()
	_, encrypted, err := crypto.NewRandomKey(ctx, encryptor, id.String())
	if err != nil {
		return nil, err
	}
	now := time.Now()
	hook = &Webhook{
		ID: id, State: WebhookStatePending, Secret: encrypted,
		AppInstallationID: &source.IntegrationID, OrganizationID: &source.OrganizationID,
		Configuration: datatypes.NewJSONType[any](FactoryConfigurationSyncWebhookConfiguration{
			Provider: source.ProviderName(), InstallationExternalID: source.InstallationExternalID, RepositoryExternalID: source.RepositoryExternalID, EventTypes: configurationSyncEventTypes(source), Type: WebhookTypeFactoryConfigurationSync, InstallationID: source.InstallationID,
			RepositoryID: source.RepositoryID, Repository: source.Repository, EventType: "push",
		}),
		Metadata: datatypes.NewJSONType[any](map[string]any{}), CreatedAt: &now, UpdatedAt: &now,
	}
	return hook, hook.Create(tx)
}

func FindFactoryConfigurationSyncWebhook(tx *gorm.DB, source *FactoryConfigurationSource) (*Webhook, error) {
	var hook Webhook
	err := configurationSyncWebhooks(tx).
		Where("app_installation_id = ? AND organization_id = ?", source.IntegrationID, source.OrganizationID).
		Where("configuration->>'repositoryID' = ?", fmt.Sprint(source.RepositoryID)).
		Where("COALESCE(configuration->>'repositoryExternalID', '') = ?", source.RepositoryExternalID).
		First(&hook).Error
	return &hook, err
}

// ListFactoryConfigurationSyncWebhooks returns hooks by workspace ID in one query.
func ListFactoryConfigurationSyncWebhooks(tx *gorm.DB, sources []FactoryConfigurationSource) (map[uuid.UUID]*Webhook, error) {
	byFactory := make(map[uuid.UUID]*Webhook, len(sources))
	integrationIDs := make([]uuid.UUID, 0, len(sources))
	for _, source := range sources {
		if source.Enabled {
			integrationIDs = append(integrationIDs, source.IntegrationID)
		}
	}
	if len(integrationIDs) == 0 {
		return byFactory, nil
	}
	var hooks []Webhook
	if err := configurationSyncWebhooks(tx).Where("app_installation_id IN ?", integrationIDs).Find(&hooks).Error; err != nil {
		return nil, err
	}
	type repositoryKey struct {
		organization uuid.UUID
		integration  uuid.UUID
		repository   int64
		external     string
	}
	byRepository := make(map[repositoryKey]*Webhook, len(hooks))
	for i := range hooks {
		hook := &hooks[i]
		config, err := hook.ConfigurationSyncConfig()
		if err != nil {
			return nil, err
		}
		if hook.OrganizationID != nil && hook.AppInstallationID != nil {
			byRepository[repositoryKey{*hook.OrganizationID, *hook.AppInstallationID, config.RepositoryID, config.RepositoryExternalID}] = hook
		}
	}
	for _, source := range sources {
		byFactory[source.FactoryID] = byRepository[repositoryKey{source.OrganizationID, source.IntegrationID, source.RepositoryID, source.RepositoryExternalID}]
	}
	return byFactory, nil
}

// RetireUnusedFactoryConfigurationSyncWebhooks keeps cleanup metadata after the
// last source grant is removed. The provisioner finishes any active remote call.
func RetireUnusedFactoryConfigurationSyncWebhooks(tx *gorm.DB, integrationID uuid.UUID) error {
	if err := lockConfigurationSyncBinding(tx, integrationID); err != nil {
		return err
	}
	return configurationSyncWebhooks(tx).
		Where("app_installation_id = ?", integrationID).
		Where("NOT EXISTS (SELECT 1 FROM factory_configuration_sources AS source JOIN factories ON factories.id = source.factory_id AND factories.organization_id = source.organization_id WHERE source.enabled = TRUE AND factories.deleted_at IS NULL AND source.integration_id = webhooks.app_installation_id AND source.organization_id = webhooks.organization_id AND source.repository_id::text = webhooks.configuration->>'repositoryID' AND source.repository_external_id = COALESCE(webhooks.configuration->>'repositoryExternalID', ''))").
		Delete(&Webhook{}).Error
}

func configurationSyncWebhooks(tx *gorm.DB) *gorm.DB {
	return tx.Model(&Webhook{}).Where("configuration->>'type' = ?", WebhookTypeFactoryConfigurationSync)
}

func lockConfigurationSyncBinding(tx *gorm.DB, integrationID uuid.UUID) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", fmt.Sprintf("vcs-provider-binding-repositories:%s", integrationID)).Error
}

func configurationSyncEventTypes(source *FactoryConfigurationSource) []string {
	if source.ProviderName() == ProviderBitbucket {
		return []string{"repo:push"}
	}
	return nil
}
