package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GitLabOAuthAttempt struct {
	IntegrationID     uuid.UUID `gorm:"primaryKey"`
	OrganizationID    uuid.UUID
	AccountID         uuid.UUID
	SessionID         uuid.UUID
	StateHash         string
	ConfigurationHash string
	ExpiresAt         time.Time
	Claimed           bool
}

func (*GitLabOAuthAttempt) TableName() string { return "gitlab_oauth_attempts" }

func (a *Integration) ReloadForGitLabOAuth(tx *gorm.DB) (*Integration, error) {
	var current Integration
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND organization_id = ? AND app_name = 'gitlab'", a.ID, a.OrganizationID).
		First(&current).Error
	return &current, err
}

func (a *Integration) MarkGitLabOAuthStarted(tx *gorm.DB) error {
	return tx.Model(a).Update("updated_at", time.Now()).Error
}

// SaveGitLabSync saves only a current sync snapshot. It also takes the row lock
// before the caller applies the buffered credential writes in the same transaction.
func (a *Integration) SaveGitLabSync(tx *gorm.DB) (bool, error) {
	fields := a.callbackFields()
	fields["configuration"] = a.Configuration
	fields["installation_name"] = a.InstallationName
	result := tx.Model(&Integration{}).Where("id = ? AND updated_at IS NOT DISTINCT FROM ?", a.ID, a.UpdatedAt).Updates(fields)
	return result.RowsAffected == 1, result.Error
}

func (a *GitLabOAuthAttempt) Replace(tx *gorm.DB) error {
	return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(a).Error
}

func (a *GitLabOAuthAttempt) Claim(tx *gorm.DB) (bool, error) {
	result := tx.Model(a).
		Where("organization_id = ? AND account_id = ? AND session_id = ?", a.OrganizationID, a.AccountID, a.SessionID).
		Where("state_hash = ? AND configuration_hash = ? AND expires_at > ? AND NOT claimed", a.StateHash, a.ConfigurationHash, time.Now()).
		Update("claimed", true)
	return result.RowsAffected == 1, result.Error
}

// RemoveClaim runs in the credential transaction. A newer attempt replaces the claim.
func (a *GitLabOAuthAttempt) RemoveClaim(tx *gorm.DB) (bool, error) {
	result := tx.Where("state_hash = ? AND claimed", a.StateHash).Delete(a)
	return result.RowsAffected == 1, result.Error
}
