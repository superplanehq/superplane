package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CLIDevicePending   = "pending"
	CLIDeviceApproved  = "approved"
	CLIDeviceDenied    = "denied"
	CLIDeviceCancelled = "cancelled"
	CLIDeviceRedeemed  = "redeemed"
	CLIDeviceRevoked   = "revoked"
)

var ErrCLIDeviceStartLimit = errors.New("CLI sign-in start rate limit reached")

type CLIDeviceSession struct {
	ID                    uuid.UUID
	DeviceHash            string
	UserCode              string
	State                 string
	StartedFrom           string
	CreatedAt             time.Time
	ExpiresAt             time.Time
	FailedCodeAttempts    int
	AccountID             *uuid.UUID
	PasswordVersion       string
	SSO                   string
	TokenHash             *string
	SessionStartedAt      *time.Time
	SessionExpiresAt      *time.Time
	Renewable             bool
	RefreshTokenHash      *string
	RefreshTokenExpiresAt *time.Time
}

func (CLIDeviceSession) TableName() string { return "cli_device_sessions" }

// CreateCLIDeviceSession serializes starts from the same connection peer so
// the limit also applies across API replicas.
func CreateCLIDeviceSession(db *gorm.DB, session *CLIDeviceSession, lifetime time.Duration, limit int) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var now time.Time
		err := tx.Raw("SELECT clock_timestamp() FROM pg_advisory_xact_lock(hashtextextended(?, 0))", "cli-device:"+session.StartedFrom).
			Row().Scan(&now)
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&CLIDeviceSession{}).Where("started_from = ? AND created_at > ?", session.StartedFrom, now.Add(-time.Minute)).Count(&count).Error; err != nil {
			return err
		}
		if count >= int64(limit) {
			return ErrCLIDeviceStartLimit
		}
		session.CreatedAt = now
		session.ExpiresAt = now.Add(lifetime)
		return tx.Create(session).Error
	})
}

func FindCLIDeviceSession(tx *gorm.DB, id uuid.UUID) (*CLIDeviceSession, error) {
	var session CLIDeviceSession
	err := tx.First(&session, "id = ?", id).Error
	return &session, err
}

func LockCLIDeviceSession(tx *gorm.DB, id uuid.UUID) (*CLIDeviceSession, error) {
	return FindCLIDeviceSession(tx.Clauses(clause.Locking{Strength: "UPDATE"}), id)
}

func FindCLIDeviceSessionByProof(tx *gorm.DB, hash string) (*CLIDeviceSession, error) {
	var session CLIDeviceSession
	err := tx.First(&session, "device_hash = ?", hash).Error
	return &session, err
}

func LockCLIDeviceSessionByProof(tx *gorm.DB, hash string) (*CLIDeviceSession, error) {
	var session CLIDeviceSession
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "device_hash = ?", hash).Error
	return &session, err
}

func FindCLIDeviceSessionByToken(tx *gorm.DB, hash string) (*CLIDeviceSession, error) {
	var session CLIDeviceSession
	err := tx.First(&session, "token_hash = ? AND state = ?", hash, CLIDeviceRedeemed).Error
	return &session, err
}

func (s *CLIDeviceSession) Save(tx *gorm.DB) error {
	return tx.Model(s).Select("*").Updates(s).Error
}

func (s *CLIDeviceSession) Renew(tx *gorm.DB, now, expiresAt time.Time) error {
	return tx.Model(s).Where("state = ? AND session_expires_at > ? AND session_expires_at < ?", CLIDeviceRedeemed, now, expiresAt).
		Update("session_expires_at", expiresAt).Error
}

func RevokeCLIDeviceSession(tx *gorm.DB, hash string) error {
	return tx.Model(&CLIDeviceSession{}).Where("token_hash = ? AND state = ?", hash, CLIDeviceRedeemed).
		Update("state", CLIDeviceRevoked).Error
}

func DeleteExpiredCLIDeviceSessions(tx *gorm.DB, now time.Time, limit int) (int64, error) {
	const deadline = "COALESCE(refresh_token_expires_at, session_expires_at, expires_at)"
	expired := tx.Model(&CLIDeviceSession{}).Select("id").
		Where(deadline+" <= ?", now).
		Order(deadline + ", id").Limit(limit)
	result := tx.Where("id IN (?) AND "+deadline+" <= ?", expired, now).Delete(&CLIDeviceSession{})
	return result.RowsAffected, result.Error
}
