package models

import (
	"bytes"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cursor"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	cursorRefreshLease    = 15 * time.Second
	cursorRefreshCooldown = 30 * time.Second
)

var (
	ErrCursorConnectionRequired = errors.New("Connect Grok Build before refreshing models")
	ErrCursorRefreshSuperseded  = errors.New("Grok Build catalog refresh is no longer active")
)

func ClaimCursorCatalogRefresh(db *gorm.DB, orgID, ownerID uuid.UUID) (*CursorConnection, bool, error) {
	return claimCursorCatalogRefresh(db, orgID, ownerID, nil)
}

// ClaimInitialCursorCatalogRefresh skips a replaced credential or a catalog
// that a picker already fetched while sign-in was finishing.
func ClaimInitialCursorCatalogRefresh(db *gorm.DB, orgID, ownerID uuid.UUID, credential []byte) (*CursorConnection, bool, error) {
	if len(credential) == 0 {
		return nil, false, ErrCursorConnectionRequired
	}
	return claimCursorCatalogRefresh(db, orgID, ownerID, credential)
}

// FinishCatalogRefresh accepts only the credential and lease admitted before the provider call.
func (c *CursorConnection) FinishCatalogRefresh(db *gorm.DB, listed []cursor.Model, refreshErr error) error {
	return c.withAdmission(db, func(tx *gorm.DB) error {
		current, err := FindCursorConnection(tx.Clauses(clause.Locking{Strength: "UPDATE"}), c.OrganizationID, c.OwnerUserID)
		if err != nil {
			return err
		}
		if current == nil || !bytes.Equal(current.CredentialCiphertext, c.CredentialCiphertext) {
			return ErrCursorRefreshSuperseded
		}
		updates := map[string]any{"catalog_refresh_id": nil, "catalog_refresh_until": nil, "catalog_retry_at": nil}
		if refreshErr == nil {
			// Bind the snapshot to the credential even during a mixed-version deploy.
			updates["catalog_models"] = gorm.Expr("jsonb_build_object('credential', encode(sha256(credential_ciphertext), 'hex'), 'models', CAST(? AS jsonb))", datatypes.JSONSlice[cursor.Model](listed))
			updates["catalog_observed_at"] = gorm.Expr("clock_timestamp()")
		} else {
			updates["catalog_retry_at"] = gorm.Expr("clock_timestamp() + (? * interval '1 second')", cursorRefreshCooldown.Seconds())
			if errors.Is(refreshErr, cursor.ErrCatalogAccessDenied) {
				updates["catalog_models"], updates["catalog_observed_at"] = nil, nil
			}
		}
		var saved CursorConnection
		result := tx.Model(&saved).Clauses(clause.Returning{Columns: []clause.Column{{Name: "catalog_observed_at"}}}).
			Where("id = ? AND organization_id = ? AND owner_user_id = ?", c.ID, c.OrganizationID, c.OwnerUserID).
			Where("catalog_refresh_id = ? AND catalog_refresh_until > clock_timestamp()", c.CatalogRefreshID).
			Where("credential_expires_at > clock_timestamp()").
			UpdateColumns(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrCursorRefreshSuperseded
		}
		c.CatalogObservedAt = saved.CatalogObservedAt
		return nil
	})
}

func claimCursorCatalogRefresh(db *gorm.DB, orgID, ownerID uuid.UUID, initialCredential []byte) (*CursorConnection, bool, error) {
	var c *CursorConnection
	claimed := false
	err := db.Transaction(func(tx *gorm.DB) error {
		if _, err := ActiveCursorMember(tx, orgID, ownerID); err != nil {
			return err
		}
		if err := RequireCursorAdmission(tx, orgID); err != nil {
			return err
		}
		var err error
		c, err = FindCursorConnection(tx.Clauses(clause.Locking{Strength: "UPDATE"}), orgID, ownerID)
		if err != nil {
			return err
		}
		var now time.Time
		if err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; err != nil {
			return err
		}
		if c.Status(now) != "ready" {
			return ErrCursorConnectionRequired
		}
		if initialCredential != nil && (!bytes.Equal(c.CredentialCiphertext, initialCredential) || c.CatalogObservedAt != nil) {
			return ErrCursorRefreshSuperseded
		}
		if c.CatalogRetryAt != nil && now.Before(*c.CatalogRetryAt) {
			return nil
		}
		// An expired cooldown must not mask a lease left by an earlier credential.
		c.CatalogRetryAt = nil
		if c.CatalogRefreshUntil != nil && now.Before(*c.CatalogRefreshUntil) {
			return nil
		}
		id, until := uuid.New(), now.Add(cursorRefreshLease)
		if err := tx.Model(c).UpdateColumns(map[string]any{"catalog_refresh_id": id, "catalog_refresh_until": until, "catalog_retry_at": nil}).Error; err != nil {
			return err
		}
		c.CatalogRefreshID, c.CatalogRefreshUntil = &id, &until
		claimed = true
		return nil
	})
	return c, claimed, err
}
