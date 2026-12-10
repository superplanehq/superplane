package models

import (
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	FactoryCodexAssignmentModeRoundRobin = "round_robin"
	AssignmentPurposeCodexSubscription   = "codex_subscription"
)

var (
	ErrFactoryCodexAssignmentModeInvalid    = errors.New("Select a valid Codex assignment mode")
	ErrFactoryCodexAssignmentMembersInvalid = errors.New("Select each workspace member once for the rotation")
)

func (f *Factory) UsesSubscriptionRoundRobin() bool {
	config := f.OnboardingConfigValue()
	return config.SubscriptionProvider() != "" && config.CodexAssignmentMode == FactoryCodexAssignmentModeRoundRobin
}

// NextSubscriptionAssignee advances the shared workspace rotation. The caller
// must create the task or persist the run owner in the same transaction.
// Workers holding execution locks use nonblocking mode and retry a busy workspace.
func (f *Factory) NextSubscriptionAssignee(tx *gorm.DB, nonblocking bool) (uuid.UUID, error) {
	var ownerID uuid.UUID
	err := tx.Transaction(func(tx *gorm.DB) error {
		locking := clause.Locking{Strength: "UPDATE"}
		if nonblocking {
			locking.Options = "SKIP LOCKED"
		}
		err := tx.Clauses(locking).Where("id = ? AND organization_id = ?", f.ID, f.OrganizationID).First(f).Error
		if nonblocking && errors.Is(err, gorm.ErrRecordNotFound) {
			return &CodexConnectionBusyError{}
		}
		if err != nil {
			return err
		}
		if !f.UsesSubscriptionRoundRobin() {
			return SubscriptionOwnerInvalidFor(f.SubscriptionProvider())
		}
		rotation, err := FindFactoryAssignmentRotation(tx, f.ID, AssignmentPurposeCodexSubscription)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return SubscriptionOwnerInvalidFor(f.SubscriptionProvider())
		}
		if err != nil {
			return err
		}
		ownerID, err = rotation.NextAssignee(tx, func(id uuid.UUID) (bool, error) {
			return SubscriptionOwnerEligibleFor(tx, f.SubscriptionProvider(), f.OrganizationID, f.ID, id)
		})
		if errors.Is(err, ErrAssignmentRotationUnavailable) {
			return SubscriptionOwnerInvalidFor(f.SubscriptionProvider())
		}
		return err
	})
	return ownerID, err
}

func (f *Factory) saveCodexAssignmentRotation(tx *gorm.DB, config FactoryOnboardingConfig) error {
	members := make([]uuid.UUID, 0, len(config.CodexAssignmentMemberIDs))
	for _, value := range config.CodexAssignmentMemberIDs {
		id, err := uuid.Parse(value)
		if err != nil || id == uuid.Nil {
			return ErrFactoryCodexAssignmentMembersInvalid
		}
		members = append(members, id)
	}
	return SaveFactoryAssignmentRotation(tx, f.ID, AssignmentPurposeCodexSubscription, members)
}
