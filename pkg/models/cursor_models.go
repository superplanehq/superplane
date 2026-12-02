package models

import (
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/gorm"
)

// CursorModels returns the connected member's native account catalog.
func CursorModels(tx *gorm.DB, orgID, ownerID uuid.UUID) ([]cursor.Model, error) {
	if ownerID == uuid.Nil {
		return nil, nil
	}
	var connection CursorConnection
	err := tx.Model(&CursorConnection{}).
		Joins("JOIN users ON users.id = cursor_connections.user_id").
		Joins("LEFT JOIN accounts ON accounts.id = users.account_id").
		Where("cursor_connections.user_id = ? AND users.organization_id = ? AND users.type = ? AND users.deleted_at IS NULL", ownerID, orgID, UserTypeHuman).
		Where("accounts.blocked_at IS NULL AND accounts.deleted_at IS NULL").
		First(&connection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil || connection.Status() != "connected" {
		return nil, err
	}
	enabled, err := OrganizationHasExperimentalFeatures(tx, orgID, features.FeatureCursorAgent)
	if err != nil || !enabled {
		return nil, err
	}
	encryptor, err := crypto.ProcessEncryptor()
	if err != nil {
		return nil, err
	}
	key, err := connection.APIKey(tx, encryptor)
	if err != nil {
		return nil, err
	}
	return cursor.ListModels(tx.Statement.Context, key)
}

func CursorModelIDs(tx *gorm.DB, orgID, ownerID uuid.UUID) ([]string, error) {
	listed, err := CursorModels(tx, orgID, ownerID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(listed))
	for _, model := range listed {
		ids = append(ids, model.ID)
	}
	return ids, nil
}

// ResolveCursorCatalogOwner keeps task selections scoped to the assigned owner.
func (f *Factory) ResolveCursorCatalogOwner(tx *gorm.DB, callerID uuid.UUID, taskRef string) (uuid.UUID, error) {
	var caller User
	err := tx.Model(&User{}).
		Joins("LEFT JOIN accounts ON accounts.id = users.account_id").
		Where("users.id = ? AND users.organization_id = ? AND users.type = ?", callerID, f.OrganizationID, UserTypeHuman).
		Where("accounts.blocked_at IS NULL AND accounts.deleted_at IS NULL").
		First(&caller).Error
	if err != nil {
		return uuid.Nil, err
	}
	if strings.TrimSpace(taskRef) == "" {
		return caller.ID, nil
	}
	order, err := f.FindWorkOrderByRef(tx, taskRef)
	if err != nil {
		return uuid.Nil, err
	}
	owners, err := order.ListAssignees(tx)
	if err != nil || len(owners) != 1 {
		return uuid.Nil, err
	}
	return owners[0].UserID, nil
}
