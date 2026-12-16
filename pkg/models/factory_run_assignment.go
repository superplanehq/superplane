package models

import (
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type FactoryRunAssignment struct {
	RunID         uuid.UUID `gorm:"primaryKey"`
	Purpose       string    `gorm:"primaryKey"`
	FactoryID     uuid.UUID
	OwnerUserID   uuid.UUID
	FirstTaskUsed bool
}

func (a *FactoryRunAssignment) TableName() string {
	return "factory_run_assignments"
}

func FindFactoryRunAssignment(tx *gorm.DB, runID uuid.UUID, purpose string) (*FactoryRunAssignment, error) {
	var assignment FactoryRunAssignment
	err := tx.Where("run_id = ? AND purpose = ?", runID, purpose).First(&assignment).Error
	if err != nil {
		return nil, err
	}
	return &assignment, nil
}

func (a *FactoryRunAssignment) Create(tx *gorm.DB) error {
	return tx.Create(a).Error
}

func (a *FactoryRunAssignment) MarkFirstTaskUsed(tx *gorm.DB) error {
	if err := tx.Model(a).Update("first_task_used", true).Error; err != nil {
		return err
	}
	a.FirstTaskUsed = true
	return nil
}
