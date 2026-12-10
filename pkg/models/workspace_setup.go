package models

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A plan holds the exact public files selected at preview. A committed factory
// ID means the entire workspace and its optional sync source were installed.
type WorkspaceSetup struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	RepositoryID   int64
	InstallationID int64
	Plan           datatypes.JSON
	FactoryID      *uuid.UUID
	PRFinished     bool
}

type workspaceSetupPath struct {
	RepositoryID int64
	Path         string
	SetupID      uuid.UUID
}

func FindWorkspaceSetup(tx *gorm.DB, org, user, id uuid.UUID) (*WorkspaceSetup, error) {
	var setup WorkspaceSetup
	err := tx.Where("id = ? AND organization_id = ? AND user_id = ?", id, org, user).First(&setup).Error
	return &setup, err
}

func LockWorkspaceSetup(tx *gorm.DB, org, user, id uuid.UUID) (*WorkspaceSetup, error) {
	return FindWorkspaceSetup(tx.Clauses(clause.Locking{Strength: "UPDATE"}), org, user, id)
}

// Serialize allocation before any row exists, including concurrent repeats of
// the same key and competing setups whose template files overlap.
func LockWorkspaceSetupAllocation(tx *gorm.DB, key string) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "workspace-setup:"+key).Error
}

func WorkspaceSetupPathsTaken(tx *gorm.DB, repository int64, paths []string) (bool, error) {
	var taken bool
	err := tx.Raw(`SELECT EXISTS (
        SELECT 1 FROM workspace_setup_paths AS reserved, unnest(?::text[]) AS wanted(path)
        WHERE reserved.repository_id = ? AND
            (reserved.path = wanted.path OR starts_with(reserved.path, wanted.path || '/') OR starts_with(wanted.path, reserved.path || '/'))
    )`, pq.Array(paths), repository).Scan(&taken).Error
	return taken, err
}

// Include pending previews so two commands can show distinct names before
// either one creates a workspace. The UI uses the same counted suffix.
func NextWorkspaceSetupName(tx *gorm.DB, org uuid.UUID, base string) (string, error) {
	var names []string
	err := tx.Raw(`SELECT lower(name) FROM factories WHERE organization_id=? AND deleted_at IS NULL
        UNION SELECT lower(plan->>'workspaceName') FROM workspace_setups
        WHERE organization_id=? AND factory_id IS NULL AND plan->>'workspaceName' IS NOT NULL`, org, org).Scan(&names).Error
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

func (s *WorkspaceSetup) Reserve(tx *gorm.DB, paths []string) error {
	if err := tx.Create(s).Error; err != nil {
		return err
	}
	rows := make([]workspaceSetupPath, 0, len(paths))
	for _, path := range paths {
		rows = append(rows, workspaceSetupPath{RepositoryID: s.RepositoryID, SetupID: s.ID, Path: path})
	}
	return tx.Create(&rows).Error
}

func (s *WorkspaceSetup) Install(tx *gorm.DB, factory uuid.UUID, plan datatypes.JSON) error {
	return tx.Model(s).Updates(map[string]any{"factory_id": factory, "plan": plan}).Error
}

func (s *WorkspaceSetup) FinishPR(tx *gorm.DB, plan datatypes.JSON) error {
	return tx.Model(s).Updates(map[string]any{"pr_finished": true, "plan": plan}).Error
}
