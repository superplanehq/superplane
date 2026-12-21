package models

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const claudeSeatDefault = "default"

type ClaudeSubscriptionModelCatalog struct {
	IDs            []string
	Models         map[string]*ClaudeModel
	defaultModelID string
}

func (c ClaudeSubscriptionModelCatalog) DefaultModel() *ClaudeModel {
	if c.defaultModelID == "" {
		return c.Models[claudeSeatDefault]
	}
	return c.Models[c.defaultModelID]
}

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
	for _, model := range c.CatalogModelChoices() {
		if c.CatalogLoadedAt != nil || IsClaudeSubscriptionModel(model.ID) {
			ids = append(ids, model.ID)
		}
	}
	return CompactModelIDs(ids)
}

// CatalogModelChoices hides the seat default when a named choice selects the same model.
func (c *FactoryClaudeConnection) CatalogModelChoices() []ClaudeModel {
	i := slices.IndexFunc(c.AvailableModels, func(model ClaudeModel) bool { return model.ID == claudeSeatDefault })
	if i < 0 || c.AvailableModels[i].ResolvedModel == "" {
		return c.AvailableModels
	}
	resolved := c.AvailableModels[i].ResolvedModel
	duplicate := slices.ContainsFunc(c.AvailableModels, func(model ClaudeModel) bool {
		if model.ID == claudeSeatDefault {
			return false
		}
		if model.ResolvedModel != "" {
			return model.ResolvedModel == resolved
		}
		return model.ID == resolved
	})
	if duplicate {
		return slices.Concat(c.AvailableModels[:i], c.AvailableModels[i+1:])
	}
	return c.AvailableModels
}

// RequireClaudeCodeBYOSNodes allows edits to historical canvases after rollback.
// Adding a node or switching its credentials requires subscription access.
func RequireClaudeCodeBYOSNodes(tx *gorm.DB, organizationID uuid.UUID, previous, next []Node) error {
	for _, node := range next {
		if usesClaudeCodeBYOS(node) && !slices.ContainsFunc(previous, func(old Node) bool {
			return old.ID == node.ID && usesClaudeCodeBYOS(old)
		}) {
			return RequireClaudeSubscriptionAccess(tx, organizationID)
		}
	}
	return nil
}

// FactorySubscriptionModels intersects the task owner's catalog with workspace policy.
func FactorySubscriptionModels(tx *gorm.DB, provider SubscriptionProvider, organizationID, factoryID, ownerID uuid.UUID) ([]string, error) {
	ids, _, err := FactorySubscriptionModelCatalog(tx, provider, organizationID, factoryID, ownerID)
	return ids, err
}

// FactorySubscriptionModelCatalog returns the permitted native IDs and any catalog display names.
func FactorySubscriptionModelCatalog(tx *gorm.DB, provider SubscriptionProvider, organizationID, factoryID, ownerID uuid.UUID) ([]string, map[string]string, error) {
	if provider == SubscriptionProviderCursor {
		selection, err := cursorOwnerModels(tx, organizationID, factoryID, ownerID)
		if err != nil {
			return nil, nil, err
		}
		ids := make([]string, 0, len(selection.Models))
		names := make(map[string]string, len(selection.Models))
		for _, model := range selection.Models {
			ids = append(ids, model.Model.ID)
			names[model.Model.ID] = model.Label
		}
		return ids, names, nil
	}
	if provider == SubscriptionProviderCodex {
		ids, err := FactoryCodexSubscriptionModels(tx, organizationID, factoryID, ownerID)
		return ids, nil, err
	}
	if provider != SubscriptionProviderClaude {
		return nil, nil, ErrSubscriptionTaskAssociation
	}
	catalog, err := LoadClaudeSubscriptionModelCatalog(tx, organizationID, factoryID, ownerID)
	if err != nil {
		return nil, nil, err
	}
	names := make(map[string]string, len(catalog.IDs))
	for _, id := range catalog.IDs {
		if model := catalog.Models[id]; model != nil {
			names[id] = strings.TrimSpace(model.DisplayName)
		}
	}
	return catalog.IDs, names, nil
}

// LoadClaudeSubscriptionModelCatalog applies workspace policy to a member's Claude models.
func LoadClaudeSubscriptionModelCatalog(tx *gorm.DB, organizationID, factoryID, ownerID uuid.UUID) (ClaudeSubscriptionModelCatalog, error) {
	var catalog ClaudeSubscriptionModelCatalog
	enabled, err := ClaudeSubscriptionAvailable(tx, organizationID)
	if err != nil || !enabled {
		return catalog, err
	}
	connection, err := FindClaudeConnection(tx, organizationID, ownerID)
	if errors.Is(err, ErrClaudeConnectionNotFound) {
		return catalog, nil
	}
	if err != nil {
		return catalog, err
	}
	policy, err := FindFactoryLLMModelAllowlist(tx, factoryID, UsageProviderAnthropic, UsageFundingSourceSubscription)
	if err != nil {
		return catalog, err
	}
	catalog.IDs = connection.AvailableSubscriptionModels()
	if !policy.InheritsParent() {
		catalog.IDs = IntersectModelIDs(catalog.IDs, policy.AllowedModels)
		if len(catalog.IDs) > 0 {
			catalog.defaultModelID = catalog.IDs[0]
			if slices.Contains(catalog.IDs, "sonnet") {
				catalog.defaultModelID = "sonnet"
			}
		}
	}
	if len(catalog.IDs) == 0 {
		return catalog, nil
	}
	catalog.Models = make(map[string]*ClaudeModel, len(catalog.IDs))
	for i := range connection.AvailableModels {
		model := &connection.AvailableModels[i]
		id := strings.TrimSpace(model.ID)
		if slices.Contains(catalog.IDs, id) || (id == claudeSeatDefault && policy.InheritsParent()) {
			catalog.Models[id] = model
		}
	}
	return catalog, nil
}

// ResolveFactorySubscriptionModel resolves a native runner model against the owner's current subscription.
func ResolveFactorySubscriptionModel(tx *gorm.DB, provider SubscriptionProvider, organizationID, factoryID, ownerID uuid.UUID, requested string) (string, error) {
	if provider == SubscriptionProviderCodex {
		return ResolveFactoryCodexSubscriptionModel(tx, organizationID, factoryID, ownerID, requested)
	}
	if provider == SubscriptionProviderCursor {
		selection, err := cursorOwnerModels(tx, organizationID, factoryID, ownerID)
		if err != nil {
			return "", err
		}
		return selection.resolve(requested)
	}
	if provider != SubscriptionProviderClaude {
		return "", ErrSubscriptionTaskAssociation
	}
	model, _, err := ResolveFactoryClaudeSubscriptionModel(tx, organizationID, factoryID, ownerID, requested)
	return model, err
}

// ResolveFactoryClaudeSubscriptionModel returns the CLI model argument and the effective model's metadata.
func ResolveFactoryClaudeSubscriptionModel(tx *gorm.DB, organizationID, factoryID, ownerID uuid.UUID, requested string) (string, *ClaudeModel, error) {
	catalog, err := LoadClaudeSubscriptionModelCatalog(tx, organizationID, factoryID, ownerID)
	if err != nil {
		return "", nil, err
	}
	if model := strings.TrimSpace(requested); model != "" {
		if slices.Contains(catalog.IDs, model) {
			return model, catalog.Models[model], nil
		}
		return "", nil, SubscriptionModelUnavailableError(model)
	}
	if len(catalog.IDs) == 0 {
		return "", nil, ErrSubscriptionModelUnavailable
	}
	// An empty CLI model argument selects the seat default.
	return catalog.defaultModelID, catalog.DefaultModel(), nil
}

func cursorOwnerModels(tx *gorm.DB, orgID, factoryID, ownerID uuid.UUID) (CursorModelSelection, error) {
	factory, err := FindFactory(tx, orgID, factoryID)
	if err != nil {
		return CursorModelSelection{}, err
	}
	return SelectableCursorModels(tx, orgID, factory, ownerID, "")
}

func usesClaudeCodeBYOS(node Node) bool {
	credentials, _ := node.Configuration["credentials"].(map[string]any)
	return node.Ref.Component != nil && node.Ref.Component.Name == "runnerClaudeCode" &&
		configurationStringValue(credentials, "source") == UsageFundingSourceSubscription
}
