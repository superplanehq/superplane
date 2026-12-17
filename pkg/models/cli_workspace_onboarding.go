package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CLIWorkspaceOnboarding struct {
	ID             uuid.UUID
	SessionID      uuid.UUID
	AccountID      uuid.UUID
	OrganizationID *uuid.UUID
	Repository     string
	RepositoryHost string
	Status         string
	ExpiresAt      time.Time
}

func ListCLIOrganizations(tx *gorm.DB, accountID uuid.UUID) ([]Organization, error) {
	var organizations []Organization
	err := tx.Model(&Organization{}).Joins("JOIN users ON users.organization_id = organizations.id").
		Where("users.account_id = ? AND users.type = ? AND users.deleted_at IS NULL", accountID, UserTypeHuman).
		Order("organizations.name, organizations.slug").Find(&organizations).Error
	return organizations, err
}

func (o *Organization) NameFromCLIRepository(tx *gorm.DB, accountID uuid.UUID, owner string) error {
	if !o.CLINamePending || o.CreatedByAccountID == nil || *o.CreatedByAccountID != accountID {
		return nil
	}
	slug, err := GenerateUniqueOrganizationSlug(tx, owner, o.ID)
	if err != nil {
		return err
	}
	return tx.Model(o).Where("cli_name_pending AND created_by_account_id = ?", accountID).
		Updates(map[string]any{"name": owner, "slug": slug, "cli_name_pending": false}).Error
}

func FindCLIWorkspaceOnboarding(tx *gorm.DB, id, accountID uuid.UUID) (*CLIWorkspaceOnboarding, error) {
	var request CLIWorkspaceOnboarding
	err := tx.First(&request, "id = ? AND account_id = ?", id, accountID).Error
	return &request, err
}

func LockCLIWorkspaceOnboarding(tx *gorm.DB, id, accountID uuid.UUID) (*CLIWorkspaceOnboarding, error) {
	return FindCLIWorkspaceOnboarding(tx.Clauses(clause.Locking{Strength: "UPDATE"}), id, accountID)
}

func (r *CLIWorkspaceOnboarding) Save(tx *gorm.DB) error {
	result := tx.Model(r).Where("status = 'pending' AND expires_at > clock_timestamp()").
		Select("organization_id", "repository", "repository_host", "status").Updates(r)
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}

func DeleteExpiredCLIWorkspaceOnboardings(tx *gorm.DB, now time.Time, limit int) (int64, error) {
	expired := tx.Model(&CLIWorkspaceOnboarding{}).Select("id").Where("expires_at <= ?", now).Order("expires_at, id").Limit(limit)
	result := tx.Where("id IN (?)", expired).Delete(&CLIWorkspaceOnboarding{})
	return result.RowsAffected, result.Error
}
