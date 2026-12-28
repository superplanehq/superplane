package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CLIRefreshToken reserves both hashes while the pair is current and retains
// the consumed pair and successor proof for replay detection after rotation.
type CLIRefreshToken struct {
	Hash            string `gorm:"primaryKey"`
	SessionID       uuid.UUID
	AccessHash      string
	RetainUntil     time.Time
	RetryUntil      *time.Time
	NextAccessHash  *string
	NextRefreshHash *string
}

func FindCLIRefreshToken(tx *gorm.DB, hash string) (*CLIRefreshToken, error) {
	var token CLIRefreshToken
	err := tx.First(&token, "hash = ?", hash).Error
	return &token, err
}

func (t *CLIRefreshToken) Reserve(tx *gorm.DB) (bool, error) {
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(t)
	return result.RowsAffected == 1, result.Error
}

func (t *CLIRefreshToken) Consume(tx *gorm.DB, nextAccess, nextRefresh string, retryUntil time.Time) error {
	return tx.Model(t).Updates(map[string]any{
		"next_access_hash": nextAccess, "next_refresh_hash": nextRefresh, "retry_until": retryUntil,
	}).Error
}

func DeleteExpiredCLIRefreshTokens(tx *gorm.DB, now time.Time, limit int) error {
	const deadline = "GREATEST(retain_until, retry_until)"
	expired := tx.Model(&CLIRefreshToken{}).Select("hash").
		Where(deadline+" <= ?", now).Order(deadline + ", hash").Limit(limit)
	return tx.Where("hash IN (?) AND "+deadline+" <= ?", expired, now).Delete(&CLIRefreshToken{}).Error
}
