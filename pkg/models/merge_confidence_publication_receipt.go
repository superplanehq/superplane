package models

import (
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MergeConfidencePublication records the first accepted result even after the
// broadcast worker deletes its queued message.
type MergeConfidencePublication struct {
	RunID         uuid.UUID `gorm:"primaryKey"`
	PullRequestID uuid.UUID `gorm:"primaryKey"`
	OverallScore  float64
	OverallLevel  string
}

func (p *MergeConfidencePublication) TableName() string { return "merge_confidence_publications" }

// PublishOnce commits the receipt and the queued broadcast in one transaction.
func (p *MergeConfidencePublication) PublishOnce(db *gorm.DB, queue func(*gorm.DB, *MergeConfidencePublication) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		key := "merge-confidence:" + p.RunID.String() + ":" + p.PullRequestID.String()
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", key).Error; err != nil {
			return err
		}
		var accepted MergeConfidencePublication
		err := tx.Where("run_id = ? AND pull_request_id = ?", p.RunID, p.PullRequestID).Take(&accepted).Error
		if err == nil {
			*p = accepted
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := queue(tx, p); err != nil {
			return err
		}
		return tx.Create(p).Error
	})
}
