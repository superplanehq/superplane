package models

import (
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrWorkspaceTemplateRevisionChanged = errors.New("workspace template repository revision changed")

// WorkspaceTemplate contains the exact bytes pinned for workspace setup.
type WorkspaceTemplate struct {
	Handle       string `gorm:"primaryKey"`
	Description  string
	Repository   string
	SHA          string
	ManifestPath string
	Files        map[string]string `gorm:"serializer:json;type:jsonb"`
}

func ListWorkspaceTemplates(tx *gorm.DB) ([]WorkspaceTemplate, error) {
	var result []WorkspaceTemplate
	// The list needs the manifest for the display name, but not the rest of the bundle.
	err := tx.Select(`handle, description, repository, sha, manifest_path,
		jsonb_build_object(manifest_path, files -> manifest_path) AS files`).Order("handle").Find(&result).Error
	return result, err
}

// A setup transaction holds this lock through creation, serializing with withdrawal.
func ResolveWorkspaceTemplate(tx *gorm.DB, handle string) (*WorkspaceTemplate, error) {
	var row WorkspaceTemplate
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("handle = ?", strings.ToLower(handle)).Take(&row).Error
	return &row, err
}

// ReplaceWorkspaceTemplateRepository replaces a whole reviewed revision atomically.
// An empty replacement withdraws the repository.
func ReplaceWorkspaceTemplateRepository(db *gorm.DB, repository string, templates []WorkspaceTemplate) error {
	return replaceWorkspaceTemplateRepository(db, repository, templates, nil)
}

// RefreshWorkspaceTemplateRepository only replaces the revision the admin saw.
func RefreshWorkspaceTemplateRepository(db *gorm.DB, repository, expectedSHA string, templates []WorkspaceTemplate) error {
	return replaceWorkspaceTemplateRepository(db, repository, templates, &expectedSHA)
}

func replaceWorkspaceTemplateRepository(db *gorm.DB, repository string, templates []WorkspaceTemplate, expectedSHA *string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "workspace-templates:"+repository).Error; err != nil {
			return err
		}
		existing := tx.Where("repository = ?", repository)
		if expectedSHA != nil {
			existing = existing.Where("sha = ?", *expectedSHA)
		}
		removed := existing.Delete(&WorkspaceTemplate{})
		if removed.Error != nil {
			return removed.Error
		}
		if expectedSHA != nil && removed.RowsAffected == 0 {
			return ErrWorkspaceTemplateRevisionChanged
		}
		if len(templates) == 0 {
			return nil
		}
		return tx.Create(&templates).Error
	})
}
