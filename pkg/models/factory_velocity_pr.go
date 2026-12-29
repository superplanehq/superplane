package models

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const FactoryVelocityPRRefreshInterval = 30 * time.Minute

// FactoryVelocityPR stores GitHub timestamps, independent of when a task
// starts tracking the PR. The sync owns these rows for its repository.
type FactoryVelocityPR struct {
	FactoryID    uuid.UUID `gorm:"primaryKey"`
	Repository   string    `gorm:"primaryKey"`
	Number       int64     `gorm:"primaryKey;autoIncrement:false"`
	OpenedAt     time.Time
	UpdatedAt    time.Time `gorm:"autoUpdateTime:false"`
	MergedAt     *time.Time
	ClosedAt     *time.Time
	CreatedByApp bool
}

func (FactoryVelocityPR) TableName() string {
	return "factory_velocity_pull_requests"
}

// Retain 180 days of repository activity, including recent merges of older PRs.
func FactoryVelocityPRHistoryStart(now time.Time) time.Time {
	return now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -180)
}

// StorePullRequests runs under LockClaim. Preserve the lease timestamp
// until the caller records progress for the original merge report.
func (s *FactoryVelocitySync) StorePullRequests(tx *gorm.DB, rows []FactoryVelocityPR, syncedAt time.Time, nextPage int, resumeFrom *time.Time) error {
	for i := range rows {
		if rows[i].FactoryID != s.FactoryID || rows[i].Repository != s.ScopeRepository {
			return fmt.Errorf("pull request %s#%d is outside the claimed repository", rows[i].Repository, rows[i].Number)
		}
	}
	result := tx.Model(&FactoryVelocitySync{}).
		Where("factory_id = ? AND scope_repository = ? AND updated_at = ?", s.FactoryID, s.ScopeRepository, s.UpdatedAt).
		UpdateColumns(map[string]any{
			"pr_synced_at": syncedAt, "pr_next_page": nextPage, "pr_resume_from": resumeFrom, "pr_host": s.PRHost,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	if len(rows) > 0 {
		err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "factory_id"}, {Name: "repository"}, {Name: "number"}},
			DoUpdates: clause.AssignmentColumns([]string{"updated_at", "merged_at", "closed_at", "created_by_app"}),
			Where:     clause.Where{Exprs: []clause.Expression{gorm.Expr("factory_velocity_pull_requests.updated_at < EXCLUDED.updated_at")}},
		}).CreateInBatches(rows, factoryVelocityRepositoryMergeBatchSize).Error
		if err != nil {
			return err
		}
	}
	start := FactoryVelocityPRHistoryStart(syncedAt)
	return tx.Where("factory_id = ? AND repository = ?", s.FactoryID, s.ScopeRepository).
		Where("opened_at < ? AND (merged_at IS NULL OR merged_at < ?)", start, start).
		Delete(&FactoryVelocityPR{}).Error
}
