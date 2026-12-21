package models

import (
	"errors"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrAssignmentRotationUnavailable = errors.New("no eligible assignment rotation member")

type FactoryAssignmentRotation struct {
	FactoryID uuid.UUID `gorm:"primaryKey"`
	Purpose   string    `gorm:"primaryKey"`
	MemberIDs datatypes.JSONSlice[uuid.UUID]
	Cursor    int64
}

func FindFactoryAssignmentRotation(tx *gorm.DB, factoryID uuid.UUID, purpose string) (*FactoryAssignmentRotation, error) {
	var rotation FactoryAssignmentRotation
	err := tx.Where("factory_id = ? AND purpose = ?", factoryID, purpose).First(&rotation).Error
	if err != nil {
		return nil, err
	}
	return &rotation, nil
}

// SaveFactoryAssignmentRotation preserves the next turn when settings change.
func SaveFactoryAssignmentRotation(tx *gorm.DB, factoryID uuid.UUID, purpose string, members []uuid.UUID) error {
	if members == nil {
		members = []uuid.UUID{}
	}
	rotation := FactoryAssignmentRotation{
		FactoryID: factoryID, Purpose: purpose, MemberIDs: datatypes.NewJSONSlice(members),
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "factory_id"}, {Name: "purpose"}},
		DoUpdates: clause.AssignmentColumns([]string{"member_ids"}),
	}).Create(&rotation).Error
}

// NextAssignee advances the rotation using the consumer's eligibility rules.
// The caller must persist the assignment in the same transaction.
func (r *FactoryAssignmentRotation) NextAssignee(tx *gorm.DB, eligible func(uuid.UUID) (bool, error)) (uuid.UUID, error) {
	var ownerID uuid.UUID
	err := tx.Transaction(func(tx *gorm.DB) error {
		var current FactoryAssignmentRotation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("factory_id = ? AND purpose = ?", r.FactoryID, r.Purpose).First(&current).Error; err != nil {
			return err
		}
		if len(current.MemberIDs) == 0 {
			return ErrAssignmentRotationUnavailable
		}
		start := current.Cursor % int64(len(current.MemberIDs))
		for offset := range current.MemberIDs {
			index := (start + int64(offset)) % int64(len(current.MemberIDs))
			id := current.MemberIDs[index]
			if id == uuid.Nil {
				continue
			}
			available, err := eligible(id)
			if err != nil {
				return err
			}
			if !available {
				continue
			}
			if err := tx.Model(&current).Update("cursor", (index+1)%int64(len(current.MemberIDs))).Error; err != nil {
				return err
			}
			ownerID = id
			return nil
		}
		return ErrAssignmentRotationUnavailable
	})
	return ownerID, err
}
