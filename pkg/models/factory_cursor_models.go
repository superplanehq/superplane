package models

import (
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	CursorCatalogUnavailable     = "unavailable"
	CursorCatalogRefreshRequired = "refresh_required"
	CursorCatalogRefreshing      = "refreshing"
	CursorCatalogRetryLater      = "retry_later"
	CursorCatalogReady           = "ready"
)

var ErrCursorCatalogRefreshRequired = errors.New("Refresh the task owner's Cursor models before selecting a model")
var ErrCursorModelChoiceRequired = errors.New("No Cursor model is available for the current task owner and workspace policy")

type CursorModelSelection struct {
	Models         []SelectableLLMModel
	DefaultModelID string
	Status         string
}

type cursorCatalogSnapshot struct {
	CatalogModels datatypes.JSONSlice[cursor.Model]
	Status        string
}

// SelectableCursorModels reads only persisted entitlement. Use one database
// snapshot for the owner, feature flag and policy when serving a preview.
func SelectableCursorModels(tx *gorm.DB, orgID uuid.UUID, factory *Factory, callerID uuid.UUID, taskRef string) (CursorModelSelection, error) {
	out := CursorModelSelection{Status: CursorCatalogUnavailable}
	if (factory != nil && factory.OrganizationID != orgID) || (factory == nil && taskRef != "") {
		return out, ErrSubscriptionTaskAssociation
	}
	if err := CheckCursorMemberForRead(tx, orgID, callerID); err != nil {
		return out, err
	}
	ownerID := callerID
	if factory != nil {
		var err error
		ownerID, err = factory.savedSubscriptionCatalogOwner(tx, callerID, taskRef)
		if err != nil || ownerID == uuid.Nil {
			return out, err
		}
	}
	enabled, err := OrganizationHasExperimentalFeatures(tx, orgID, features.FeatureCursor)
	if err != nil || !enabled {
		return out, err
	}
	var snapshot cursorCatalogSnapshot
	err = readyCursorCatalogs(tx, orgID).
		Where("cursor_connections.owner_user_id = ?", ownerID).
		Select(`CASE WHEN `+cursorBoundCatalogSQL+` THEN catalog_models->'models' END AS catalog_models,
			CASE WHEN `+cursorBoundCatalogSQL+` THEN ?
				WHEN catalog_refresh_until > statement_timestamp() THEN ?
				WHEN catalog_retry_at > statement_timestamp() THEN ?
				ELSE ? END AS status`, CursorCatalogReady, CursorCatalogRefreshing, CursorCatalogRetryLater, CursorCatalogRefreshRequired).
		Take(&snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Status = snapshot.Status
	if out.Status != CursorCatalogReady {
		return out, nil
	}
	var allowed map[string]struct{}
	if factory != nil {
		ids := make([]string, 0, len(snapshot.CatalogModels))
		for _, model := range snapshot.CatalogModels {
			ids = append(ids, model.ID)
		}
		permitted, err := ApplyFactoryLLMModelPolicy(tx, factory.ID, UsageProviderCursor, UsageFundingSourceSubscription, ids)
		if err != nil {
			return out, err
		}
		allowed = make(map[string]struct{}, len(permitted))
		for _, id := range permitted {
			allowed[id] = struct{}{}
		}
	}
	for _, model := range snapshot.CatalogModels {
		if _, permitted := allowed[model.ID]; allowed != nil && !permitted {
			continue
		}
		selectable := newSelectableLLMModel(UsageFundingSourceSubscription, UsageProviderCursor, model.ID)
		selectable.Model.Name, selectable.Label = model.Name, model.Name
		out.Models = append(out.Models, selectable)
		if model.Default && out.DefaultModelID == "" {
			out.DefaultModelID = model.ID
		}
	}
	if out.DefaultModelID == "" && len(out.Models) > 0 {
		out.DefaultModelID = out.Models[0].Model.ID
	}
	return out, nil
}

// ResolveFactoryCursorSubscriptionModel resolves a native model without a provider call.
// The factory must be loaded in the caller's organization and transaction.
func ResolveFactoryCursorSubscriptionModel(tx *gorm.DB, factory *Factory, callerID uuid.UUID, taskRef, requested string) (string, error) {
	if factory == nil || strings.TrimSpace(taskRef) == "" {
		return "", ErrSubscriptionTaskAssociation
	}
	selection, err := SelectableCursorModels(tx, factory.OrganizationID, factory, callerID, taskRef)
	if err != nil {
		return "", err
	}
	switch selection.Status {
	case CursorCatalogUnavailable:
		return "", ErrCursorModelChoiceRequired
	case CursorCatalogRefreshRequired, CursorCatalogRefreshing, CursorCatalogRetryLater:
		return "", ErrCursorCatalogRefreshRequired
	}
	if requested = strings.TrimSpace(requested); requested != "" {
		for _, model := range selection.Models {
			if requested == model.Model.ID {
				return model.Model.ID, nil
			}
		}
		return "", SubscriptionModelUnavailableError(requested)
	}
	if selection.DefaultModelID == "" {
		return "", ErrCursorModelChoiceRequired
	}
	return selection.DefaultModelID, nil
}

// ListEligibleCursorModels supplies the shared policy union, with no provider or credential access.
func ListEligibleCursorModels(tx *gorm.DB, orgID uuid.UUID) ([]string, map[string]string, error) {
	enabled, err := OrganizationHasExperimentalFeatures(tx, orgID, features.FeatureCursor)
	if err != nil || !enabled {
		return nil, nil, err
	}
	var snapshots []cursorCatalogSnapshot
	err = readyCursorCatalogs(tx, orgID).Where(cursorBoundCatalogSQL).
		Select("catalog_models->'models' AS catalog_models").Order("cursor_connections.owner_user_id").Scan(&snapshots).Error
	if err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	var ids []string
	for _, snapshot := range snapshots {
		for _, model := range snapshot.CatalogModels {
			if _, exists := names[model.ID]; !exists {
				ids = append(ids, model.ID)
				names[model.ID] = model.Name
			}
		}
	}
	slices.Sort(ids)
	return ids, names, nil
}

const cursorBoundCatalogSQL = "catalog_observed_at IS NOT NULL AND catalog_models->>'credential' = encode(sha256(credential_ciphertext), 'hex')"

func readyCursorCatalogs(tx *gorm.DB, orgID uuid.UUID) *gorm.DB {
	return tx.Model(&CursorConnection{}).
		Joins("JOIN users ON users.id = cursor_connections.owner_user_id AND users.organization_id = cursor_connections.organization_id").
		Joins("JOIN accounts ON accounts.id = users.account_id").
		Where("cursor_connections.organization_id = ? AND users.type = ?", orgID, UserTypeHuman).
		Where("users.deleted_at IS NULL AND accounts.deleted_at IS NULL AND accounts.blocked_at IS NULL").
		Where("octet_length(credential_ciphertext) > 0 AND credential_expires_at > statement_timestamp()").
		Where("(attempt_expires_at > statement_timestamp() AND cursor_connections.updated_at > statement_timestamp() - (? * interval '1 second')) IS NOT TRUE", cursorHeartbeatTimeout.Seconds())
}
