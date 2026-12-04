package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type FactoryRunFailureNotification struct {
	RunID          uuid.UUID `gorm:"primaryKey"`
	WorkOrderID    uuid.UUID `gorm:"primaryKey"`
	OrganizationID uuid.UUID
	FactoryID      uuid.UUID
	AutomationName string
	NextAttemptAt  time.Time
}

func CreateFactoryRunFailureNotifications(tx *gorm.DB, notifications []FactoryRunFailureNotification) error {
	if len(notifications) == 0 {
		return nil
	}
	return tx.Create(&notifications).Error
}

func LockNextFactoryRunFailureNotification(tx *gorm.DB, dueAt time.Time) (*FactoryRunFailureNotification, error) {
	var notification FactoryRunFailureNotification
	err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Where("next_attempt_at <= ?", dueAt).
		Order("next_attempt_at, run_id, work_order_id").
		Take(&notification).Error
	if err != nil {
		return nil, err
	}
	return &notification, nil
}

func (n *FactoryRunFailureNotification) RetryAt(tx *gorm.DB, nextAttemptAt time.Time) error {
	return tx.Model(n).Update("next_attempt_at", nextAttemptAt).Error
}

func (n *FactoryRunFailureNotification) Delete(tx *gorm.DB) error {
	return tx.Delete(n).Error
}
