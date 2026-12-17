package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SlackEventReceipt struct {
	AppID      string `gorm:"primaryKey"`
	EventID    string `gorm:"primaryKey"`
	ReceivedAt time.Time
}

func FindSlackOAuthState(db *gorm.DB, stateHash string) (*Integration, error) {
	var integration Integration
	err := db.Where("app_name = 'slack' AND metadata->>'oauthStateHash' = ?", stateHash).First(&integration).Error
	return &integration, err
}

func LockSlackIntegration(tx *gorm.DB, id uuid.UUID) (*Integration, error) {
	var integration Integration
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND app_name = 'slack'", id).First(&integration).Error
	return &integration, err
}

func (a *Integration) SaveSlackOAuthMetadata(tx *gorm.DB) error {
	return tx.Model(a).Update("metadata", a.Metadata).Error
}

func (a *Integration) ConsumeSlackOAuthAction(tx *gorm.DB) error {
	a.BrowserAction = nil
	return tx.Model(a).Update("browser_action", nil).Error
}

func (a *Integration) SetSlackOAuthError(tx *gorm.DB, stateHash, description string) error {
	return tx.Model(a).Where("metadata->>'oauthStateHash' = ?", stateHash).
		Updates(map[string]any{"state": IntegrationStateError, "state_description": description}).Error
}

// FindSlackOAuthWorkspace includes soft-deleted connections until their cleanup finishes.
func FindSlackOAuthWorkspace(tx *gorm.DB, appID, teamID string) (*Integration, error) {
	var integration Integration
	err := tx.Unscoped().Where("app_name = 'slack' AND metadata->>'oauthAppId' = ? AND metadata->>'team_id' = ?", appID, teamID).
		First(&integration).Error
	return &integration, err
}

func LockSlackOAuthWorkspace(tx *gorm.DB, appID, teamID string) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?), hashtext(?))", appID, teamID).Error
}

func ListSlackOAuthWorkspaces(tx *gorm.DB, appID string, teamIDs []string) ([]Integration, error) {
	var integrations []Integration
	err := tx.Where("app_name = 'slack' AND state = ? AND metadata->>'oauthAppId' = ? AND metadata->>'team_id' IN ?",
		IntegrationStateReady, appID, teamIDs).Order("id").Find(&integrations).Error
	return integrations, err
}

func RecordSlackEvent(tx *gorm.DB, appID, eventID string) (bool, error) {
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SlackEventReceipt{
		AppID: appID, EventID: eventID, ReceivedAt: time.Now().UTC(),
	})
	return result.RowsAffected == 1, result.Error
}

func DeleteExpiredSlackEvents(tx *gorm.DB, cutoff time.Time, limit int) error {
	return tx.Exec(`DELETE FROM slack_event_receipts WHERE (app_id, event_id) IN
		(SELECT app_id, event_id FROM slack_event_receipts WHERE received_at < ? LIMIT ?)`, cutoff, limit).Error
}
