package models

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FactoryWorkOrderArtifactVersion is one write of a keyed artifact.
// A run's outputs are the versions it wrote.
type FactoryWorkOrderArtifactVersion struct {
	ID          uuid.UUID
	ArtifactID  uuid.UUID
	WorkOrderID uuid.UUID
	Version     int64
	RunID       *uuid.UUID
	Data        datatypes.JSON
	CreatedAt   time.Time
}

func (FactoryWorkOrderArtifactVersion) TableName() string {
	return "factory_work_order_artifact_versions"
}

func recordArtifactVersion(tx *gorm.DB, artifact *FactoryWorkOrderArtifact, run *factory.RunRef) error {
	if artifact == nil || artifact.Key == nil || *artifact.Key == "" {
		return nil
	}
	version, err := artifact.LatestVersion(tx)
	if err != nil {
		return err
	}
	var runID *uuid.UUID
	if run != nil && run.ID != uuid.Nil {
		runID = &run.ID
	}
	return tx.Create(&FactoryWorkOrderArtifactVersion{
		ID:          uuid.New(),
		ArtifactID:  artifact.ID,
		WorkOrderID: artifact.WorkOrderID,
		Version:     version + 1,
		RunID:       runID,
		Data:        artifact.Data,
		CreatedAt:   time.Now(),
	}).Error
}

// LatestVersion is the newest stored version. Zero means the key has no history yet.
func (artifact *FactoryWorkOrderArtifact) LatestVersion(tx *gorm.DB) (int64, error) {
	var version int64
	err := tx.Model(&FactoryWorkOrderArtifactVersion{}).
		Where("artifact_id = ?", artifact.ID).
		Select("COALESCE(MAX(version), 0)").
		Scan(&version).Error
	return version, err
}

// ListArtifactVersionsByRun returns the versions one run wrote on this task.
func ListArtifactVersionsByRun(tx *gorm.DB, workOrderID, runID uuid.UUID) ([]FactoryWorkOrderArtifactVersion, error) {
	var versions []FactoryWorkOrderArtifactVersion
	err := tx.Where("work_order_id = ? AND run_id = ?", workOrderID, runID).
		Order("version ASC").
		Find(&versions).Error
	return versions, err
}

// CheckArtifactBaseVersion accepts a new key without a base version.
// An update must name the version the caller read.
func (o *FactoryWorkOrder) CheckArtifactBaseVersion(tx *gorm.DB, key string, base *int64) (*FactoryWorkOrderArtifact, int64, error) {
	existing, err := o.FindArtifactByKey(tx, key)
	if err != nil {
		if errors.Is(err, ErrFactoryWorkOrderArtifactNotFound) {
			if base != nil {
				return nil, 0, ErrArtifactVersionConflict
			}
			return nil, 0, nil
		}
		return nil, 0, err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", existing.ID).First(existing).Error; err != nil {
		return nil, 0, err
	}
	version, err := existing.LatestVersion(tx)
	if err != nil {
		return nil, 0, err
	}
	if base == nil {
		// Existing automations rewrite a key without a base. A chat revision
		// still names the version it read. See ChatRevisionRequiresArtifactBase.
		return existing, version, nil
	}
	if *base != version {
		return existing, version, ErrArtifactVersionConflict
	}
	return existing, version, nil
}

// ChatRevisionRequiresArtifactBase is true when this run revises a task
// through task chat. That write must name the version it read.
func ChatRevisionRequiresArtifactBase(tx *gorm.DB, runID uuid.UUID) (bool, error) {
	if runID == uuid.Nil {
		return false, nil
	}
	request, err := FindTaskChatRunRequestByRun(tx, runID)
	if err != nil {
		if errors.Is(err, ErrTaskChatNotFound) {
			return false, nil
		}
		return false, err
	}
	raw := strings.TrimSpace(string(request.Revision))
	return raw != "" && raw != "null" && raw != "{}", nil
}
