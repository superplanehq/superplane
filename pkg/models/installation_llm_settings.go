package models

import (
	"errors"
	"time"

	"github.com/superplanehq/superplane/pkg/billing"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const installationLLMSettingsID = 1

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
