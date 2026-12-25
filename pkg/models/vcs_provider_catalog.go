package models

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type VCSProviderInstallation struct {
	Provider             string `gorm:"primaryKey"`
	InstallationID       int64  `gorm:"primaryKey"`
	AccountID            *int64
	AccountLogin         string
	AccountType          string
	HTMLURL              string `gorm:"column:html_url"`
	RepositorySelection  string
	SuspendedAt          *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
	RequestApprovedUntil *time.Time
}

func (VCSProviderInstallation) TableName() string {
	return "vcs_provider_installations"
}

type VCSProviderRepository struct {
	Provider              string `gorm:"primaryKey"`
	RepositoryID          int64  `gorm:"primaryKey"`
	InstallationID        int64
	FullName              string
	Private               bool
	DefaultBranch         string
	CollaboratorsSyncedAt *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

func (VCSProviderRepository) TableName() string {
	return "vcs_provider_repositories"
}

type VCSProviderRepositoryCollaborator struct {
	Provider       string `gorm:"primaryKey"`
	RepositoryID   int64  `gorm:"primaryKey"`
	ProviderUserID int64  `gorm:"primaryKey"`
	ProviderLogin  string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (VCSProviderRepositoryCollaborator) TableName() string {
	return "vcs_provider_repository_collaborators"
}

type VCSProviderInstallRequest struct {
	Provider       string `gorm:"primaryKey"`
	RequestID      int64  `gorm:"primaryKey"`
	AccountID      *int64
	AccountLogin   string
	AccountType    string
	RequesterID    int64
	RequesterLogin string
	RequestedAt    time.Time
	UpdatedAt      time.Time
}

func (VCSProviderInstallRequest) TableName() string {
	return "vcs_provider_install_requests"
}

// VCSProviderInstallRequestRefresh asks the catalog worker to read the
// provider's install request list often until RefreshUntil.
type VCSProviderInstallRequestRefresh struct {
	Provider     string `gorm:"primaryKey"`
	RefreshUntil time.Time
	UpdatedAt    time.Time
}

func (VCSProviderInstallRequestRefresh) TableName() string {
	return "vcs_provider_install_request_refreshes"
}

type VCSProviderRepositorySyncPriority int16

const (
	VCSProviderRepositorySyncPriorityBackground  VCSProviderRepositorySyncPriority = 0
	VCSProviderRepositorySyncPriorityInteractive VCSProviderRepositorySyncPriority = 100
)

type VCSProviderRepositorySyncJob struct {
	Provider     string `gorm:"primaryKey"`
	RepositoryID int64  `gorm:"primaryKey"`
	RunAt        time.Time
	Priority     VCSProviderRepositorySyncPriority
	Attempts     int
	LockedAt     *time.Time
	LastError    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (VCSProviderRepositorySyncJob) TableName() string {
	return "vcs_provider_repository_sync_jobs"
}

type VCSProviderInstallationReconcileJob struct {
	Provider       string `gorm:"primaryKey"`
	InstallationID int64  `gorm:"primaryKey"`
	RunAt          time.Time
	Attempts       int
	LockedAt       *time.Time
	LastError      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (VCSProviderInstallationReconcileJob) TableName() string {
	return "vcs_provider_installation_reconcile_jobs"
}

// VCSProviderInstallationReconcileRequester links an installation to the
// organization that installed or updated it. The row outlives the reconcile
// job until the collaborator sync of that installation finishes, so the
// organization sees that sync.
type VCSProviderInstallationReconcileRequester struct {
	Provider       string    `gorm:"primaryKey"`
	InstallationID int64     `gorm:"primaryKey"`
	OrganizationID uuid.UUID `gorm:"primaryKey"`
	CreatedAt      time.Time
}

func (VCSProviderInstallationReconcileRequester) TableName() string {
	return "vcs_provider_installation_reconcile_requesters"
}

type VCSProviderReconcileJob struct {
	Provider  string `gorm:"primaryKey"`
	RunAt     time.Time
	Attempts  int
	LockedAt  *time.Time
	LastError string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (VCSProviderReconcileJob) TableName() string {
	return "vcs_provider_reconcile_jobs"
}

type VCSProviderCatalogScheduleKind string

const (
	VCSProviderCatalogScheduleReconcile VCSProviderCatalogScheduleKind = "reconcile"
	VCSProviderCatalogScheduleSweep     VCSProviderCatalogScheduleKind = "sweep"
)

// VCSProviderCatalogSchedule holds the next run of each periodic catalog
// task. Worker replicas share it, so one replica runs each task per interval.
type VCSProviderCatalogSchedule struct {
	Provider        string `gorm:"primaryKey"`
	NextReconcileAt time.Time
	NextSweepAt     time.Time
	UpdatedAt       time.Time
}

func (VCSProviderCatalogSchedule) TableName() string {
	return "vcs_provider_catalog_schedules"
}

type VCSProviderIntegrationBinding struct {
	IntegrationID  uuid.UUID `gorm:"primaryKey"`
	OrganizationID uuid.UUID
	Provider       string
	InstallationID int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (VCSProviderIntegrationBinding) TableName() string {
	return "vcs_provider_integration_bindings"
}

type VCSProviderIntegrationRepository struct {
	IntegrationID uuid.UUID `gorm:"primaryKey"`
	Provider      string    `gorm:"primaryKey"`
	RepositoryID  int64     `gorm:"primaryKey"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (VCSProviderIntegrationRepository) TableName() string {
	return "vcs_provider_integration_repositories"
}

type AccessibleVCSProviderRepository struct {
	VCSProviderRepository
	AccountLogin string
	AccountType  string
}

// GrantedVCSProviderRepository identifies the organization integration that grants task access.
type GrantedVCSProviderRepository struct {
	AccessibleVCSProviderRepository
	IntegrationID uuid.UUID
}

func UpsertVCSProviderInstallation(tx *gorm.DB, installation *VCSProviderInstallation) error {
	if installation == nil || installation.InstallationID <= 0 {
		return errors.New("VCS provider installation id is required")
	}
	provider, err := normalizeVCSProvider(installation.Provider)
	if err != nil {
		return err
	}
	installation.Provider = provider

	installation.AccountLogin = strings.TrimSpace(installation.AccountLogin)
	installation.AccountType = strings.TrimSpace(installation.AccountType)
	installation.HTMLURL = strings.TrimSpace(installation.HTMLURL)
	installation.RepositorySelection = strings.TrimSpace(installation.RepositorySelection)

	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "provider"}, {Name: "installation_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"account_id",
			"account_login",
			"account_type",
			"html_url",
			"repository_selection",
			"suspended_at",
			"updated_at",
		}),
	}).Create(installation).Error
}

func FindVCSProviderInstallation(tx *gorm.DB, provider string, installationID int64) (*VCSProviderInstallation, error) {
	var installation VCSProviderInstallation
	if err := tx.Where("provider = ? AND installation_id = ?", provider, installationID).First(&installation).Error; err != nil {
		return nil, err
	}
	return &installation, nil
}

// RecordRequestApproval preserves confirmation evidence when the pending request is removed.
func (i *VCSProviderInstallation) RecordRequestApproval(tx *gorm.DB, until time.Time) error {
	requested, err := HasVCSProviderInstallRequestForAccount(tx, i.Provider, i.AccountID, i.AccountLogin)
	if err != nil || !requested {
		return err
	}
	return tx.Model(i).Where("request_approved_until IS NULL").UpdateColumn("request_approved_until", until).Error
}

func DeleteVCSProviderInstallation(tx *gorm.DB, provider string, installationID int64) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		_, err := FindVCSProviderInstallation(tx.Clauses(clause.Locking{Strength: "UPDATE"}), provider, installationID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return deleteLockedVCSProviderInstallations(tx, provider, []int64{installationID})
	})
}

func DeleteVCSProviderInstallationsMissingFromSnapshot(
	tx *gorm.DB,
	provider string,
	installationIDs []int64,
	observedBefore time.Time,
) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}

	return tx.Transaction(func(tx *gorm.DB) error {
		query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("provider = ? AND updated_at <= ?", provider, observedBefore)
		if len(installationIDs) > 0 {
			query = query.Where("installation_id NOT IN ?", installationIDs)
		}
		var missing []VCSProviderInstallation
		if err := query.Order("installation_id").Find(&missing).Error; err != nil {
			return err
		}
		missingIDs := make([]int64, 0, len(missing))
		for _, installation := range missing {
			missingIDs = append(missingIDs, installation.InstallationID)
		}
		return deleteLockedVCSProviderInstallations(tx, provider, missingIDs)
	})
}

func ReplaceVCSProviderRepositories(
	tx *gorm.DB,
	provider string,
	installationID int64,
	repositories []VCSProviderRepository,
) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	return tx.Transaction(func(tx *gorm.DB) error {
		repositoryIDs := make([]int64, 0, len(repositories))
		for i := range repositories {
			repositories[i].Provider = provider
			repositories[i].InstallationID = installationID
			repositories[i].FullName = strings.TrimSpace(repositories[i].FullName)
			if repositories[i].RepositoryID <= 0 || repositories[i].FullName == "" {
				return errors.New("VCS provider repository id and full name are required")
			}
			repositoryIDs = append(repositoryIDs, repositories[i].RepositoryID)
		}

		deleteQuery := tx.Where("provider = ? AND installation_id = ?", provider, installationID)
		if len(repositoryIDs) > 0 {
			deleteQuery = deleteQuery.Where("repository_id NOT IN ?", repositoryIDs)
		}
		if err := deleteQuery.Delete(&VCSProviderRepository{}).Error; err != nil {
			return err
		}

		if len(repositories) == 0 {
			return nil
		}

		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "provider"}, {Name: "repository_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"installation_id",
				"full_name",
				"private",
				"default_branch",
				"updated_at",
			}),
		}).Create(&repositories).Error
	})
}

func UpsertVCSProviderRepositories(
	tx *gorm.DB,
	provider string,
	installationID int64,
	repositories []VCSProviderRepository,
) error {
	if len(repositories) == 0 {
		return nil
	}
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}

	for i := range repositories {
		repositories[i].Provider = provider
		repositories[i].InstallationID = installationID
		repositories[i].FullName = strings.TrimSpace(repositories[i].FullName)
		if repositories[i].RepositoryID <= 0 || repositories[i].FullName == "" {
			return errors.New("VCS provider repository id and full name are required")
		}
	}

	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "provider"}, {Name: "repository_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"installation_id",
			"full_name",
			"private",
			"default_branch",
			"updated_at",
		}),
	}).Create(&repositories).Error
}

func DeleteVCSProviderRepositories(tx *gorm.DB, provider string, installationID int64, repositoryIDs []int64) error {
	if len(repositoryIDs) == 0 {
		return nil
	}
	return tx.
		Where("provider = ? AND installation_id = ?", provider, installationID).
		Where("repository_id IN ?", repositoryIDs).
		Delete(&VCSProviderRepository{}).
		Error
}

func FindVCSProviderRepository(tx *gorm.DB, provider string, repositoryID int64) (*VCSProviderRepository, error) {
	var repository VCSProviderRepository
	if err := tx.Where("provider = ? AND repository_id = ?", provider, repositoryID).First(&repository).Error; err != nil {
		return nil, err
	}
	return &repository, nil
}

func ListVCSProviderRepositories(tx *gorm.DB, provider string, installationID int64) ([]VCSProviderRepository, error) {
	var repositories []VCSProviderRepository
	err := tx.
		Where("provider = ? AND installation_id = ?", provider, installationID).
		Order("LOWER(full_name) ASC").
		Find(&repositories).
		Error
	return repositories, err
}

func VCSProviderRepositoriesSynchronizing(tx *gorm.DB, provider string, repositoryIDs []int64) (bool, error) {
	if len(repositoryIDs) == 0 {
		return false, nil
	}
	var count int64
	err := tx.Model(&VCSProviderRepositorySyncJob{}).
		Where("provider = ? AND repository_id IN ?", provider, repositoryIDs).
		Count(&count).
		Error
	return count > 0, err
}

func VCSProviderCatalogSynchronizing(
	tx *gorm.DB,
	provider string,
	providerUserID int64,
	organizationID uuid.UUID,
) (bool, error) {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return false, err
	}

	var synchronizing bool
	err = tx.Raw(`
		WITH relevant_installations AS (
			SELECT installation.provider, installation.installation_id
			FROM vcs_provider_installations AS installation
			WHERE installation.provider = ?
				AND LOWER(installation.account_type) = 'user'
				AND installation.account_id = ?
			UNION
			SELECT repository.provider, repository.installation_id
			FROM vcs_provider_repositories AS repository
			JOIN vcs_provider_repository_collaborators AS collaborator
				ON collaborator.provider = repository.provider
				AND collaborator.repository_id = repository.repository_id
			WHERE repository.provider = ?
				AND collaborator.provider_user_id = ?
		),
		requested_installations AS (
			SELECT requester.provider, requester.installation_id
			FROM vcs_provider_installation_reconcile_requesters AS requester
			WHERE requester.provider = ?
				AND requester.organization_id = ?
		)
		SELECT EXISTS (
			SELECT 1
			FROM vcs_provider_repository_sync_jobs AS job
			JOIN vcs_provider_repositories AS repository
				ON repository.provider = job.provider
				AND repository.repository_id = job.repository_id
			JOIN relevant_installations AS relevant
				ON relevant.provider = repository.provider
				AND relevant.installation_id = repository.installation_id
			WHERE job.provider = ?
			UNION ALL
			SELECT 1
			FROM vcs_provider_repository_sync_jobs AS job
			JOIN vcs_provider_repositories AS repository
				ON repository.provider = job.provider
				AND repository.repository_id = job.repository_id
			JOIN requested_installations AS requested
				ON requested.provider = repository.provider
				AND requested.installation_id = repository.installation_id
			WHERE job.provider = ?
				AND job.priority >= ?
			UNION ALL
			SELECT 1
			FROM vcs_provider_installation_reconcile_jobs AS job
			JOIN (
				SELECT provider, installation_id FROM relevant_installations
				UNION
				SELECT provider, installation_id FROM requested_installations
			) AS relevant
				ON relevant.provider = job.provider
				AND relevant.installation_id = job.installation_id
			WHERE job.provider = ?
		)
	`,
		provider, providerUserID,
		provider, providerUserID,
		provider, organizationID,
		provider,
		provider, VCSProviderRepositorySyncPriorityInteractive,
		provider,
	).Scan(&synchronizing).Error
	return synchronizing, err
}

func EnqueueVCSProviderInstallationReconciliation(
	tx *gorm.DB,
	provider string,
	installationID int64,
	organizationID uuid.UUID,
	runAt time.Time,
) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	if installationID <= 0 {
		return errors.New("VCS provider installation id is required")
	}

	job := VCSProviderInstallationReconcileJob{
		Provider:       provider,
		InstallationID: installationID,
		RunAt:          runAt,
	}
	updatedAt := time.Now()
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "provider"}, {Name: "installation_id"}},
			DoUpdates: clause.Assignments(map[string]any{
				"run_at": gorm.Expr(
					`CASE
					WHEN vcs_provider_installation_reconcile_jobs.locked_at IS NULL
						THEN LEAST(vcs_provider_installation_reconcile_jobs.run_at, ?)
					WHEN vcs_provider_installation_reconcile_jobs.updated_at <= vcs_provider_installation_reconcile_jobs.locked_at
						THEN ?
					ELSE LEAST(vcs_provider_installation_reconcile_jobs.run_at, ?)
				END`,
					runAt,
					runAt,
					runAt,
				),
				"last_error": "",
				"updated_at": gorm.Expr(
					"GREATEST(?, COALESCE(vcs_provider_installation_reconcile_jobs.locked_at + INTERVAL '1 microsecond', ?))",
					updatedAt,
					updatedAt,
				),
			}),
		}).Create(&job).Error; err != nil {
			return err
		}
		if organizationID == uuid.Nil {
			return nil
		}
		requester := VCSProviderInstallationReconcileRequester{
			Provider:       provider,
			InstallationID: installationID,
			OrganizationID: organizationID,
			CreatedAt:      updatedAt,
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "provider"}, {Name: "installation_id"}, {Name: "organization_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"created_at"}),
		}).Create(&requester).Error
	})
}

// DeleteFinishedVCSProviderInstallationRequesters deletes requester rows whose
// installation has no reconcile job and no interactive repository sync job
// left. Background syncs are routine and do not belong to the request.
// createdBefore keeps new rows while the reconcile job enqueues their syncs.
func DeleteFinishedVCSProviderInstallationRequesters(tx *gorm.DB, provider string, createdBefore time.Time) error {
	return tx.
		Where("provider = ? AND created_at < ?", provider, createdBefore).
		Where(`NOT EXISTS (
			SELECT 1
			FROM vcs_provider_installation_reconcile_jobs AS job
			WHERE job.provider = vcs_provider_installation_reconcile_requesters.provider
				AND job.installation_id = vcs_provider_installation_reconcile_requesters.installation_id
		)`).
		Where(`NOT EXISTS (
			SELECT 1
			FROM vcs_provider_repository_sync_jobs AS job
			JOIN vcs_provider_repositories AS repository
				ON repository.provider = job.provider
				AND repository.repository_id = job.repository_id
			WHERE repository.provider = vcs_provider_installation_reconcile_requesters.provider
				AND repository.installation_id = vcs_provider_installation_reconcile_requesters.installation_id
				AND job.priority >= ?
		)`, VCSProviderRepositorySyncPriorityInteractive).
		Delete(&VCSProviderInstallationReconcileRequester{}).
		Error
}

func ClaimVCSProviderInstallationReconciliation(
	tx *gorm.DB,
	provider string,
	now, claimableBefore time.Time,
) (*VCSProviderInstallationReconcileJob, error) {
	var claimed *VCSProviderInstallationReconcileJob
	err := tx.Transaction(func(tx *gorm.DB) error {
		var job VCSProviderInstallationReconcileJob
		err := tx.
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("provider = ?", provider).
			Where("run_at <= ?", now).
			Where("locked_at IS NULL OR locked_at < ?", claimableBefore).
			Order("run_at ASC").
			First(&job).
			Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		job.LockedAt = &now
		job.Attempts++
		if err := tx.Model(&job).Updates(map[string]any{
			"locked_at":  now,
			"attempts":   job.Attempts,
			"updated_at": now,
		}).Error; err != nil {
			return err
		}
		claimed = &job
		return nil
	})
	return claimed, err
}

func CompleteVCSProviderInstallationReconciliation(
	tx *gorm.DB,
	provider string,
	installationID int64,
	claimedAt time.Time,
) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		result := tx.
			Where(
				"provider = ? AND installation_id = ? AND locked_at = ? AND updated_at <= ?",
				provider,
				installationID,
				claimedAt,
				claimedAt,
			).
			Delete(&VCSProviderInstallationReconcileJob{})
		if result.Error != nil || result.RowsAffected > 0 {
			return result.Error
		}
		return tx.Model(&VCSProviderInstallationReconcileJob{}).
			Where("provider = ? AND installation_id = ? AND locked_at = ?", provider, installationID, claimedAt).
			Update("locked_at", nil).
			Error
	})
}

func RetryVCSProviderInstallationReconciliation(
	tx *gorm.DB,
	provider string,
	installationID int64,
	claimedAt, runAt time.Time,
	reconcileError error,
) error {
	message := ""
	if reconcileError != nil {
		message = reconcileError.Error()
	}
	return tx.Model(&VCSProviderInstallationReconcileJob{}).
		Where("provider = ? AND installation_id = ? AND locked_at = ?", provider, installationID, claimedAt).
		Updates(map[string]any{
			"run_at":     gorm.Expr("CASE WHEN updated_at > ? THEN run_at ELSE ? END", claimedAt, runAt),
			"locked_at":  nil,
			"last_error": gorm.Expr("CASE WHEN updated_at > ? THEN last_error ELSE ? END", claimedAt, message),
			"updated_at": time.Now(),
		}).
		Error
}

func EnqueueVCSProviderReconciliation(tx *gorm.DB, provider string, runAt time.Time) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	job := VCSProviderReconcileJob{Provider: provider, RunAt: runAt}
	updatedAt := time.Now()
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "provider"}},
		DoUpdates: clause.Assignments(map[string]any{
			"run_at":     runAt,
			"last_error": "",
			"updated_at": gorm.Expr(
				"GREATEST(?, COALESCE(vcs_provider_reconcile_jobs.locked_at + INTERVAL '1 microsecond', ?))",
				updatedAt,
				updatedAt,
			),
		}),
	}).Create(&job).Error
}

func ClaimVCSProviderReconciliation(
	tx *gorm.DB,
	provider string,
	now, claimableBefore time.Time,
) (*VCSProviderReconcileJob, error) {
	var claimed *VCSProviderReconcileJob
	err := tx.Transaction(func(tx *gorm.DB) error {
		var job VCSProviderReconcileJob
		err := tx.
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("provider = ?", provider).
			Where("run_at <= ?", now).
			Where("locked_at IS NULL OR locked_at < ?", claimableBefore).
			First(&job).
			Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		job.LockedAt = &now
		job.Attempts++
		if err := tx.Model(&job).Updates(map[string]any{
			"locked_at":  now,
			"attempts":   job.Attempts,
			"updated_at": now,
		}).Error; err != nil {
			return err
		}
		claimed = &job
		return nil
	})
	return claimed, err
}

func CompleteVCSProviderReconciliation(tx *gorm.DB, provider string, claimedAt time.Time) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		result := tx.
			Where("provider = ? AND locked_at = ? AND updated_at <= ?", provider, claimedAt, claimedAt).
			Delete(&VCSProviderReconcileJob{})
		if result.Error != nil || result.RowsAffected > 0 {
			return result.Error
		}
		return tx.Model(&VCSProviderReconcileJob{}).
			Where("provider = ? AND locked_at = ?", provider, claimedAt).
			Update("locked_at", nil).
			Error
	})
}

func RetryVCSProviderReconciliation(
	tx *gorm.DB,
	provider string,
	claimedAt, runAt time.Time,
	reconcileError error,
) error {
	message := ""
	if reconcileError != nil {
		message = reconcileError.Error()
	}
	return tx.Model(&VCSProviderReconcileJob{}).
		Where("provider = ? AND locked_at = ?", provider, claimedAt).
		Updates(map[string]any{
			"run_at":     gorm.Expr("CASE WHEN updated_at > ? THEN run_at ELSE ? END", claimedAt, runAt),
			"locked_at":  nil,
			"last_error": gorm.Expr("CASE WHEN updated_at > ? THEN last_error ELSE ? END", claimedAt, message),
			"updated_at": time.Now(),
		}).
		Error
}

// ClaimVCSProviderCatalogSchedule moves the next run of a periodic task to
// now + interval when the task is due. It returns true only for the caller
// that moved it, so one worker replica runs the task per interval.
func ClaimVCSProviderCatalogSchedule(
	tx *gorm.DB,
	provider string,
	kind VCSProviderCatalogScheduleKind,
	now time.Time,
	interval time.Duration,
) (bool, error) {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return false, err
	}
	column, err := vcsProviderCatalogScheduleColumn(kind)
	if err != nil {
		return false, err
	}

	schedule := VCSProviderCatalogSchedule{
		Provider:        provider,
		NextReconcileAt: now,
		NextSweepAt:     now,
		UpdatedAt:       now,
	}
	next := now.Add(interval)
	if kind == VCSProviderCatalogScheduleReconcile {
		schedule.NextReconcileAt = next
	} else {
		schedule.NextSweepAt = next
	}

	result := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "provider"}},
		DoUpdates: clause.Assignments(map[string]any{
			column:       next,
			"updated_at": now,
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "vcs_provider_catalog_schedules." + column + " <= ?", Vars: []any{now}},
		}},
	}).Create(&schedule)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func ReplaceVCSProviderRepositoryCollaborators(
	tx *gorm.DB,
	provider string,
	repositoryID int64,
	collaborators []VCSProviderRepositoryCollaborator,
) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("provider = ? AND repository_id = ?", provider, repositoryID).Delete(&VCSProviderRepositoryCollaborator{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&VCSProviderRepository{}).
			Where("provider = ? AND repository_id = ?", provider, repositoryID).
			UpdateColumn("collaborators_synced_at", time.Now()).
			Error; err != nil {
			return err
		}

		if len(collaborators) == 0 {
			return nil
		}

		for i := range collaborators {
			collaborators[i].Provider = provider
			collaborators[i].RepositoryID = repositoryID
			collaborators[i].ProviderLogin = strings.TrimSpace(collaborators[i].ProviderLogin)
			if collaborators[i].ProviderUserID <= 0 {
				return errors.New("VCS provider collaborator user id is required")
			}
		}
		return tx.Create(&collaborators).Error
	})
}

func ListInstalledVCSProviderRepositories(
	tx *gorm.DB,
	provider string,
) ([]AccessibleVCSProviderRepository, error) {
	var repositories []AccessibleVCSProviderRepository
	err := tx.
		Table("vcs_provider_repositories AS repository").
		Select("repository.*, installation.account_login, installation.account_type").
		Joins("JOIN vcs_provider_installations AS installation ON installation.provider = repository.provider AND installation.installation_id = repository.installation_id").
		Where("repository.provider = ?", provider).
		Where("installation.suspended_at IS NULL").
		Order("LOWER(repository.full_name) ASC").
		Scan(&repositories).
		Error
	return repositories, err
}

func FindInstalledVCSProviderRepository(
	tx *gorm.DB,
	provider string,
	repositoryID int64,
) (*AccessibleVCSProviderRepository, error) {
	var repository AccessibleVCSProviderRepository
	err := tx.
		Table("vcs_provider_repositories AS repository").
		Select("repository.*, installation.account_login, installation.account_type").
		Joins("JOIN vcs_provider_installations AS installation ON installation.provider = repository.provider AND installation.installation_id = repository.installation_id").
		Where("repository.provider = ?", provider).
		Where("repository.repository_id = ?", repositoryID).
		Where("installation.suspended_at IS NULL").
		First(&repository).
		Error
	if err != nil {
		return nil, err
	}
	return &repository, nil
}

func FindInstalledVCSProviderRepositoryByName(
	tx *gorm.DB,
	provider string,
	fullName string,
) (*AccessibleVCSProviderRepository, error) {
	var repository AccessibleVCSProviderRepository
	err := tx.
		Table("vcs_provider_repositories AS repository").
		Select("repository.*, installation.account_login, installation.account_type").
		Joins("JOIN vcs_provider_installations AS installation ON installation.provider = repository.provider AND installation.installation_id = repository.installation_id").
		Where("repository.provider = ?", provider).
		Where("LOWER(repository.full_name) = LOWER(?)", strings.TrimSpace(fullName)).
		Where("installation.suspended_at IS NULL").
		First(&repository).
		Error
	if err != nil {
		return nil, err
	}
	return &repository, nil
}

// SetupRepositoryCatalog selects which catalog repositories a caller may add to organization grants.
type SetupRepositoryCatalog int

const (
	SetupRepositoryCatalogNone SetupRepositoryCatalog = iota
	// SetupRepositoryCatalogInstalled lists every repository in an active installation.
	SetupRepositoryCatalogInstalled
	// SetupRepositoryCatalogAccessible lists repositories the provider user collaborates on.
	SetupRepositoryCatalogAccessible
)

// SetupRepositoryQuery pages repository names from organization grants and the caller's catalog.
type SetupRepositoryQuery struct {
	OrganizationID uuid.UUID
	Provider       string
	Catalog        SetupRepositoryCatalog
	ProviderUserID int64
	Search         string
	// Cursor is the lowercase name returned as the previous page's next cursor.
	Cursor string
	Limit  int
}

// ListSetupRepositoryNames returns each eligible repository name once, ordered by lowercase name.
// The next cursor is empty on the last page.
func ListSetupRepositoryNames(tx *gorm.DB, query SetupRepositoryQuery) ([]string, string, error) {
	if query.Limit <= 0 {
		return nil, "", fmt.Errorf("repository page limit must be positive")
	}
	sources := []*gorm.DB{
		organizationTaskRepositoryBase(tx, query.OrganizationID, query.Provider).
			Select("LOWER(repository.full_name) AS sort_name, repository.full_name AS full_name"),
	}
	switch query.Catalog {
	case SetupRepositoryCatalogInstalled:
		sources = append(sources, tx.Table("vcs_provider_repositories AS repository").
			Select("LOWER(repository.full_name) AS sort_name, repository.full_name AS full_name").
			Joins("JOIN vcs_provider_installations AS installation ON installation.provider = repository.provider AND installation.installation_id = repository.installation_id").
			Where("repository.provider = ?", query.Provider).
			Where("installation.suspended_at IS NULL"))
	case SetupRepositoryCatalogAccessible:
		sources = append(sources, tx.Table("vcs_provider_repositories AS repository").
			Select("LOWER(repository.full_name) AS sort_name, repository.full_name AS full_name").
			Joins("JOIN vcs_provider_repository_collaborators AS collaborator ON collaborator.provider = repository.provider AND collaborator.repository_id = repository.repository_id").
			Joins("JOIN vcs_provider_installations AS installation ON installation.provider = repository.provider AND installation.installation_id = repository.installation_id").
			Where("repository.provider = ?", query.Provider).
			Where("collaborator.provider_user_id = ?", query.ProviderUserID).
			Where("installation.suspended_at IS NULL"))
	}

	sql := "SELECT candidate.sort_name AS sort_name, MIN(candidate.full_name) AS full_name FROM ((?)"
	args := []any{sources[0]}
	for _, source := range sources[1:] {
		sql += " UNION ALL (?)"
		args = append(args, source)
	}
	sql += ") AS candidate WHERE candidate.sort_name LIKE ? AND candidate.sort_name > ? GROUP BY candidate.sort_name ORDER BY candidate.sort_name ASC LIMIT ?"
	args = append(args, "%"+escapeLikePattern(strings.ToLower(strings.TrimSpace(query.Search)))+"%", strings.ToLower(query.Cursor), query.Limit+1)

	var rows []struct {
		SortName string
		FullName string
	}
	if err := tx.Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, "", err
	}
	nextCursor := ""
	if len(rows) > query.Limit {
		rows = rows[:query.Limit]
		nextCursor = rows[len(rows)-1].SortName
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.FullName)
	}
	return names, nextCursor, nil
}

func escapeLikePattern(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

func FindOrganizationTaskRepositoryByName(
	tx *gorm.DB,
	organizationID uuid.UUID,
	provider, fullName string,
) (*GrantedVCSProviderRepository, error) {
	var repository GrantedVCSProviderRepository
	err := organizationTaskRepositories(tx, organizationID, provider).
		Where("LOWER(repository.full_name) = LOWER(?)", strings.TrimSpace(fullName)).
		Take(&repository).Error
	if err != nil {
		return nil, err
	}
	return &repository, nil
}

func FindOrganizationTaskRepository(
	tx *gorm.DB,
	organizationID uuid.UUID,
	provider string,
	repositoryID int64,
) (*GrantedVCSProviderRepository, error) {
	var repository GrantedVCSProviderRepository
	err := organizationTaskRepositories(tx, organizationID, provider).
		Where("repository.repository_id = ?", repositoryID).
		Take(&repository).Error
	if err != nil {
		return nil, err
	}
	return &repository, nil
}

// LockOrganizationTaskRepository revalidates the exact grant in the caller's transaction.
func LockOrganizationTaskRepository(tx *gorm.DB, organizationID uuid.UUID, grant *GrantedVCSProviderRepository) (*GrantedVCSProviderRepository, error) {
	locked := tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{})
	// Installation removal locks the installation before its integrations.
	if _, err := FindVCSProviderInstallation(locked, grant.Provider, grant.InstallationID); err != nil {
		return nil, err
	}
	// Reconciliation takes this lock before replacing repository grant rows.
	if err := lockConfigurationSyncBinding(tx, grant.IntegrationID); err != nil {
		return nil, err
	}
	var current GrantedVCSProviderRepository
	err := organizationTaskRepositories(locked, organizationID, grant.Provider).
		Where("repository.repository_id = ? AND binding.integration_id = ?", grant.RepositoryID, grant.IntegrationID).
		Take(&current).Error
	if err != nil {
		return nil, err
	}
	return &current, nil
}

func organizationTaskRepositories(tx *gorm.DB, organizationID uuid.UUID, provider string) *gorm.DB {
	return organizationTaskRepositoryBase(tx, organizationID, provider).
		Select("repository.*, installation.account_login, installation.account_type, binding.integration_id").
		Order("binding.created_at ASC, binding.integration_id ASC")
}

func organizationTaskRepositoryBase(tx *gorm.DB, organizationID uuid.UUID, provider string) *gorm.DB {
	return tx.Table("vcs_provider_repositories AS repository").
		Joins("JOIN vcs_provider_installations AS installation ON installation.provider = repository.provider AND installation.installation_id = repository.installation_id").
		Joins("JOIN vcs_provider_integration_repositories AS access ON access.provider = repository.provider AND access.repository_id = repository.repository_id").
		Joins("JOIN vcs_provider_integration_bindings AS binding ON binding.integration_id = access.integration_id AND binding.provider = repository.provider AND binding.installation_id = repository.installation_id").
		Joins("JOIN app_installations AS integration ON integration.id = binding.integration_id AND integration.organization_id = binding.organization_id AND integration.app_name = binding.provider").
		Where("binding.organization_id = ? AND repository.provider = ?", organizationID, provider).
		Where("integration.state = ? AND integration.deleted_at IS NULL", IntegrationStateReady).
		Where("installation.suspended_at IS NULL").
		Scopes(vcsProviderTaskRepositoryScope)
}

func ListAccessibleVCSProviderRepositories(
	tx *gorm.DB,
	provider string,
	providerUserID int64,
) ([]AccessibleVCSProviderRepository, error) {
	var repositories []AccessibleVCSProviderRepository
	err := tx.
		Table("vcs_provider_repositories AS repository").
		Select("repository.*, installation.account_login, installation.account_type").
		Joins("JOIN vcs_provider_repository_collaborators AS collaborator ON collaborator.provider = repository.provider AND collaborator.repository_id = repository.repository_id").
		Joins("JOIN vcs_provider_installations AS installation ON installation.provider = repository.provider AND installation.installation_id = repository.installation_id").
		Where("repository.provider = ?", provider).
		Where("collaborator.provider_user_id = ?", providerUserID).
		Where("installation.suspended_at IS NULL").
		Order("LOWER(repository.full_name) ASC").
		Scan(&repositories).
		Error
	return repositories, err
}

func FindAccessibleVCSProviderRepository(
	tx *gorm.DB,
	provider string,
	providerUserID, repositoryID int64,
) (*AccessibleVCSProviderRepository, error) {
	var repository AccessibleVCSProviderRepository
	err := tx.
		Table("vcs_provider_repositories AS repository").
		Select("repository.*, installation.account_login, installation.account_type").
		Joins("JOIN vcs_provider_repository_collaborators AS collaborator ON collaborator.provider = repository.provider AND collaborator.repository_id = repository.repository_id").
		Joins("JOIN vcs_provider_installations AS installation ON installation.provider = repository.provider AND installation.installation_id = repository.installation_id").
		Where("repository.provider = ?", provider).
		Where("collaborator.provider_user_id = ?", providerUserID).
		Where("repository.repository_id = ?", repositoryID).
		Where("installation.suspended_at IS NULL").
		First(&repository).
		Error
	if err != nil {
		return nil, err
	}
	return &repository, nil
}

func FindAccessibleVCSProviderRepositoryByName(
	tx *gorm.DB,
	provider string,
	providerUserID int64,
	fullName string,
) (*AccessibleVCSProviderRepository, error) {
	var repository AccessibleVCSProviderRepository
	err := tx.
		Table("vcs_provider_repositories AS repository").
		Select("repository.*, installation.account_login, installation.account_type").
		Joins("JOIN vcs_provider_repository_collaborators AS collaborator ON collaborator.provider = repository.provider AND collaborator.repository_id = repository.repository_id").
		Joins("JOIN vcs_provider_installations AS installation ON installation.provider = repository.provider AND installation.installation_id = repository.installation_id").
		Where("repository.provider = ?", provider).
		Where("collaborator.provider_user_id = ?", providerUserID).
		Where("LOWER(repository.full_name) = LOWER(?)", strings.TrimSpace(fullName)).
		Where("installation.suspended_at IS NULL").
		First(&repository).
		Error
	if err != nil {
		return nil, err
	}
	return &repository, nil
}

func ReplaceVCSProviderInstallRequests(tx *gorm.DB, provider string, requests []VCSProviderInstallRequest) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("provider = ?", provider).Delete(&VCSProviderInstallRequest{}).Error; err != nil {
			return err
		}
		if len(requests) == 0 {
			return nil
		}
		for i := range requests {
			requests[i].Provider = provider
		}
		return tx.Create(&requests).Error
	})
}

// GitHub can still list an approved request after the installation exists.
// Do not show it as pending.
const vcsProviderInstallRequestNotInstalled = `NOT EXISTS (
	SELECT 1
	FROM vcs_provider_installations AS installation
	WHERE installation.provider = vcs_provider_install_requests.provider
		AND (
			installation.account_id = vcs_provider_install_requests.account_id
			OR (
				vcs_provider_install_requests.account_id IS NULL
				AND LOWER(installation.account_login) = LOWER(vcs_provider_install_requests.account_login)
			)
		)
)`

// ListVCSProviderInstallRequests lists the requests that still wait for
// approval.
func ListPendingVCSProviderInstallRequests(tx *gorm.DB, provider string) ([]VCSProviderInstallRequest, error) {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return nil, err
	}
	var requests []VCSProviderInstallRequest
	err = tx.
		Where("provider = ?", provider).
		Where(vcsProviderInstallRequestNotInstalled).
		Order("requested_at ASC").
		Find(&requests).
		Error
	return requests, err
}

func VCSProviderCatalogHasWork(tx *gorm.DB, provider string) (bool, error) {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return false, err
	}
	var synchronizing bool
	err = tx.Raw(`
		SELECT EXISTS (
			SELECT 1 FROM vcs_provider_repository_sync_jobs WHERE provider = ?
			UNION ALL
			SELECT 1 FROM vcs_provider_installation_reconcile_jobs WHERE provider = ?
			UNION ALL
			SELECT 1 FROM vcs_provider_reconcile_jobs WHERE provider = ?
		)
	`, provider, provider, provider).Scan(&synchronizing).Error
	return synchronizing, err
}

func ListVCSProviderInstallRequests(tx *gorm.DB, provider string, requesterID int64) ([]VCSProviderInstallRequest, error) {
	var requests []VCSProviderInstallRequest
	err := tx.
		Where("provider = ? AND requester_id = ?", provider, requesterID).
		Where(vcsProviderInstallRequestNotInstalled).
		Order("requested_at ASC").
		Find(&requests).
		Error
	return requests, err
}

func HasVCSProviderInstallRequests(tx *gorm.DB, provider string) (bool, error) {
	var count int64
	err := tx.Model(&VCSProviderInstallRequest{}).
		Where("provider = ?", provider).
		Where(vcsProviderInstallRequestNotInstalled).
		Limit(1).
		Count(&count).
		Error
	return count > 0, err
}

func RequestVCSProviderInstallRequestRefresh(tx *gorm.DB, provider string, until time.Time) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	refresh := VCSProviderInstallRequestRefresh{Provider: provider, RefreshUntil: until, UpdatedAt: time.Now()}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "provider"}},
		DoUpdates: clause.AssignmentColumns([]string{"refresh_until", "updated_at"}),
	}).Create(&refresh).Error
}

func VCSProviderInstallRequestRefreshRequested(tx *gorm.DB, provider string, now time.Time) (bool, error) {
	var count int64
	err := tx.Model(&VCSProviderInstallRequestRefresh{}).
		Where("provider = ? AND refresh_until > ?", provider, now).
		Count(&count).
		Error
	return count > 0, err
}

func DeleteVCSProviderInstallRequestsForAccount(
	tx *gorm.DB,
	provider string,
	accountID *int64,
	accountLogin string,
) error {
	query := tx.Model(&VCSProviderInstallRequest{})
	if accountID != nil {
		return query.Where("provider = ? AND account_id = ?", provider, *accountID).Delete(&VCSProviderInstallRequest{}).Error
	}
	accountLogin = strings.TrimSpace(accountLogin)
	if accountLogin == "" {
		return nil
	}
	return query.
		Where("provider = ? AND LOWER(account_login) = LOWER(?)", provider, accountLogin).
		Delete(&VCSProviderInstallRequest{}).
		Error
}

func HasVCSProviderInstallRequestForAccount(
	tx *gorm.DB,
	provider string,
	accountID *int64,
	accountLogin string,
) (bool, error) {
	query := tx.Model(&VCSProviderInstallRequest{}).Where("provider = ?", provider)
	if accountID != nil {
		query = query.Where("account_id = ?", *accountID)
	} else {
		accountLogin = strings.TrimSpace(accountLogin)
		if accountLogin == "" {
			return false, nil
		}
		query = query.Where("LOWER(account_login) = LOWER(?)", accountLogin)
	}

	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func EnqueueVCSProviderRepositorySync(
	tx *gorm.DB,
	provider string,
	repositoryID int64,
	runAt time.Time,
	priority VCSProviderRepositorySyncPriority,
) error {
	return enqueueVCSProviderRepositorySync(
		tx,
		provider,
		repositoryID,
		runAt,
		priority,
		vcsProviderRepositoryScheduleEarliest,
	)
}

func DelayVCSProviderRepositorySync(
	tx *gorm.DB,
	provider string,
	repositoryID int64,
	runAt time.Time,
	priority VCSProviderRepositorySyncPriority,
) error {
	return enqueueVCSProviderRepositorySync(
		tx,
		provider,
		repositoryID,
		runAt,
		priority,
		vcsProviderRepositoryScheduleDelayed,
	)
}

// DelayVCSProviderInstallationRepositorySyncs queues a delayed collaborator
// sync for every repository of the installation, with the same debounce as
// DelayVCSProviderRepositorySync.
func DelayVCSProviderInstallationRepositorySyncs(
	tx *gorm.DB,
	provider string,
	installationID int64,
	runAt time.Time,
	priority VCSProviderRepositorySyncPriority,
) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	var repositoryIDs []int64
	if err := tx.Model(&VCSProviderRepository{}).
		Where("provider = ? AND installation_id = ?", provider, installationID).
		Pluck("repository_id", &repositoryIDs).
		Error; err != nil {
		return err
	}
	return enqueueVCSProviderRepositorySyncs(
		tx,
		provider,
		repositoryIDs,
		runAt,
		priority,
		vcsProviderRepositoryScheduleDelayed,
	)
}

// EnqueueUnsyncedVCSProviderRepositories queues a collaborator sync for each
// repository of the installation that has never been synced. It does not move
// jobs that are already queued.
func EnqueueUnsyncedVCSProviderRepositories(
	tx *gorm.DB,
	provider string,
	installationID int64,
	runAt time.Time,
	priority VCSProviderRepositorySyncPriority,
) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	return tx.Exec(`
		INSERT INTO vcs_provider_repository_sync_jobs
			(provider, repository_id, run_at, priority, created_at, updated_at)
		SELECT repository.provider, repository.repository_id, @run_at, @priority, @now, @now
		FROM vcs_provider_repositories AS repository
		WHERE repository.provider = @provider
			AND repository.installation_id = @installation_id
			AND repository.collaborators_synced_at IS NULL
		ON CONFLICT (provider, repository_id) DO UPDATE
			SET priority = EXCLUDED.priority
			WHERE vcs_provider_repository_sync_jobs.priority < EXCLUDED.priority
	`, map[string]any{
		"provider":        provider,
		"installation_id": installationID,
		"run_at":          runAt,
		"priority":        priority,
		"now":             time.Now(),
	}).Error
}

// EnqueueVCSProviderInstallationsRepositorySyncs queues a collaborator sync
// for every repository of the installations, with the same rules as
// EnqueueVCSProviderRepositorySync.
func EnqueueVCSProviderInstallationsRepositorySyncs(
	tx *gorm.DB,
	provider string,
	installationIDs []int64,
	runAt time.Time,
	priority VCSProviderRepositorySyncPriority,
) error {
	if len(installationIDs) == 0 {
		return nil
	}
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	now := time.Now()
	return tx.Exec(`
		INSERT INTO vcs_provider_repository_sync_jobs
			(provider, repository_id, run_at, priority, created_at, updated_at)
		SELECT repository.provider, repository.repository_id, ?, ?, ?, ?
		FROM vcs_provider_repositories AS repository
		WHERE repository.provider = ? AND repository.installation_id IN ?
		ON CONFLICT (provider, repository_id) DO UPDATE SET
			run_at = ?,
			priority = GREATEST(vcs_provider_repository_sync_jobs.priority, EXCLUDED.priority),
			last_error = '',
			updated_at = GREATEST(
				EXCLUDED.updated_at,
				COALESCE(vcs_provider_repository_sync_jobs.locked_at + INTERVAL '1 microsecond', EXCLUDED.updated_at)
			)
	`,
		runAt, priority, now, now,
		provider, installationIDs,
		repositorySyncRunAtExpression(vcsProviderRepositoryScheduleEarliest, runAt),
	).Error
}

// EnqueueStaleVCSProviderRepositorySyncs queues a background collaborator
// sync for at most limit repositories last synced before staleBefore, oldest
// first. It skips repositories that already have a queued job.
func EnqueueStaleVCSProviderRepositorySyncs(
	tx *gorm.DB,
	provider string,
	staleBefore time.Time,
	limit int,
	runAt time.Time,
) (int64, error) {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return 0, err
	}
	if limit <= 0 {
		return 0, nil
	}
	result := tx.Exec(`
		INSERT INTO vcs_provider_repository_sync_jobs
			(provider, repository_id, run_at, priority, created_at, updated_at)
		SELECT repository.provider, repository.repository_id, @run_at, @priority, @now, @now
		FROM vcs_provider_repositories AS repository
		JOIN vcs_provider_installations AS installation
			ON installation.provider = repository.provider
			AND installation.installation_id = repository.installation_id
		WHERE repository.provider = @provider
			AND repository.collaborators_synced_at < @stale_before
			AND installation.suspended_at IS NULL
			AND NOT EXISTS (
				SELECT 1
				FROM vcs_provider_repository_sync_jobs AS job
				WHERE job.provider = repository.provider
					AND job.repository_id = repository.repository_id
			)
		ORDER BY repository.collaborators_synced_at ASC
		LIMIT @limit
		ON CONFLICT (provider, repository_id) DO NOTHING
	`, map[string]any{
		"provider":     provider,
		"stale_before": staleBefore,
		"limit":        limit,
		"run_at":       runAt,
		"priority":     VCSProviderRepositorySyncPriorityBackground,
		"now":          time.Now(),
	})
	return result.RowsAffected, result.Error
}

func CountVCSProviderRepositories(tx *gorm.DB, provider string) (int64, error) {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return 0, err
	}
	var count int64
	err = tx.Model(&VCSProviderRepository{}).Where("provider = ?", provider).Count(&count).Error
	return count, err
}

type vcsProviderRepositorySchedule int

const (
	vcsProviderRepositoryScheduleEarliest vcsProviderRepositorySchedule = iota
	vcsProviderRepositoryScheduleDelayed
)

func enqueueVCSProviderRepositorySync(
	tx *gorm.DB,
	provider string,
	repositoryID int64,
	runAt time.Time,
	priority VCSProviderRepositorySyncPriority,
	schedule vcsProviderRepositorySchedule,
) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	return enqueueVCSProviderRepositorySyncs(tx, provider, []int64{repositoryID}, runAt, priority, schedule)
}

func enqueueVCSProviderRepositorySyncs(
	tx *gorm.DB,
	provider string,
	repositoryIDs []int64,
	runAt time.Time,
	priority VCSProviderRepositorySyncPriority,
	schedule vcsProviderRepositorySchedule,
) error {
	if len(repositoryIDs) == 0 {
		return nil
	}
	jobs := make([]VCSProviderRepositorySyncJob, 0, len(repositoryIDs))
	for _, repositoryID := range repositoryIDs {
		jobs = append(jobs, VCSProviderRepositorySyncJob{
			Provider:     provider,
			RepositoryID: repositoryID,
			RunAt:        runAt,
			Priority:     priority,
		})
	}
	updatedAt := time.Now()
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "provider"}, {Name: "repository_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"run_at": repositorySyncRunAtExpression(schedule, runAt),
			// A running interactive sync keeps its priority, so onboarding
			// still counts it as requested work until it ends.
			"priority":   gorm.Expr("GREATEST(vcs_provider_repository_sync_jobs.priority, ?)", priority),
			"last_error": "",
			"updated_at": gorm.Expr(
				"GREATEST(?, COALESCE(vcs_provider_repository_sync_jobs.locked_at + INTERVAL '1 microsecond', ?))",
				updatedAt,
				updatedAt,
			),
		}),
	}).CreateInBatches(&jobs, 500).Error
}

func repositorySyncRunAtExpression(schedule vcsProviderRepositorySchedule, runAt time.Time) clause.Expr {
	if schedule == vcsProviderRepositoryScheduleDelayed {
		return gorm.Expr(
			`CASE
				WHEN vcs_provider_repository_sync_jobs.locked_at IS NULL
					THEN GREATEST(vcs_provider_repository_sync_jobs.run_at, ?)
				WHEN vcs_provider_repository_sync_jobs.updated_at <= vcs_provider_repository_sync_jobs.locked_at
					THEN ?
				ELSE GREATEST(vcs_provider_repository_sync_jobs.run_at, ?)
			END`,
			runAt,
			runAt,
			runAt,
		)
	}
	return gorm.Expr(
		`CASE
				WHEN vcs_provider_repository_sync_jobs.locked_at IS NULL
					THEN LEAST(vcs_provider_repository_sync_jobs.run_at, ?)
				WHEN vcs_provider_repository_sync_jobs.updated_at <= vcs_provider_repository_sync_jobs.locked_at
					THEN ?
				ELSE LEAST(vcs_provider_repository_sync_jobs.run_at, ?)
			END`,
		runAt,
		runAt,
		runAt,
	)
}

func ClaimVCSProviderRepositorySync(
	tx *gorm.DB,
	provider string,
	now, claimableBefore time.Time,
) (*VCSProviderRepositorySyncJob, error) {
	var claimed *VCSProviderRepositorySyncJob
	err := tx.Transaction(func(tx *gorm.DB) error {
		var job VCSProviderRepositorySyncJob
		err := tx.
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("provider = ?", provider).
			Where("run_at <= ?", now).
			Where("locked_at IS NULL OR locked_at < ?", claimableBefore).
			Order("priority DESC, run_at ASC").
			First(&job).
			Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		job.LockedAt = &now
		job.Attempts++
		if err := tx.Model(&job).Updates(map[string]any{
			"locked_at":  now,
			"attempts":   job.Attempts,
			"updated_at": now,
		}).Error; err != nil {
			return err
		}
		claimed = &job
		return nil
	})
	return claimed, err
}

func CompleteVCSProviderRepositorySync(
	tx *gorm.DB,
	provider string,
	repositoryID int64,
	claimedAt time.Time,
) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		result := tx.
			Where(
				"provider = ? AND repository_id = ? AND locked_at = ? AND updated_at <= ?",
				provider,
				repositoryID,
				claimedAt,
				claimedAt,
			).
			Delete(&VCSProviderRepositorySyncJob{})
		if result.Error != nil || result.RowsAffected > 0 {
			return result.Error
		}
		return tx.Model(&VCSProviderRepositorySyncJob{}).
			Where("provider = ? AND repository_id = ? AND locked_at = ?", provider, repositoryID, claimedAt).
			Update("locked_at", nil).
			Error
	})
}

func RetryVCSProviderRepositorySync(
	tx *gorm.DB,
	provider string,
	repositoryID int64,
	claimedAt, runAt time.Time,
	syncError error,
) error {
	message := ""
	if syncError != nil {
		message = syncError.Error()
	}
	return tx.Model(&VCSProviderRepositorySyncJob{}).
		Where("provider = ? AND repository_id = ? AND locked_at = ?", provider, repositoryID, claimedAt).
		Updates(map[string]any{
			"run_at":     gorm.Expr("CASE WHEN updated_at > ? THEN run_at ELSE ? END", claimedAt, runAt),
			"locked_at":  nil,
			"last_error": gorm.Expr("CASE WHEN updated_at > ? THEN last_error ELSE ? END", claimedAt, message),
			"updated_at": time.Now(),
		}).
		Error
}

func GrantVCSProviderBindingRepository(
	tx *gorm.DB,
	integrationID uuid.UUID,
	provider string,
	repositoryID int64,
) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	binding, err := FindVCSProviderIntegrationBinding(tx, integrationID)
	if err != nil {
		return err
	}
	if binding.Provider != provider {
		return fmt.Errorf("VCS provider binding uses provider %q", binding.Provider)
	}
	repository, err := FindVCSProviderRepository(tx, provider, repositoryID)
	if err != nil {
		return err
	}
	if repository.InstallationID != binding.InstallationID {
		return errors.New("VCS provider repository is not part of the bound installation")
	}

	grant := VCSProviderIntegrationRepository{
		IntegrationID: integrationID,
		Provider:      provider,
		RepositoryID:  repositoryID,
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&grant).Error
}

// MatchVCSProviderRepositoryIDs resolves owner/name values to repository IDs
// on one installation. Missing names are returned so the caller can refresh
// the catalog. Matching is case-insensitive.
func MatchVCSProviderRepositoryIDs(
	tx *gorm.DB,
	provider string,
	installationID int64,
	fullNames []string,
) (ids []int64, missing []string, err error) {
	provider, err = normalizeVCSProvider(provider)
	if err != nil {
		return nil, nil, err
	}
	wanted := make([]string, 0, len(fullNames))
	seen := map[string]struct{}{}
	for _, name := range fullNames {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		wanted = append(wanted, name)
	}
	if len(wanted) == 0 {
		return nil, nil, nil
	}

	var repositories []VCSProviderRepository
	err = tx.
		Where("provider = ? AND installation_id = ? AND LOWER(full_name) IN ?", provider, installationID, wanted).
		Find(&repositories).
		Error
	if err != nil {
		return nil, nil, err
	}
	found := make(map[string]int64, len(repositories))
	for _, repository := range repositories {
		found[strings.ToLower(repository.FullName)] = repository.RepositoryID
	}
	ids = make([]int64, 0, len(found))
	idSeen := map[int64]struct{}{}
	for _, name := range wanted {
		repositoryID, ok := found[name]
		if !ok {
			missing = append(missing, name)
			continue
		}
		if _, ok := idSeen[repositoryID]; ok {
			continue
		}
		idSeen[repositoryID] = struct{}{}
		ids = append(ids, repositoryID)
	}
	return ids, missing, nil
}

func ListVCSProviderBindingRepositories(tx *gorm.DB, integrationID uuid.UUID) ([]VCSProviderRepository, error) {
	var repositories []VCSProviderRepository
	err := tx.
		Table("vcs_provider_repositories AS repository").
		Select("repository.*").
		Joins("JOIN vcs_provider_integration_repositories AS access ON access.provider = repository.provider AND access.repository_id = repository.repository_id").
		Where("access.integration_id = ?", integrationID).
		Order("LOWER(repository.full_name) ASC").
		Find(&repositories).
		Error
	return repositories, err
}

// ListVCSProviderBindingTaskRepositories keeps configuration-only grants out
// of task tokens. A repository selected for tasks keeps its ordinary access.
func ListVCSProviderBindingTaskRepositories(tx *gorm.DB, integrationID uuid.UUID) ([]VCSProviderRepository, error) {
	return ListVCSProviderBindingRepositories(tx.Scopes(vcsProviderTaskRepositoryScope), integrationID)
}

func vcsProviderTaskRepositoryScope(tx *gorm.DB) *gorm.DB {
	subquery := tx.Session(&gorm.Session{NewDB: true})
	configurationSources := subquery.Model(&FactoryConfigurationSource{}).
		Select("1").
		Where("integration_id = access.integration_id AND repository_id = repository.repository_id")
	taskFactories := subquery.Model(&Factory{}).
		Select("1").
		Where("onboarding_config ->> 'vcs_integration_id' = CAST(access.integration_id AS text)").
		Where("onboarding_config ->> 'app_repository_id' = CAST(repository.repository_id AS text) OR onboarding_config ->> 'backlog_repository_id' = CAST(repository.repository_id AS text)")
	return tx.Where("NOT EXISTS (?) OR EXISTS (?)", configurationSources, taskFactories)
}

// SyncVCSProviderBindingRepositories limits a binding to repositories selected
// by its active Factory workspaces. The transaction lock prevents concurrent
// workspace updates from replacing each other's grants.
func SyncVCSProviderBindingRepositories(tx *gorm.DB, integrationID uuid.UUID, provider string) error {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return err
	}
	binding, err := FindVCSProviderIntegrationBinding(tx, integrationID)
	if err != nil {
		return err
	}
	if binding.Provider != provider {
		return fmt.Errorf("VCS provider binding uses provider %q", binding.Provider)
	}

	return tx.Transaction(func(tx *gorm.DB) error {
		lockKey := fmt.Sprintf("vcs-provider-binding-repositories:%s", integrationID)
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lockKey).Error; err != nil {
			return err
		}

		var factories []Factory
		if err := tx.
			Select("onboarding_config").
			Where("deleted_at IS NULL").
			Where("onboarding_config ->> 'vcs_integration_id' = ?", integrationID.String()).
			Find(&factories).
			Error; err != nil {
			return err
		}

		selected := map[int64]struct{}{}
		for i := range factories {
			config := factories[i].OnboardingConfigValue()
			if config.AppRepositoryID > 0 {
				selected[config.AppRepositoryID] = struct{}{}
			}
			if config.BacklogRepositoryID > 0 {
				selected[config.BacklogRepositoryID] = struct{}{}
			}
		}
		var sources []FactoryConfigurationSource
		if err := tx.Model(&FactoryConfigurationSource{}).
			Select("factory_configuration_sources.repository_id").
			Joins("JOIN factories ON factories.id = factory_configuration_sources.factory_id AND factories.organization_id = factory_configuration_sources.organization_id").
			Where("factory_configuration_sources.integration_id = ? AND factory_configuration_sources.enabled = TRUE AND factories.deleted_at IS NULL", integrationID).
			Find(&sources).Error; err != nil {
			return err
		}
		for _, source := range sources {
			selected[source.RepositoryID] = struct{}{}
		}

		if err := tx.Where("integration_id = ?", integrationID).Delete(&VCSProviderIntegrationRepository{}).Error; err != nil {
			return err
		}
		if len(selected) == 0 {
			return nil
		}

		repositoryIDs := make([]int64, 0, len(selected))
		for repositoryID := range selected {
			repositoryIDs = append(repositoryIDs, repositoryID)
		}
		var repositories []VCSProviderRepository
		if err := tx.
			Where("provider = ? AND installation_id = ? AND repository_id IN ?", provider, binding.InstallationID, repositoryIDs).
			Find(&repositories).
			Error; err != nil {
			return err
		}

		grants := make([]VCSProviderIntegrationRepository, 0, len(repositories))
		for _, repository := range repositories {
			grants = append(grants, VCSProviderIntegrationRepository{
				IntegrationID: integrationID,
				Provider:      provider,
				RepositoryID:  repository.RepositoryID,
			})
		}
		if len(grants) == 0 {
			return nil
		}
		return tx.Create(&grants).Error
	})
}

func FindOrCreateVCSProviderBinding(
	tx *gorm.DB,
	organizationID uuid.UUID,
	provider string,
	installationID int64,
	accountLogin string,
) (*Integration, error) {
	provider, err := normalizeVCSProvider(provider)
	if err != nil {
		return nil, err
	}
	var integration *Integration
	err = tx.Transaction(func(tx *gorm.DB) error {
		// Deletion locks the installation before reading its bindings. Hold a
		// compatible read lock until selection commits, or reject a removed app.
		if _, err := FindVCSProviderInstallation(tx.Clauses(clause.Locking{Strength: "KEY SHARE"}), provider, installationID); err != nil {
			return err
		}
		// Keep every completed historical integration during cutover, but
		// serialize all new selections so that they reuse one existing binding.
		lockKey := fmt.Sprintf("vcs-provider-binding:%s:%s:%d", organizationID, provider, installationID)
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lockKey).Error; err != nil {
			return err
		}

		existing, err := findVCSProviderBinding(tx, organizationID, provider, installationID)
		if err == nil {
			integration = existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		now := time.Now()
		candidate := &Integration{
			ID:               uuid.New(),
			OrganizationID:   organizationID,
			AppName:          provider,
			InstallationName: provider + "-" + strings.TrimSpace(accountLogin),
			State:            IntegrationStateReady,
			StateDescription: "",
			Configuration:    datatypes.NewJSONType(map[string]any{}),
			Metadata: datatypes.NewJSONType(map[string]any{
				"hostedApp": true,
			}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}
		if candidate.InstallationName == provider+"-" {
			candidate.InstallationName = fmt.Sprintf("%s-%d", provider, installationID)
		}
		if err := candidate.AssignUniqueInstallationName(tx, candidate.InstallationName); err != nil {
			return err
		}
		if err := tx.Create(candidate).Error; err != nil {
			return err
		}

		binding := VCSProviderIntegrationBinding{
			IntegrationID:  candidate.ID,
			OrganizationID: organizationID,
			Provider:       provider,
			InstallationID: installationID,
		}
		if err := tx.Create(&binding).Error; err != nil {
			return err
		}

		integration = candidate
		return nil
	})
	return integration, err
}

func FindVCSProviderIntegrationBinding(tx *gorm.DB, integrationID uuid.UUID) (*VCSProviderIntegrationBinding, error) {
	var binding VCSProviderIntegrationBinding
	if err := tx.Where("integration_id = ?", integrationID).First(&binding).Error; err != nil {
		return nil, err
	}
	return &binding, nil
}

func ListVCSProviderIntegrationBindings(
	tx *gorm.DB,
	provider string,
	installationID int64,
) ([]VCSProviderIntegrationBinding, error) {
	var bindings []VCSProviderIntegrationBinding
	err := tx.
		Where("provider = ? AND installation_id = ?", provider, installationID).
		Order("created_at ASC").
		Find(&bindings).
		Error
	return bindings, err
}

// MatchBindingContextRepositoryIDs returns the catalog IDs of the enabled
// write-access GitHub context repositories that use the integration, and the names that
// the installation catalog does not have yet.
func MatchBindingContextRepositoryIDs(tx *gorm.DB, integrationID uuid.UUID, installationID int64) ([]int64, []string, error) {
	names, err := ListEnabledGitHubContextRepositoryNames(tx, integrationID, FactoryContextRepoAccessWrite)
	if err != nil || len(names) == 0 {
		return nil, nil, err
	}
	return MatchVCSProviderRepositoryIDs(tx, ProviderGitHub, installationID, names)
}

func normalizeVCSProvider(provider string) (string, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return "", errors.New("VCS provider is required")
	}
	return provider, nil
}

func vcsProviderCatalogScheduleColumn(kind VCSProviderCatalogScheduleKind) (string, error) {
	switch kind {
	case VCSProviderCatalogScheduleReconcile:
		return "next_reconcile_at", nil
	case VCSProviderCatalogScheduleSweep:
		return "next_sweep_at", nil
	}
	return "", fmt.Errorf("unknown VCS provider catalog schedule %q", kind)
}

// The caller holds installation row locks until status updates and catalog
// deletion commit, preventing new bindings from missing the status update.
func deleteLockedVCSProviderInstallations(tx *gorm.DB, provider string, installationIDs []int64) error {
	if len(installationIDs) == 0 {
		return nil
	}
	bindings := tx.Model(&VCSProviderIntegrationBinding{}).
		Select("integration_id").
		Where("provider = ? AND installation_id IN ?", provider, installationIDs)
	if err := tx.Model(&Integration{}).
		Where("id IN (?)", bindings).
		Updates(map[string]any{
			"state":             IntegrationStateError,
			"state_description": "App was uninstalled",
			"updated_at":        time.Now(),
		}).Error; err != nil {
		return err
	}
	return tx.Where("provider = ? AND installation_id IN ?", provider, installationIDs).Delete(&VCSProviderInstallation{}).Error
}

func findVCSProviderBinding(
	tx *gorm.DB,
	organizationID uuid.UUID,
	provider string,
	installationID int64,
) (*Integration, error) {
	var integration Integration
	err := tx.
		Table("app_installations AS integration").
		Select("integration.*").
		Joins("JOIN vcs_provider_integration_bindings AS binding ON binding.integration_id = integration.id").
		Where("binding.organization_id = ?", organizationID).
		Where("binding.provider = ?", provider).
		Where("binding.installation_id = ?", installationID).
		Where("integration.deleted_at IS NULL").
		Order("binding.created_at ASC").
		First(&integration).
		Error
	if err != nil {
		return nil, err
	}
	return &integration, nil
}
