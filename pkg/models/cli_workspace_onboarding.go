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

// CLIOrganizationOnboarding lasts across cancelled and expired browser requests.
type CLIOrganizationOnboarding struct {
	AttemptID uuid.UUID `json:"attempt_id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
}

func (o *Organization) IsPendingCLIWorkspaceOnboarding(accountID uuid.UUID) bool {
	return o.CLIWorkspaceOnboarding != nil && o.CreatedByAccountID != nil && *o.CreatedByAccountID == accountID
}

func (o *Organization) SetCLIWorkspaceOnboarding(tx *gorm.DB, attemptID uuid.UUID) error {
	o.CLIWorkspaceOnboarding = &CLIOrganizationOnboarding{AttemptID: attemptID, Name: o.Name, Slug: o.Slug}
	return tx.Model(o).Select("cli_workspace_onboarding").UpdateColumns(o).Error
}

// FinishCLIWorkspaceOnboarding passes the pending first-run state to the confirmed workspace.
func (o *Organization) FinishCLIWorkspaceOnboarding(tx *gorm.DB, workspace *Factory, owner string) error {
	initial := o.CLIWorkspaceOnboarding
	if err := o.nameFromInitialIdentity(tx, initial.Name, initial.Slug, owner); err != nil {
		return err
	}
	if !workspace.IsInitialOnboarding() {
		if err := workspace.SetInitialOnboardingAttempt(tx, initial.AttemptID); err != nil {
			return err
		}
	}
	return o.ClearCLIWorkspaceOnboarding(tx)
}

// ClearCLIWorkspaceOnboarding removes the organization marker after its
// initial onboarding state moves to a workspace.
func (o *Organization) ClearCLIWorkspaceOnboarding(tx *gorm.DB) error {
	if err := tx.Model(o).UpdateColumn("cli_workspace_onboarding", nil).Error; err != nil {
		return err
	}
	o.CLIWorkspaceOnboarding = nil
	return nil
}

func ListCLIOrganizations(tx *gorm.DB, accountID uuid.UUID) ([]Organization, error) {
	var organizations []Organization
	err := tx.Model(&Organization{}).Joins("JOIN users ON users.organization_id = organizations.id").
		Where("users.account_id = ? AND users.type = ? AND users.deleted_at IS NULL", accountID, UserTypeHuman).
		Order("organizations.name, organizations.slug").Find(&organizations).Error
	return organizations, err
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

// ReserveDecision marks the request before the browser checks providers
// outside the transaction. A later decision invalidates the earlier check.
func (r *CLIWorkspaceOnboarding) ReserveDecision(tx *gorm.DB) (string, error) {
	if err := r.Save(tx); err != nil {
		return "", err
	}
	return r.DecisionRevision(tx)
}

func (r *CLIWorkspaceOnboarding) DecisionRevision(tx *gorm.DB) (string, error) {
	// PostgreSQL changes xmin whenever a transaction writes this row.
	var revision string
	err := tx.Model(r).Select("xmin::text").Where("id = ?", r.ID).Scan(&revision).Error
	return revision, err
}

func DeleteExpiredCLIWorkspaceOnboardings(tx *gorm.DB, now time.Time, limit int) (int64, error) {
	expired := tx.Model(&CLIWorkspaceOnboarding{}).Select("id").Where("expires_at <= ?", now).Order("expires_at, id").Limit(limit)
	result := tx.Where("id IN (?)", expired).Delete(&CLIWorkspaceOnboarding{})
	return result.RowsAffected, result.Error
}
