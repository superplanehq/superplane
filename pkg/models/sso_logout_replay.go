package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	SSOLogoutReplayUniversal   = "universal_logout"
	SSOLogoutReplayBackchannel = "oidc_backchannel_logout"
)

// SSOLogoutReplay stores a logout token ID until it can no longer be accepted.
type SSOLogoutReplay struct {
	ConnectionID uuid.UUID `gorm:"primaryKey"`
	Namespace    string    `gorm:"primaryKey"`
	JTI          string    `gorm:"primaryKey;column:jti"`
	ExpiresAt    time.Time
}

func (SSOLogoutReplay) TableName() string { return "sso_logout_replays" }

// ConsumeSSOLogoutReplay returns false without error if the token ID already exists in this namespace and connection.
func ConsumeSSOLogoutReplay(tx *gorm.DB, connectionID uuid.UUID, namespace, jti string, expiresAt time.Time) (bool, error) {
	result := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "connection_id"}, {Name: "namespace"}, {Name: "jti"}},
		DoNothing: true,
	}).Create(&SSOLogoutReplay{
		ConnectionID: connectionID,
		Namespace:    namespace,
		JTI:          jti,
		ExpiresAt:    expiresAt,
	})
	return result.RowsAffected == 1, result.Error
}

// DeleteExpiredSSOLogoutReplays removes token ids that can no longer be replayed.
func DeleteExpiredSSOLogoutReplays(tx *gorm.DB, now time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	// Replay rows use a composite key rather than an id.
	expired := tx.Model(&SSOLogoutReplay{}).Select("connection_id, namespace, jti").
		Where("expires_at <= ?", now).Order("expires_at, connection_id, namespace, jti").Limit(limit)
	result := tx.Where("(connection_id, namespace, jti) IN (?)", expired).Delete(&SSOLogoutReplay{})
	return result.RowsAffected, result.Error
}
