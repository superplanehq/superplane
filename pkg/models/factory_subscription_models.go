package models

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/gorm"
)

// IsClaudeNativeModelID accepts model IDs that Claude Code sends to Anthropic.
func IsClaudeNativeModelID(model string) bool {
	return len(model) <= 128 && strings.HasPrefix(model, "claude-") && claudeSubscriptionModelPattern.MatchString(model)
}

// RequireClaudeRequestModel checks the concrete ID against the workspace policy.
func (c *FactoryClaudeConnection) RequireClaudeRequestModel(tx *gorm.DB, factoryID uuid.UUID, model string) error {
	policy, err := FindFactoryLLMModelAllowlist(tx, factoryID, UsageProviderAnthropic, UsageFundingSourceSubscription)
	if err != nil {
		return err
	}
	if policy.InheritsParent() {
		// With no workspace restriction, Anthropic determines what the seat can use.
		return nil
	}
	for _, id := range IntersectModelIDs(c.AvailableSubscriptionModels(), policy.AllowedModels) {
		native := strings.TrimSuffix(id, "[1m]")
		if !IsClaudeNativeModelID(native) {
			// Older catalogs stored only the alias. Use fixed versions for known aliases.
			native = ConcreteClaudeModelID(native, nil)
			for _, entry := range c.AvailableModels {
				if entry.ID == id && entry.ResolvedModel != "" {
					native = strings.TrimSuffix(entry.ResolvedModel, "[1m]")
					break
				}
			}
		}
		if native == model {
			return nil
		}
	}
	return ErrSubscriptionModelUnavailable
}

// Connections created before model discovery keep their previous choices until refreshed.
func (c *FactoryClaudeConnection) AvailableSubscriptionModels() []string {
	if !c.HasUsableToken(time.Now()) {
		return nil
	}
	var ids []string
	if c.CatalogLoadedAt == nil {
		ids = ClaudeSubscriptionModels()
	}
	for _, model := range c.AvailableModels {
		if c.CatalogLoadedAt != nil || IsClaudeSubscriptionModel(model.ID) {
			ids = append(ids, model.ID)
		}
	}
	return CompactModelIDs(ids)
}

func usesClaudeCodeBYOS(node Node) bool {
	credentials, _ := node.Configuration["credentials"].(map[string]any)
	return node.Ref.Component != nil && node.Ref.Component.Name == "runnerClaudeCode" &&
		configurationStringValue(credentials, "source") == UsageFundingSourceSubscription
}

// RequireClaudeCodeBYOSNodes allows edits to historical canvases after rollback.
// Adding a node or switching its credentials to a Claude subscription needs the flag.
func RequireClaudeCodeBYOSNodes(tx *gorm.DB, organizationID uuid.UUID, previous, next []Node) error {
	for _, node := range next {
		if usesClaudeCodeBYOS(node) && !slices.ContainsFunc(previous, func(old Node) bool {
			return old.ID == node.ID && usesClaudeCodeBYOS(old)
		}) {
			return RequireClaudeCodeBYOS(tx, organizationID)
		}
	}
	return nil
}

// FactorySubscriptionModels intersects the task owner's catalog with workspace policy.
func FactorySubscriptionModels(tx *gorm.DB, provider SubscriptionProvider, organizationID, factoryID, ownerID uuid.UUID) ([]string, error) {
	if provider == SubscriptionProviderCodex {
		return FactoryCodexSubscriptionModels(tx, organizationID, factoryID, ownerID)
	}
	if provider != SubscriptionProviderClaude {
		return nil, ErrSubscriptionTaskAssociation
	}
	enabled, err := OrganizationHasExperimentalFeatures(tx, organizationID, features.FeatureClaudeCodeBYOS)
	if err != nil || !enabled {
		return nil, err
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
