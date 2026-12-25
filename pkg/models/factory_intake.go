package models

import (
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	FactoryIntakeSourceGitHubIssues       = "github-issues"
	FactoryIntakeSourceSentryExceptions   = "sentry-exceptions"
	FactoryIntakeSourcePagerDutyIncidents = "pagerduty-incidents"
	FactoryIntakeSourceJiraIssues         = "jira-issues"
	FactoryIntakeSourceDependabotAlerts   = "dependabot-alerts"
	FactoryIntakeSourceDatadog            = "datadog"
	FactoryIntakeSourceLinearIssues       = "linear-issues"
	FactoryIntakeSourceWebhook            = "webhook"
	FactoryIntakeSourceSlackMentions      = "slack-mentions"

	FactoryIntakeInitialImportStatusUnspecified = "unspecified"
	FactoryIntakeInitialImportStatusPending     = "pending"
	FactoryIntakeInitialImportStatusCompleted   = "completed"
	FactoryIntakeInitialImportStatusFailed      = "failed"
	FactoryIntakeInitialImportStatusSkipped     = "skipped"

	factoryIntakeCanvasUniqueConstraint = "idx_factory_intakes_canvas_id"
)

var (
	ErrFactoryIntakeNotFound       = errors.New("factory intake not found")
	ErrFactoryIntakeCanvasInUse    = errors.New("canvas already implements a factory intake")
	ErrFactoryIntakeSourceInvalid  = errors.New("factory intake source is not valid")
	ErrFactoryIntakeCanvasRequired = errors.New("factory intake canvas is required")
)

var factoryIntakeSources = []string{
	FactoryIntakeSourceGitHubIssues,
	FactoryIntakeSourceSentryExceptions,
	FactoryIntakeSourcePagerDutyIncidents,
	FactoryIntakeSourceJiraIssues,
	FactoryIntakeSourceDependabotAlerts,
	FactoryIntakeSourceDatadog,
	FactoryIntakeSourceLinearIssues,
	FactoryIntakeSourceWebhook,
	FactoryIntakeSourceSlackMentions,
}

// FactoryIntake declares that a factory canvas listens to an external source,
// scores what it receives, and creates backlog work orders. The row owns
// identity; the canvas graph owns behavior.
type FactoryIntake struct {
	ID                     uuid.UUID
	OrganizationID         uuid.UUID
	FactoryID              uuid.UUID
	CanvasID               uuid.UUID
	Source                 string
	InitialImportStatus    string
	InitialImportItemCount *int
	PausedAt               *time.Time
	CreatedAt              time.Time
	UpdatedAt              time.Time

	Canvas *Canvas `gorm:"foreignKey:CanvasID"`
}

func ValidFactoryIntakeSource(source string) bool {
	return slices.Contains(factoryIntakeSources, source)
}

func (FactoryIntake) TableName() string {
	return "factory_intakes"
}

// Name is the intake's display name, which is the canvas name. Intakes are
// renamed by renaming their canvas, so the name is never stored twice.
func (i *FactoryIntake) Name() string {
	if i.Canvas == nil {
		return ""
	}
	return i.Canvas.Name
}

func (i *FactoryIntake) Paused() bool {
	return i.PausedAt != nil
}

func MapFactoryIntakeCanvasUniqueConstraintError(err error) error {
	if err == nil {
		return nil
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == factoryIntakeCanvasUniqueConstraint {
		return ErrFactoryIntakeCanvasInUse
	}

	return err
}

func (f *Factory) CreateIntake(tx *gorm.DB, canvasID uuid.UUID, source string) (*FactoryIntake, error) {
	if canvasID == uuid.Nil {
		return nil, ErrFactoryIntakeCanvasRequired
	}
	if !ValidFactoryIntakeSource(source) {
		return nil, ErrFactoryIntakeSourceInvalid
	}

	now := time.Now()
	intake := &FactoryIntake{
		ID:                  uuid.New(),
		OrganizationID:      f.OrganizationID,
		FactoryID:           f.ID,
		CanvasID:            canvasID,
		Source:              source,
		InitialImportStatus: FactoryIntakeInitialImportStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	if err := tx.Clauses(clause.Returning{}).Create(intake).Error; err != nil {
		return nil, MapFactoryIntakeCanvasUniqueConstraintError(err)
	}

	return intake, nil
}

func (i *FactoryIntake) CompleteInitialImport(tx *gorm.DB, itemCount int) error {
	return i.updateInitialImport(tx, FactoryIntakeInitialImportStatusCompleted, &itemCount)
}

func (i *FactoryIntake) FailInitialImport(tx *gorm.DB) error {
	return i.updateInitialImport(tx, FactoryIntakeInitialImportStatusFailed, nil)
}

func (i *FactoryIntake) SkipInitialImport(tx *gorm.DB) error {
	return i.updateInitialImport(tx, FactoryIntakeInitialImportStatusSkipped, nil)
}

func (i *FactoryIntake) SetPaused(tx *gorm.DB, paused bool) error {
	now := time.Now()
	var pausedAt *time.Time
	if paused {
		pausedAt = &now
	}
	if err := tx.Model(i).Select("paused_at", "updated_at").Updates(map[string]any{
		"paused_at":  pausedAt,
		"updated_at": now,
	}).Error; err != nil {
		return err
	}

	i.PausedAt = pausedAt
	i.UpdatedAt = now
	return nil
}

func (i *FactoryIntake) updateInitialImport(tx *gorm.DB, status string, itemCount *int) error {
	now := time.Now()
	if err := tx.Model(i).Updates(map[string]any{
		"initial_import_status":     status,
		"initial_import_item_count": itemCount,
		"updated_at":                now,
	}).Error; err != nil {
		return err
	}

	i.InitialImportStatus = status
	i.InitialImportItemCount = itemCount
	i.UpdatedAt = now
	return nil
}

func (f *Factory) FindIntake(tx *gorm.DB, intakeID uuid.UUID) (*FactoryIntake, error) {
	var intake FactoryIntake
	err := liveCanvasIntakes(tx).
		Where("factory_intakes.organization_id = ? AND factory_intakes.factory_id = ? AND factory_intakes.id = ?", f.OrganizationID, f.ID, intakeID).
		First(&intake).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryIntakeNotFound
		}
		return nil, err
	}

	return &intake, nil
}

func FindFactoryIntakeByCanvasID(tx *gorm.DB, canvasID uuid.UUID) (*FactoryIntake, error) {
	var intake FactoryIntake
	err := liveCanvasIntakes(tx).
		Where("factory_intakes.canvas_id = ?", canvasID).
		First(&intake).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryIntakeNotFound
		}
		return nil, err
	}

	return &intake, nil
}

func (f *Factory) ListIntakes(tx *gorm.DB) ([]FactoryIntake, error) {
	var intakes []FactoryIntake
	err := liveCanvasIntakes(tx).
		Where("factory_intakes.organization_id = ? AND factory_intakes.factory_id = ?", f.OrganizationID, f.ID).
		Order("factory_intakes.created_at ASC").
		Order("factory_intakes.id ASC").
		Find(&intakes).
		Error
	if err != nil {
		return nil, err
	}

	return intakes, nil
}

func (i *FactoryIntake) Delete(tx *gorm.DB) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := backfillTaskSourceBeforeCanvasRemoval(tx, i.CanvasID); err != nil {
			return err
		}
		return tx.Where("id = ?", i.ID).Delete(&FactoryIntake{}).Error
	})
}

// ListFactoryIntakesBySourceAfterID scans live intakes in bounded startup batches.
func ListFactoryIntakesBySourceAfterID(tx *gorm.DB, source string, after uuid.UUID, limit int) ([]FactoryIntake, error) {
	var intakes []FactoryIntake
	err := liveCanvasIntakes(tx).Where("factory_intakes.source = ? AND factory_intakes.id > ?", source, after).
		Order("factory_intakes.id ASC").Limit(limit).Find(&intakes).Error
	return intakes, err
}

// DeleteFactoryIntakesByCanvas removes the intakes a canvas implements. The
// canvas reference is a RESTRICT foreign key, so canvas deletion has to call
// this before the canvas row goes away.
func DeleteFactoryIntakesByCanvas(tx *gorm.DB, canvasID uuid.UUID) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := backfillTaskSourceBeforeCanvasRemoval(tx, canvasID); err != nil {
			return err
		}
		return tx.Where("canvas_id = ?", canvasID).Delete(&FactoryIntake{}).Error
	})
}

// FindFactoryIntakesByCanvasIDs reads attachments for loaded canvases so callers can check ownership.
func FindFactoryIntakesByCanvasIDs(tx *gorm.DB, canvasIDs []uuid.UUID) ([]FactoryIntake, error) {
	if len(canvasIDs) == 0 {
		return nil, nil
	}
	var intakes []FactoryIntake
	err := tx.Where("canvas_id IN ?", canvasIDs).Find(&intakes).Error
	return intakes, err
}

// liveCanvasIntakes scopes intakes to canvases that still exist. A soft-deleted
// canvas leaves its intake row behind until the cleanup worker hard-deletes the
// canvas, and a deleted intake must not surface in the meantime.
func liveCanvasIntakes(tx *gorm.DB) *gorm.DB {
	return tx.
		Joins("JOIN workflows ON workflows.id = factory_intakes.canvas_id AND workflows.deleted_at IS NULL").
		Preload("Canvas")
}
