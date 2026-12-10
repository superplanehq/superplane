package models

import (
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// WorkspaceTemplate contains the exact bytes reviewed by a platform admin.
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
	err := tx.Omit("Files").Order("handle").Find(&result).Error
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
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "workspace-templates:"+repository).Error; err != nil {
			return err
		}
		if err := tx.Where("repository = ?", repository).Delete(&WorkspaceTemplate{}).Error; err != nil {
			return err
		}
		if len(templates) == 0 {
			return nil
		}
		return tx.Create(&templates).Error
	})
}
