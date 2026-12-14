package models

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// WorkspaceSetup stores the response needed to retry a local template download.
type WorkspaceSetup struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	RepositoryID   int64
	InstallationID int64
	Plan           datatypes.JSON
	FactoryID      *uuid.UUID
}

func FindWorkspaceSetup(tx *gorm.DB, org, user, id uuid.UUID) (*WorkspaceSetup, error) {
	var setup WorkspaceSetup
	err := tx.Where("id = ? AND organization_id = ? AND user_id = ?", id, org, user).First(&setup).Error
	return &setup, err
}

// LockWorkspaceSetupAllocation serializes retries and workspace key allocation.
func LockWorkspaceSetupAllocation(tx *gorm.DB, key string) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "workspace-setup:"+key).Error
}

func NextWorkspaceSetupName(tx *gorm.DB, org uuid.UUID, base string) (string, error) {
	var names []string
	err := tx.Model(&Factory{}).Where("organization_id = ?", org).Pluck("lower(name)", &names).Error
	if err != nil {
		return "", err
	}
	taken := make(map[string]bool, len(names))
	for _, name := range names {
		taken[name] = true
	}
	name := base
	for suffix := 2; taken[strings.ToLower(name)]; suffix++ {
		name = fmt.Sprintf("%s %d", base, suffix)
	}
	return name, nil
}

func (s *WorkspaceSetup) Create(tx *gorm.DB) error {
	return tx.Create(s).Error
}
