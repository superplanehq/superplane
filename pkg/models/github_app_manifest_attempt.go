package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GitHubAppManifestAttempt struct {
	IntegrationID uuid.UUID `gorm:"primaryKey"`
	AccountID     uuid.UUID
	CreationState string
	ExpiresAt     time.Time
	ClaimToken    *uuid.UUID
	ClaimUntil    *time.Time
}

func (GitHubAppManifestAttempt) TableName() string { return "github_app_manifest_attempts" }

// LockActiveIntegration serializes setup transitions on an active integration.
func LockActiveIntegration(tx *gorm.DB, orgID, integrationID uuid.UUID) (*Integration, error) {
	return FindIntegrationInTransaction(tx.Clauses(clause.Locking{Strength: "UPDATE"}), orgID, integrationID)
}

// FindGitHubAppManifestAttempt must be called with the integration locked if
// the caller will change the attempt or use it to authorize a write.
func FindGitHubAppManifestAttempt(tx *gorm.DB, integrationID uuid.UUID) (*GitHubAppManifestAttempt, error) {
	var attempt GitHubAppManifestAttempt
	err := tx.Where("integration_id = ?", integrationID).Take(&attempt).Error
	return &attempt, err
}

func (a *GitHubAppManifestAttempt) Replace(tx *gorm.DB) error {
	return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(a).Error
}

func (a *GitHubAppManifestAttempt) Claim(tx *gorm.DB, token uuid.UUID, until time.Time) error {
	return tx.Model(a).Updates(map[string]any{"claim_token": token, "claim_until": until}).Error
}

func ReleaseGitHubAppManifestClaim(db *gorm.DB, integrationID, token uuid.UUID) error {
	return db.Model(&GitHubAppManifestAttempt{}).
		Where("integration_id = ? AND claim_token = ?", integrationID, token).
		Updates(map[string]any{"claim_token": nil, "claim_until": nil}).Error
}

func (a *Integration) DeleteGitHubAppManifestAttempt(tx *gorm.DB) error {
	return tx.Where("integration_id = ?", a.ID).Delete(&GitHubAppManifestAttempt{}).Error
}
