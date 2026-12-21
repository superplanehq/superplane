package models

import (
	"fmt"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// FactoryConfigurationAutomation keeps manifest identity, binding, and supplied
// inputs independent of the generated canvas.
type FactoryConfigurationAutomation struct {
	OrganizationID uuid.UUID
	FactoryID      uuid.UUID `gorm:"primaryKey"`
	LineID         uuid.UUID `gorm:"primaryKey"`
	StageKey       string    `gorm:"primaryKey"`
	ManifestID     string    `gorm:"primaryKey"`
	CanvasID       uuid.UUID
	Binding        datatypes.JSONMap
	SuppliedInputs datatypes.JSONMap `gorm:"default:'{}'"`
}

func (FactoryConfigurationAutomation) TableName() string {
	return "factory_configuration_automations"
}

func (a *FactoryConfigurationAutomation) Save(tx *gorm.DB) error {
	if err := validateConfigurationID(a.ManifestID); err != nil {
		return err
	}
	return tx.Transaction(func(tx *gorm.DB) error {
		factory := &Factory{ID: a.FactoryID, OrganizationID: a.OrganizationID}
		if err := factory.LockForUpdate(tx); err != nil {
			return err
		}
		var canvas Canvas
		if err := tx.Where("id = ? AND organization_id = ? AND factory_id = ?", a.CanvasID, a.OrganizationID, a.FactoryID).First(&canvas).Error; err != nil {
			return err
		}
		if _, err := factory.FindLine(tx, a.LineID); err != nil {
			return err
		}
		if err := removeDeletedFactoryConfigurationAutomations(tx, a.FactoryID); err != nil {
			return err
		}
		var existing []FactoryConfigurationAutomation
		if err := tx.Where("factory_id = ? AND (manifest_id = ? OR canvas_id = ?)", a.FactoryID, a.ManifestID, a.CanvasID).Find(&existing).Error; err != nil {
			return err
		}
		for _, owner := range existing {
			if owner.CanvasID != a.CanvasID {
				return fmt.Errorf("automation ID %q is already used in this workspace", a.ManifestID)
			}
			if owner.ManifestID != a.ManifestID {
				return fmt.Errorf("automation already has public ID %q", owner.ManifestID)
			}
			if a.Binding == nil {
				a.Binding = owner.Binding
			}
			if a.SuppliedInputs == nil {
				a.SuppliedInputs = owner.SuppliedInputs
			}
		}
		if a.Binding == nil {
			a.Binding = datatypes.JSONMap{}
		}
		if a.SuppliedInputs == nil {
			a.SuppliedInputs = datatypes.JSONMap{}
		}
		if err := tx.Where("factory_id = ? AND canvas_id = ?", a.FactoryID, a.CanvasID).Delete(&FactoryConfigurationAutomation{}).Error; err != nil {
			return err
		}
		return tx.Create(a).Error
	})
}

func ListFactoryConfigurationAutomations(tx *gorm.DB, organizationID, factoryID uuid.UUID) ([]FactoryConfigurationAutomation, error) {
	var records []FactoryConfigurationAutomation
	query := tx.Where("organization_id = ? AND factory_id = ?", organizationID, factoryID)
	err := query.Order("line_id, stage_key, manifest_id").Find(&records).Error
	return records, err
}

func FindFactoryConfigurationAutomationByCanvas(tx *gorm.DB, canvasID uuid.UUID) (*FactoryConfigurationAutomation, error) {
	var record FactoryConfigurationAutomation
	err := tx.Where("canvas_id = ?", canvasID).Order("line_id, stage_key, manifest_id").First(&record).Error
	return &record, err
}

func removeDeletedFactoryConfigurationAutomations(tx *gorm.DB, factoryID uuid.UUID) error {
	deleted := tx.Unscoped().Model(&Canvas{}).Select("id").Where("factory_id = ? AND deleted_at IS NOT NULL", factoryID)
	return tx.Where("factory_id = ? AND canvas_id IN (?)", factoryID, deleted).Delete(&FactoryConfigurationAutomation{}).Error
}
