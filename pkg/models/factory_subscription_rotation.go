package models

import (
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const FactoryCodexAssignmentModeRoundRobin = "round_robin"

var (
	ErrFactoryCodexAssignmentModeInvalid    = errors.New("Select a valid Codex assignment mode")
	ErrFactoryCodexAssignmentMembersInvalid = errors.New("Select each workspace member once for the rotation")
)

func (f *Factory) UsesCodexRoundRobin() bool {
	config := f.OnboardingConfigValue()
	return config.CodexSubscription && config.CodexAssignmentMode == FactoryCodexAssignmentModeRoundRobin
}

// NextSubscriptionAssignee advances the shared workspace rotation. The caller
// must create the task or persist the run owner in the same transaction.
func (f *Factory) NextSubscriptionAssignee(tx *gorm.DB) (uuid.UUID, error) {
	var ownerID uuid.UUID
	err := tx.Transaction(func(tx *gorm.DB) error {
		if err := f.LockForUpdate(tx); err != nil {
			return err
		}
		members := f.OnboardingConfigValue().CodexAssignmentMemberIDs
		if !f.UsesCodexRoundRobin() || len(members) == 0 {
			return ErrSubscriptionOwnerInvalid
		}
		start := f.CodexAssignmentCursor % int64(len(members))
		for offset := range members {
			index := (start + int64(offset)) % int64(len(members))
			id, err := uuid.Parse(members[index])
			if err != nil || id == uuid.Nil {
				continue
			}
			eligible, err := SubscriptionOwnerEligible(tx, f.OrganizationID, f.ID, id)
			if err != nil {
				return err
			}
			if !eligible {
				continue
			}
			next := (index + 1) % int64(len(members))
			if err := tx.Model(f).Update("codex_assignment_cursor", next).Error; err != nil {
				return err
			}
			f.CodexAssignmentCursor = next
			ownerID = id
			return nil
		}
		return ErrSubscriptionOwnerInvalid
	})
	return ownerID, err
}
