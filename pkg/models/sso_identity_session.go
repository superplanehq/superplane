package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// SSOIdentitySession is one identity-provider session that can still end
// SuperPlane access for an identity.
type SSOIdentitySession struct {
	ID           uuid.UUID `gorm:"type:uuid;primary_key;default:gen_random_uuid()"`
	ConnectionID uuid.UUID
	IdentityID   uuid.UUID
	IDPSessionID string `gorm:"column:idp_session_id"`
	ExpiresAt    time.Time
	RevokedAt    *time.Time
	CreatedAt    time.Time
}

func (SSOIdentitySession) TableName() string { return "sso_identity_sessions" }

func (identity *SSOIdentity) RememberIDPSession(tx *gorm.DB, sessionID string, signedInAt, expiresAt time.Time) error {
	if sessionID == "" {
		return nil
	}
	// Keep each sign-in time so a CLI proof stays linked when the provider
	// returns the same session ID on a later sign-in.
	err := tx.Where("connection_id = ? AND idp_session_id = ? AND revoked_at IS NULL AND identity_id <> ?", identity.ConnectionID, sessionID, identity.ID).
		Delete(&SSOIdentitySession{}).Error
	if err != nil {
		return err
	}
	return tx.Create(&SSOIdentitySession{
		ID:           uuid.New(),
		ConnectionID: identity.ConnectionID,
		IdentityID:   identity.ID,
		IDPSessionID: sessionID,
		ExpiresAt:    expiresAt,
		CreatedAt:    signedInAt,
	}).Error
}

// HasUnrevokedProviderSession matches a proof's Unix second to its logout mapping.
func (identity *SSOIdentity) HasUnrevokedProviderSession(tx *gorm.DB, signedInAt time.Time) (bool, error) {
	var session SSOIdentitySession
	err := tx.Where("identity_id = ? AND connection_id = ? AND revoked_at IS NULL", identity.ID, identity.ConnectionID).
		Where("created_at >= ? AND created_at < ?", signedInAt, signedInAt.Add(time.Second)).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

// FindUnrevokedSSOIdentitySession loads a provider session that logout can
// still match through a browser cookie or a renewable CLI session.
func FindUnrevokedSSOIdentitySession(tx *gorm.DB, connectionID uuid.UUID, sessionID string, signedInAfter, now time.Time) (*SSOIdentitySession, error) {
	var session SSOIdentitySession
	err := tx.Where("connection_id = ? AND idp_session_id = ? AND revoked_at IS NULL", connectionID, sessionID).
		Where("created_at >= ? OR EXISTS (?)", signedInAfter, ssoSessionCLIDependencies(tx, now)).
		Order("created_at DESC").First(&session).Error
	if err != nil {
		return nil, err
	}
	return &session, nil
}

// DeleteUnusedSSOIdentitySessions removes rows that can no longer end access.
// An old sign-in can still end access if a renewable CLI session uses it.
func DeleteUnusedSSOIdentitySessions(tx *gorm.DB, unusedBefore, now time.Time, limit int) (int64, error) {
	return deleteRowsLimited(tx, &SSOIdentitySession{}, limit,
		"revoked_at IS NOT NULL OR (created_at < ? AND NOT EXISTS (?))", unusedBefore, ssoSessionCLIDependencies(tx, now))
}

func ssoSessionCLIDependencies(tx *gorm.DB, now time.Time) *gorm.DB {
	// SSO proofs store comma-separated connection UUIDs and Unix seconds.
	return tx.Table("sso_identities AS identity").Select("1").
		Joins("JOIN cli_device_sessions AS cli ON cli.account_id = identity.account_id").
		Where("identity.id = sso_identity_sessions.identity_id AND cli.renewable").
		Where("(cli.state = ? AND cli.expires_at > ?) OR (cli.state = ? AND cli.refresh_token_expires_at > ?)",
			CLIDeviceApproved, now, CLIDeviceRedeemed, now).
		Where(`strpos(',' || cli.sso || ',', ',' || sso_identity_sessions.connection_id::text || ':' ||
			floor(extract(epoch FROM sso_identity_sessions.created_at))::bigint::text || ',') > 0`)
}

func (identity *SSOIdentity) RevokeIDPSessions(tx *gorm.DB, at time.Time) error {
	return tx.Model(&SSOIdentitySession{}).
		Where("connection_id = ? AND identity_id = ? AND revoked_at IS NULL", identity.ConnectionID, identity.ID).
		Update("revoked_at", at).Error
}
