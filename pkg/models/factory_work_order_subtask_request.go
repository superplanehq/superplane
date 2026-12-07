package models

import (
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Keep the original child identity if the Planning agent repeats an approved creation request.
type factoryWorkOrderSubtaskRequest struct {
	ParentOrderID uuid.UUID `gorm:"primaryKey"`
	RequestKey    string    `gorm:"primaryKey"`
	ChildOrderID  uuid.UUID
}

func (f *Factory) FindRequestedSubtask(tx *gorm.DB, parentID uuid.UUID, key string) (*FactoryWorkOrder, error) {
	var request factoryWorkOrderSubtaskRequest
	err := tx.Where("parent_order_id = ? AND request_key = ?", parentID, key).First(&request).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return f.FindWorkOrder(tx, request.ChildOrderID)
}

func (o *FactoryWorkOrder) RecordSubtaskRequest(tx *gorm.DB, key string, childID uuid.UUID) error {
	return tx.Create(&factoryWorkOrderSubtaskRequest{ParentOrderID: o.ID, RequestKey: key, ChildOrderID: childID}).Error
}
