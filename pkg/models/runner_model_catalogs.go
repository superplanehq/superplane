package models

import (
	"slices"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// RunnerModelCatalogs reuses policy reads within one list or admission operation.
type RunnerModelCatalogs struct {
	tx            *gorm.DB
	orgID         uuid.UUID
	factoryID     *uuid.UUID
	ownerID       uuid.UUID
	selectable    map[selectableCatalogKey][]string
	subscriptions map[SubscriptionProvider]subscriptionCatalog
}

type selectableCatalogKey struct {
	provider string
	funding  string
}

type subscriptionCatalog struct {
	ids   []string
	names map[string]string
}

func NewRunnerModelCatalogs(tx *gorm.DB, orgID, factoryID, ownerID uuid.UUID) *RunnerModelCatalogs {
	return &RunnerModelCatalogs{
		tx: tx, orgID: orgID, factoryID: &factoryID, ownerID: ownerID,
		selectable:    make(map[selectableCatalogKey][]string),
		subscriptions: make(map[SubscriptionProvider]subscriptionCatalog),
	}
}

// SelectableModels returns read-only model IDs for the provider and funding source.
func (c *RunnerModelCatalogs) SelectableModels(provider, funding string) ([]string, error) {
	key := selectableCatalogKey{provider, funding}
	if ids, ok := c.selectable[key]; ok {
		return ids, nil
	}
	ids, err := ResolveSelectableLLMModels(c.tx, c.orgID, c.factoryID, provider, funding)
	if err == nil && c.selectable != nil {
		c.selectable[key] = ids
	}
	return ids, err
}

// SubscriptionModels returns read-only model IDs and names for the scoped owner.
func (c *RunnerModelCatalogs) SubscriptionModels(provider SubscriptionProvider) ([]string, map[string]string, error) {
	if c.ownerID == uuid.Nil || c.factoryID == nil || *c.factoryID == uuid.Nil {
		return nil, nil, nil
	}
	if entry, ok := c.subscriptions[provider]; ok {
		return entry.ids, entry.names, nil
	}
	ids, names, err := FactorySubscriptionModelCatalog(c.tx, provider, c.orgID, *c.factoryID, c.ownerID)
	if err == nil && c.subscriptions != nil {
		c.subscriptions[provider] = subscriptionCatalog{ids, names}
	}
	return ids, names, err
}

func (c *RunnerModelCatalogs) modelIsSelectable(provider, funding, model string) (bool, error) {
	ids, err := c.SelectableModels(provider, funding)
	return slices.Contains(ids, strings.TrimSpace(model)), err
}
