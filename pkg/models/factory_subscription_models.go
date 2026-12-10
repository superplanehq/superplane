package models

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// AvailableSubscriptionModels includes standard CLI aliases and native IDs reported for this connection.
func (c *FactoryClaudeConnection) AvailableSubscriptionModels() []string {
	if !c.HasUsableToken(time.Now()) {
		return nil
	}
	ids := ClaudeSubscriptionModels()
	for _, model := range c.AvailableModels {
		if IsClaudeSubscriptionModel(model.ID) {
			ids = append(ids, model.ID)
		}
	}
	return CompactModelIDs(ids)
}

// FactorySubscriptionModels intersects the task owner's catalog with workspace policy.
func FactorySubscriptionModels(tx *gorm.DB, provider SubscriptionProvider, organizationID, factoryID, ownerID uuid.UUID) ([]string, error) {
	if provider == SubscriptionProviderCodex {
		return FactoryCodexSubscriptionModels(tx, organizationID, factoryID, ownerID)
	}
	if provider != SubscriptionProviderClaude {
		return nil, ErrSubscriptionTaskAssociation
	}
	connection, err := FindClaudeConnection(tx, organizationID, ownerID)
	if errors.Is(err, ErrClaudeConnectionNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ApplyFactoryLLMModelPolicy(tx, factoryID, UsageProviderAnthropic, UsageFundingSourceSubscription, connection.AvailableSubscriptionModels())
}

// ResolveFactorySubscriptionModel resolves a native runner model against the owner's current subscription.
func ResolveFactorySubscriptionModel(tx *gorm.DB, provider SubscriptionProvider, organizationID, factoryID, ownerID uuid.UUID, requested string) (string, error) {
	if provider == SubscriptionProviderCodex {
		return ResolveFactoryCodexSubscriptionModel(tx, organizationID, factoryID, ownerID, requested)
	}
	permitted, err := FactorySubscriptionModels(tx, provider, organizationID, factoryID, ownerID)
	if err != nil {
		return "", err
	}
	if model := strings.TrimSpace(requested); model != "" {
		if slices.Contains(permitted, model) {
			return model, nil
		}
		return "", SubscriptionModelUnavailableError(model)
	}
	if len(permitted) == 0 {
		return "", ErrSubscriptionModelUnavailable
	}
	policy, err := FindFactoryLLMModelAllowlist(tx, factoryID, UsageProviderAnthropic, UsageFundingSourceSubscription)
	if err != nil {
		return "", err
	}
	if policy.InheritsParent() {
		// Omitting --model lets Claude Code select the default for this member's seat.
		return "", nil
	}
	if slices.Contains(permitted, "sonnet") {
		return "sonnet", nil
	}
	return permitted[0], nil
}
