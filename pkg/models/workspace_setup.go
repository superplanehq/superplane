package models

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// LockWorkspaceSetupAllocation serializes workspace key allocation.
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
