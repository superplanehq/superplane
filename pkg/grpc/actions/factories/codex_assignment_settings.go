package factories

import (
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func validateCodexAssignmentSettings(tx *gorm.DB, factory *models.Factory, config models.FactoryOnboardingConfig) error {
	if config.CodexAssignmentMode != models.FactoryCodexAssignmentModeRoundRobin {
		return nil
	}
	if !config.CodexSubscription {
		return invalidArgument("Round robin requires member subscriptions")
	}
	seen := make(map[uuid.UUID]bool, len(config.CodexAssignmentMemberIDs))
	eligible := false
	for _, member := range config.CodexAssignmentMemberIDs {
		id, err := uuid.Parse(member)
		if err != nil || id == uuid.Nil || seen[id] {
			return invalidArgument("Select each round-robin member once")
		}
		seen[id] = true
		if _, err := models.ActiveCodexMember(tx, factory.OrganizationID, id); err != nil {
			if errors.Is(err, models.ErrCodexConnectionNotEligible) {
				return invalidArgument("Select active organization members for round robin")
			}
			return err
		}
		connected, err := models.HasReadySubscriptionConnection(tx, config.SubscriptionProvider(), factory.OrganizationID, id)
		if err != nil {
			return err
		}
		eligible = eligible || connected
	}
	if !eligible {
		return invalidArgument("Select at least one member with a connected subscription")
	}
	return nil
}
