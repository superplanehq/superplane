package models

import (
	"errors"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const CursorAttemptLifetime = 5 * time.Minute

var (
	ErrCursorFeatureDisabled  = errors.New("Cursor is disabled for this organization")
	ErrCursorMemberIneligible = errors.New("Cursor requires an active member with a usable account")
	ErrCursorAttemptStale     = errors.New("Cursor sign-in attempt is no longer active")
)

// CursorConnection belongs to one organization member. Attempt expiry and
// credential expiry are independent; an expired attempt never owns a new login.
type CursorConnection struct {
	ID                   uuid.UUID
	OrganizationID       uuid.UUID
	OwnerUserID          uuid.UUID
	CredentialCiphertext []byte `json:"-"`
	CredentialExpiresAt  *time.Time
	AttemptID            *uuid.UUID
	AttemptExpiresAt     *time.Time
	LoginURL             string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

func (c *CursorConnection) Pending(now time.Time) bool {
	return c != nil && c.AttemptID != nil && c.AttemptExpiresAt != nil && now.Before(*c.AttemptExpiresAt)
}

func (c *CursorConnection) Status(now time.Time) string {
	if c == nil {
		return "disconnected"
	}
	if c.Pending(now) {
		return "pending"
	}
	if len(c.CredentialCiphertext) == 0 {
		return "disconnected"
	}
	if c.CredentialExpiresAt == nil || !now.Before(*c.CredentialExpiresAt) {
		return "reconnect_required"
	}
	return "ready"
}

// RequireCursorAdmission is the shared guard for new sign-ins, switches into
// Cursor, and new runs. Cleanup and historical reads must not use this guard.
// Call inside a transaction to serialize admission with feature changes.
func RequireCursorAdmission(tx *gorm.DB, organizationID uuid.UUID) error {
	organization, err := FindOrganizationByIDInTransaction(tx.Clauses(clause.Locking{Strength: "SHARE"}), organizationID.String())
	if err != nil {
		return err
	}
	if !organization.HasExperimentalFeature(features.FeatureCursor) {
		return ErrCursorFeatureDisabled
	}
	return nil
}

// ActiveCursorMember locks account, organization, then membership to match
// account deletion and member removal. Account blocking locks the account first.
// Call inside a transaction; the membership lock also serializes first starts.
func ActiveCursorMember(tx *gorm.DB, organizationID, userID uuid.UUID) (*User, error) {
	var snapshot User
	err := tx.Where("organization_id = ? AND id = ? AND type = ?", organizationID, userID, UserTypeHuman).First(&snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCursorMemberIneligible
	}
	if err != nil {
		return nil, err
	}
	if snapshot.AccountID == nil {
		return nil, ErrCursorMemberIneligible
	}
	var account Account
	err = tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ? AND blocked_at IS NULL", snapshot.AccountID).First(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCursorMemberIneligible
	}
	if err != nil {
		return nil, err
	}
	if _, err := FindOrganizationByIDInTransaction(tx.Clauses(clause.Locking{Strength: "SHARE"}), organizationID.String()); err != nil {
		return nil, err
	}
	var member User
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("organization_id = ? AND id = ? AND type = ? AND account_id = ?", organizationID, userID, UserTypeHuman, account.ID).First(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCursorMemberIneligible
	}
	if err != nil {
		return nil, err
	}
	return &member, nil
}

func FindCursorConnection(tx *gorm.DB, organizationID, ownerID uuid.UUID) (*CursorConnection, error) {
	var connection CursorConnection
	err := tx.Where("organization_id = ? AND owner_user_id = ?", organizationID, ownerID).First(&connection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &connection, err
}

func BeginCursorLogin(tx *gorm.DB, organizationID, ownerID uuid.UUID, now time.Time) (*CursorConnection, bool, error) {
	var connection *CursorConnection
	started := false
	err := tx.Transaction(func(tx *gorm.DB) error {
		if _, err := ActiveCursorMember(tx, organizationID, ownerID); err != nil {
			return err
		}
		if err := RequireCursorAdmission(tx, organizationID); err != nil {
			return err
		}
		var err error
		connection, err = FindCursorConnection(tx.Clauses(clause.Locking{Strength: "UPDATE"}), organizationID, ownerID)
		if err != nil {
			return err
		}
		if connection == nil {
			connection = &CursorConnection{ID: uuid.New(), OrganizationID: organizationID, OwnerUserID: ownerID, CreatedAt: now, UpdatedAt: now}
			if err := tx.Create(connection).Error; err != nil {
				return err
			}
		}
		if connection.Pending(now) || connection.Status(now) == "ready" {
			return nil
		}
		attempt := uuid.New()
		deadline := now.Add(CursorAttemptLifetime)
		result := tx.Model(connection).Updates(map[string]any{"attempt_id": attempt, "attempt_expires_at": deadline, "login_url": "", "updated_at": now})
		if err := cursorWriteResult(result); err != nil {
			return err
		}
		connection.AttemptID, connection.AttemptExpiresAt, connection.LoginURL = &attempt, &deadline, ""
		started = true
		return nil
	})
	return connection, started, err
}

func (c *CursorConnection) RecordLoginURL(tx *gorm.DB, loginURL string, now time.Time) error {
	uri, err := url.Parse(loginURL)
	if err != nil || len(loginURL) > 8192 || uri.Scheme != "https" || uri.Hostname() == "" || uri.User != nil {
		return errors.New("Cursor returned an invalid sign-in URL")
	}
	return c.withAdmission(tx, func(tx *gorm.DB) error {
		return cursorWriteResult(c.attemptQuery(tx, now).Where("login_url = ''").Updates(map[string]any{"login_url": loginURL, "updated_at": now}))
	})
}

func (c *CursorConnection) CompleteLogin(tx *gorm.DB, ciphertext []byte, expiresAt, now time.Time) error {
	if len(ciphertext) == 0 || !expiresAt.After(now) {
		return errors.New("Cursor returned an unusable credential")
	}
	return c.withAdmission(tx, func(tx *gorm.DB) error {
		return cursorWriteResult(c.attemptQuery(tx, now).Where("? > clock_timestamp()", expiresAt).Updates(map[string]any{
			"credential_ciphertext": ciphertext, "credential_expires_at": expiresAt,
			"attempt_id": nil, "attempt_expires_at": nil, "login_url": "", "updated_at": now,
		}))
	})
}

// CheckLogin observes durable invalidation on any replica. The caller terminates
// its SDK subprocess on an error; process-local cancellation is not authoritative.
func (c *CursorConnection) CheckLogin(tx *gorm.DB, now time.Time) error {
	return c.withAdmission(tx, func(tx *gorm.DB) error {
		var count int64
		if err := c.attemptQuery(tx, now).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return ErrCursorAttemptStale
		}
		return nil
	})
}

func (c *CursorConnection) EndLogin(tx *gorm.DB, now time.Time) error {
	return cursorWriteResult(c.attemptQuery(tx, now).Updates(map[string]any{
		"attempt_id": nil, "attempt_expires_at": nil, "login_url": "", "updated_at": now,
	}))
}

func (c *CursorConnection) CancelLogin(tx *gorm.DB, now time.Time) error {
	return cursorWriteResult(tx.Model(&CursorConnection{}).Where("id = ? AND organization_id = ? AND owner_user_id = ?", c.ID, c.OrganizationID, c.OwnerUserID).
		Updates(map[string]any{"attempt_id": nil, "attempt_expires_at": nil, "login_url": "", "updated_at": now}))
}

func (c *CursorConnection) Disconnect(tx *gorm.DB, now time.Time) error {
	return cursorWriteResult(tx.Model(&CursorConnection{}).Where("id = ? AND organization_id = ? AND owner_user_id = ?", c.ID, c.OrganizationID, c.OwnerUserID).
		Updates(cursorDisconnectUpdates(now)))
}

func (u *User) RevokeCursorConnection(tx *gorm.DB, now time.Time) error {
	return tx.Model(&CursorConnection{}).Where("organization_id = ? AND owner_user_id = ?", u.OrganizationID, u.ID).Updates(cursorDisconnectUpdates(now)).Error
}

func (c *CursorConnection) withAdmission(tx *gorm.DB, apply func(*gorm.DB) error) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		if _, err := ActiveCursorMember(tx, c.OrganizationID, c.OwnerUserID); err != nil {
			return err
		}
		if err := RequireCursorAdmission(tx, c.OrganizationID); err != nil {
			return err
		}
		return apply(tx)
	})
}

func (c *CursorConnection) attemptQuery(tx *gorm.DB, now time.Time) *gorm.DB {
	return tx.Model(&CursorConnection{}).Where("id = ? AND organization_id = ? AND owner_user_id = ? AND attempt_id = ? AND attempt_expires_at > GREATEST(?, clock_timestamp())", c.ID, c.OrganizationID, c.OwnerUserID, c.AttemptID, now)
}

func cursorWriteResult(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrCursorAttemptStale
	}
	return nil
}

func cursorDisconnectUpdates(now time.Time) map[string]any {
	return map[string]any{"credential_ciphertext": nil, "credential_expires_at": nil, "attempt_id": nil, "attempt_expires_at": nil, "login_url": "", "updated_at": now}
}
