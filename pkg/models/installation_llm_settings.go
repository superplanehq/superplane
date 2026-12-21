package models

import (
	"errors"
	"time"

	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const installationLLMSettingsID = 1

var ErrHostedDefaultWouldDisableClaude = errors.New("the hosted default would disable Claude subscriptions in existing workspaces")
var ErrHostedDefaultWouldDisableCursor = errors.New("the hosted default would disable Grok Build subscriptions in existing workspaces")

// InstallationLLMSettings is the singleton hosted-provider selection policy.
// Billing policy shares its table and owns separate columns.
type InstallationLLMSettings struct {
	ID                    int `gorm:"primary_key"`
	DefaultHostedProvider *string
	DefaultHostedModel    *string
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

func (InstallationLLMSettings) TableName() string {
	return "installation_llm_settings"
}

func GetInstallationLLMSettings(tx *gorm.DB) (*InstallationLLMSettings, error) {
	return findOrCreateInstallationLLMSettings(tx)
}

func UpdateInstallationLLMSettings(tx *gorm.DB, settings InstallationLLMSettings) (*InstallationLLMSettings, error) {
	defaultModel, err := NormalizeDefaultHostedLLMModel(stringValue(settings.DefaultHostedProvider), stringValue(settings.DefaultHostedModel))
	if err != nil {
		return nil, err
	}
	var saved *InstallationLLMSettings
	err = tx.Transaction(func(tx *gorm.DB) error {
		// Onboarding holds a shared lock on this row until it saves the workspace.
		current, err := findOrCreateInstallationLLMSettings(tx.Clauses(clause.Locking{Strength: "UPDATE"}))
		if err != nil {
			return err
		}
		if err := AssertDefaultHostedLLMModelAllowed(tx, defaultModel); err != nil {
			return err
		}
		if defaultModel.IsSet() && !InstallationDefaultHostedLLMModel(current).IsSet() {
			if err := checkHostedDefaultClaudeAccess(tx); err != nil {
				return err
			}
			if err := checkHostedDefaultCursorAccess(tx); err != nil {
				return err
			}
		}
		now := time.Now()
		provider, model := stringPointer(defaultModel.Provider), stringPointer(defaultModel.Model)
		if err := tx.Model(current).Updates(map[string]any{
			"default_hosted_provider": provider, "default_hosted_model": model, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		current.DefaultHostedProvider, current.DefaultHostedModel, current.UpdatedAt = provider, model, now
		saved = current
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func checkHostedDefaultClaudeAccess(tx *gorm.DB) error {
	if features.IsReleased(features.FeatureClaudeCodeBYOS) {
		return nil
	}
	workspaces := tx.Model(&Factory{}).Select("1").
		Joins("JOIN organizations ON organizations.id = factories.organization_id AND organizations.deleted_at IS NULL").
		Where("factories.onboarding_completed_at IS NOT NULL").
		Where("factories.onboarding_config->>'codex_subscription' = 'true'").
		Where("factories.onboarding_config->>'subscription_provider' = ?", SubscriptionProviderClaude).
		Where("NOT COALESCE(jsonb_exists(organizations.enabled_experimental_features, ?), false)", features.FeatureClaudeCodeBYOS)
	var blocked bool
	if err := tx.Raw("SELECT EXISTS (?)", workspaces).Scan(&blocked).Error; err != nil {
		return err
	}
	if blocked {
		return ErrHostedDefaultWouldDisableClaude
	}
	return nil
}

func checkHostedDefaultCursorAccess(tx *gorm.DB) error {
	if features.IsReleased(features.FeatureCursor) {
		return nil
	}
	workspaces := tx.Model(&Factory{}).Select("1").
		Joins("JOIN organizations ON organizations.id = factories.organization_id AND organizations.deleted_at IS NULL").
		Where("factories.onboarding_completed_at IS NOT NULL").
		Where("factories.onboarding_config->>'codex_subscription' = 'true'").
		Where("factories.onboarding_config->>'subscription_provider' = ?", SubscriptionProviderCursor).
		Where("NOT COALESCE(jsonb_exists(organizations.enabled_experimental_features, ?), false)", features.FeatureCursor)
	var blocked bool
	if err := tx.Raw("SELECT EXISTS (?)", workspaces).Scan(&blocked).Error; err != nil {
		return err
	}
	if blocked {
		return ErrHostedDefaultWouldDisableCursor
	}
	return nil
}

func findOrCreateInstallationLLMSettings(tx *gorm.DB) (*InstallationLLMSettings, error) {
	var settings InstallationLLMSettings
	err := tx.Where("id = ?", installationLLMSettingsID).First(&settings).Error
	if err == nil {
		return &settings, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// Billing creates the shared row with the existing singleton defaults.
	// Database defaults can differ from the application defaults on older installs.
	if _, err := billing.GetInstallationSettings(tx); err != nil {
		return nil, err
	}
	if err := tx.Where("id = ?", installationLLMSettingsID).First(&settings).Error; err != nil {
		return nil, err
	}
	return &settings, nil
}
