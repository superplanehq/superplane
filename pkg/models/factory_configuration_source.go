package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	FactoryConfigurationSyncStatusDisabled   = "disabled"
	FactoryConfigurationSyncStatusPending    = "pending"
	FactoryConfigurationSyncStatusSyncing    = "syncing"
	FactoryConfigurationSyncStatusSuccessful = "successful"
	FactoryConfigurationSyncStatusFailed     = "failed"

	FactoryConfigurationSyncTriggerConfigure = "configure"
	FactoryConfigurationSyncTriggerPush      = "push"
	FactoryConfigurationSyncTriggerManual    = "manual"
	FactoryConfigurationSyncTriggerRetry     = "retry"
)

var (
	ErrFactoryConfigurationClaimExpired      = errors.New("workspace configuration sync claim is no longer current")
	ErrFactoryConfigurationSourceUnavailable = errors.New("workspace configuration source is unavailable")
)

type FactoryConfigurationSource struct {
	FactoryID                uuid.UUID `gorm:"primaryKey"`
	OrganizationID           uuid.UUID
	LineID                   uuid.UUID
	IntegrationID            uuid.UUID
	InstallationID           int64
	RepositoryID             int64
	Repository               string
	Branch                   string
	ManifestPath             string
	ServiceActorID           uuid.UUID
	Generation               int64
	Enabled                  bool
	Status                   string
	LatestAttemptID          *uuid.UUID
	LastAttemptAt            *time.Time
	AttemptedCommit          string
	SuccessfulCommit         string
	SuccessfulAt             *time.Time
	SuccessfulSourceSnapshot datatypes.JSON
	Diagnostics              datatypes.JSON
	Queued                   bool
	RunAt                    *time.Time
	Trigger                  string
	InitiatingUserID         *uuid.UUID
	ConfiguredByUserID       *uuid.UUID
	QueueVersion             int64
	ClaimedAt                *time.Time
	ClaimExpiresAt           *time.Time
	ClaimID                  *uuid.UUID
	ClaimedQueueVersion      int64
	RetryCount               int
	CreatedAt                time.Time
	UpdatedAt                time.Time
}

// FactoryConfigurationSyncAttempt keeps the selected source independent of
// later edits. Only its execution result changes after the attempt starts.
type FactoryConfigurationSyncAttempt struct {
	ID               uuid.UUID `gorm:"primaryKey"`
	OrganizationID   uuid.UUID
	FactoryID        uuid.UUID
	Generation       int64
	SourceSnapshot   datatypes.JSON
	Trigger          string
	InitiatingUserID *uuid.UUID
	Commit           string
	Outcome          string
	Diagnostics      datatypes.JSON
	Changes          datatypes.JSON
	StartedAt        time.Time
	FinishedAt       *time.Time
}

type FactoryConfigurationSyncClaim struct {
	Source  FactoryConfigurationSource
	Attempt FactoryConfigurationSyncAttempt
	ClaimID uuid.UUID
}

func (FactoryConfigurationSource) TableName() string {
	return "factory_configuration_sources"
}

func (FactoryConfigurationSyncAttempt) TableName() string {
	return "factory_configuration_sync_attempts"
}

func FindFactoryConfigurationSource(tx *gorm.DB, organizationID, factoryID uuid.UUID) (*FactoryConfigurationSource, error) {
	var source FactoryConfigurationSource
	err := tx.Where("organization_id = ? AND factory_id = ?", organizationID, factoryID).First(&source).Error
	return &source, err
}

func ListFactoryConfigurationSources(tx *gorm.DB, organizationID uuid.UUID, factoryIDs []uuid.UUID) ([]FactoryConfigurationSource, error) {
	if len(factoryIDs) == 0 {
		return nil, nil
	}
	var sources []FactoryConfigurationSource
	err := tx.Where("organization_id = ? AND factory_id IN ?", organizationID, factoryIDs).Find(&sources).Error
	return sources, err
}

func (s *FactoryConfigurationSource) LatestAttempt(tx *gorm.DB) (*FactoryConfigurationSyncAttempt, error) {
	if s.LatestAttemptID == nil {
		return nil, nil
	}
	var attempt FactoryConfigurationSyncAttempt
	err := tx.Where("id = ? AND organization_id = ? AND factory_id = ?", *s.LatestAttemptID, s.OrganizationID, s.FactoryID).First(&attempt).Error
	return &attempt, err
}

// DiagnosticAttempt finds the immutable context for diagnostics retained across
// source changes and retries. Interrupted attempts can have different diagnostics.
func (s *FactoryConfigurationSource) DiagnosticAttempt(tx *gorm.DB) (*FactoryConfigurationSyncAttempt, error) {
	var attempt FactoryConfigurationSyncAttempt
	err := tx.Where("organization_id = ? AND factory_id = ? AND outcome = ? AND diagnostics = ?::jsonb", s.OrganizationID, s.FactoryID, FactoryConfigurationSyncStatusFailed, string(s.Diagnostics)).
		Order("started_at DESC").First(&attempt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &attempt, nil
}

// SaveConfiguration is called after source selection and public-ID setup.
// The workspace lock also fences a worker that already loaded the old source.
func (s *FactoryConfigurationSource) SaveConfiguration(tx *gorm.DB, now time.Time) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		factory := &Factory{ID: s.FactoryID, OrganizationID: s.OrganizationID}
		if err := factory.LockForUpdate(tx); err != nil {
			return err
		}
		if _, err := factory.FindLine(tx, s.LineID); err != nil {
			return err
		}
		desired := *s
		existing, err := FindFactoryConfigurationSource(tx.Clauses(clause.Locking{Strength: "UPDATE"}), s.OrganizationID, s.FactoryID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if err := existing.finishInterruptedAttempt(tx, now, "The configuration source changed before sync completed."); err != nil {
				return err
			}
			desired.ServiceActorID = existing.ServiceActorID
			desired.Generation = existing.Generation + 1
			desired.QueueVersion = existing.QueueVersion + 1
			desired.CreatedAt = existing.CreatedAt
			desired.LatestAttemptID = existing.LatestAttemptID
			desired.LastAttemptAt = existing.LastAttemptAt
			desired.AttemptedCommit = existing.AttemptedCommit
			desired.SuccessfulCommit = existing.SuccessfulCommit
			desired.SuccessfulAt = existing.SuccessfulAt
			desired.SuccessfulSourceSnapshot = existing.SuccessfulSourceSnapshot
			desired.Diagnostics = existing.Diagnostics
		} else {
			actor, err := CreateFactoryConfigurationServiceActor(tx, s.OrganizationID, s.FactoryID)
			if err != nil {
				return err
			}
			desired.ServiceActorID = actor.ID
			desired.Generation = 1
			desired.QueueVersion = 1
			desired.CreatedAt = now
			desired.SuccessfulSourceSnapshot = datatypes.JSON(`{}`)
			desired.Diagnostics = datatypes.JSON(`[]`)
		}
		desired.Enabled = true
		desired.Status = FactoryConfigurationSyncStatusPending
		desired.Queued = true
		desired.RunAt = &now
		desired.Trigger = FactoryConfigurationSyncTriggerConfigure
		desired.ConfiguredByUserID = desired.InitiatingUserID
		desired.RetryCount = 0
		desired.clearClaim()
		desired.UpdatedAt = now
		if err := tx.Save(&desired).Error; err != nil {
			return err
		}
		*s = desired
		return nil
	})
}

func (s *FactoryConfigurationSource) Disable(tx *gorm.DB, now time.Time) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		current, err := lockFactoryConfigurationSource(tx, s.OrganizationID, s.FactoryID)
		if err != nil {
			return err
		}
		if !current.Enabled {
			*s = *current
			return nil
		}
		if err := current.finishInterruptedAttempt(tx, now, "Workspace configuration sync was disabled before the attempt completed."); err != nil {
			return err
		}
		current.Enabled = false
		current.Generation++
		current.Status = FactoryConfigurationSyncStatusDisabled
		current.Queued = false
		current.RunAt = nil
		current.clearClaim()
		current.UpdatedAt = now
		if err := tx.Save(current).Error; err != nil {
			return err
		}
		*s = *current
		return nil
	})
}

// Retire also removes the deleted workspace's source use and service actor.
// Disable alone keeps the actor so the same workspace can enable sync again.
func (s *FactoryConfigurationSource) Retire(tx *gorm.DB, now time.Time) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := s.Disable(tx, now); err != nil {
			return err
		}
		actor, err := FindActiveUserByIDAnyOrg(tx, s.ServiceActorID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && actor.IsManagedService() && actor.OrganizationID == s.OrganizationID {
			if err := actor.SoftDelete(tx, now, ""); err != nil {
				return err
			}
		}
		_, err = FindVCSProviderIntegrationBinding(tx, s.IntegrationID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return SyncVCSProviderBindingRepositories(tx, s.IntegrationID, ProviderGitHub)
	})
}

func (s *FactoryConfigurationSource) Enqueue(tx *gorm.DB, trigger string, userID *uuid.UUID, now time.Time) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		current, err := lockFactoryConfigurationSource(tx, s.OrganizationID, s.FactoryID)
		if err != nil {
			return err
		}
		if !current.Enabled {
			return ErrFactoryConfigurationSourceUnavailable
		}
		if err := current.enqueue(tx, trigger, userID, now); err != nil {
			return err
		}
		*s = *current
		return nil
	})
}

func EnqueueFactoryConfigurationPush(tx *gorm.DB, installationID, repositoryID int64, branch string, now time.Time) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		// Lock every workspace in ID order before updating sources, matching claims
		// and source edits without a round trip for each workspace.
		var factoryIDs []string
		err := tx.Model(&Factory{}).
			Joins("JOIN factory_configuration_sources AS source ON source.factory_id = factories.id AND source.organization_id = factories.organization_id").
			Where("source.enabled = TRUE AND source.installation_id = ? AND source.repository_id = ? AND source.branch = ?", installationID, repositoryID, branch).
			Order("factories.id").
			Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "factories"}}).
			Pluck("factories.id", &factoryIDs).Error
		if err != nil || len(factoryIDs) == 0 {
			return err
		}
		// Recheck the selection after waiting for workspace locks. Preserve claims
		// and history while advancing retries and retaining the oldest queued work.
		return tx.Model(&FactoryConfigurationSource{}).
			Where("factory_id = ANY(?::uuid[])", pq.Array(factoryIDs)).
			Where("enabled = TRUE AND installation_id = ? AND repository_id = ? AND branch = ?", installationID, repositoryID, branch).
			Updates(map[string]any{
				"run_at":             gorm.Expr("CASE WHEN queued THEN LEAST(run_at, ?) ELSE ? END", now, now),
				"queued":             true,
				"queue_version":      gorm.Expr("queue_version + 1"),
				"trigger":            FactoryConfigurationSyncTriggerPush,
				"initiating_user_id": nil,
				"retry_count":        0,
				"status":             gorm.Expr("CASE WHEN claim_id IS NOT NULL AND claim_expires_at > ? THEN status ELSE ? END", now, FactoryConfigurationSyncStatusPending),
				"updated_at":         now,
			}).Error
	})
}

func ClaimFactoryConfigurationSync(tx *gorm.DB, now time.Time, lease time.Duration) (*FactoryConfigurationSyncClaim, error) {
	var claimed *FactoryConfigurationSyncClaim
	err := tx.Transaction(func(tx *gorm.DB) error {
		// Lock the workspace first, as enqueue and disable do, before the source
		// and the attempt insert's foreign key locks.
		var factory Factory
		ready := "((claim_id IS NULL AND queued = TRUE AND run_at <= ?) OR (claim_id IS NOT NULL AND claim_expires_at <= ?))"
		err := tx.Select("factories.*").
			Joins("JOIN factory_configuration_sources ON factory_configuration_sources.factory_id = factories.id").
			Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "factories"}, Options: "SKIP LOCKED"}).
			Where("enabled = TRUE").Where(ready, now, now).
			Order("run_at ASC NULLS FIRST, factory_id").First(&factory).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var source FactoryConfigurationSource
		// Recheck readiness after acquiring the workspace lock.
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("factory_id = ? AND enabled = TRUE", factory.ID).
			Where(ready, now, now).First(&source).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := source.finishInterruptedAttempt(tx, now, "The worker lease expired before sync completed."); err != nil {
			return err
		}
		snapshot, err := json.Marshal(struct {
			LineID             uuid.UUID  `json:"line_id"`
			IntegrationID      uuid.UUID  `json:"integration_id"`
			InstallationID     int64      `json:"installation_id"`
			RepositoryID       int64      `json:"repository_id"`
			Repository         string     `json:"repository"`
			Branch             string     `json:"branch"`
			ManifestPath       string     `json:"manifest_path"`
			ConfiguredByUserID *uuid.UUID `json:"configured_by_user_id,omitempty"`
		}{LineID: source.LineID, IntegrationID: source.IntegrationID, InstallationID: source.InstallationID, RepositoryID: source.RepositoryID, Repository: source.Repository, Branch: source.Branch, ManifestPath: source.ManifestPath, ConfiguredByUserID: source.ConfiguredByUserID})
		if err != nil {
			return err
		}
		attempt := FactoryConfigurationSyncAttempt{ID: uuid.New(), OrganizationID: source.OrganizationID, FactoryID: source.FactoryID, Generation: source.Generation, SourceSnapshot: snapshot, Trigger: source.Trigger, InitiatingUserID: source.InitiatingUserID, Outcome: FactoryConfigurationSyncStatusSyncing, Diagnostics: datatypes.JSON(`[]`), Changes: datatypes.JSON(`[]`), StartedAt: now}
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		claimID := uuid.New()
		expiresAt := now.Add(lease)
		source.ClaimID = &claimID
		source.ClaimedAt = &now
		source.ClaimExpiresAt = &expiresAt
		source.ClaimedQueueVersion = source.QueueVersion
		source.Queued = false
		source.RunAt = nil
		source.RetryCount++
		source.Status = FactoryConfigurationSyncStatusSyncing
		source.LatestAttemptID = &attempt.ID
		source.LastAttemptAt = &now
		source.AttemptedCommit = ""
		source.UpdatedAt = now
		if err := tx.Save(&source).Error; err != nil {
			return err
		}
		claimed = &FactoryConfigurationSyncClaim{Source: source, Attempt: attempt, ClaimID: claimID}
		return nil
	})
	return claimed, err
}

// LockCurrent must run inside the apply transaction. Authority checks are
// separate so losing repository access does not prevent recording a failure.
func (c *FactoryConfigurationSyncClaim) LockCurrent(tx *gorm.DB, now time.Time) (*FactoryConfigurationSource, error) {
	source, err := lockFactoryConfigurationSource(tx, c.Source.OrganizationID, c.Source.FactoryID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrFactoryConfigurationClaimExpired
	}
	if err != nil {
		return nil, err
	}
	if !source.Enabled || source.Generation != c.Source.Generation || source.ClaimID == nil || *source.ClaimID != c.ClaimID || source.ClaimExpiresAt == nil || !source.ClaimExpiresAt.After(now) || source.LatestAttemptID == nil || *source.LatestAttemptID != c.Attempt.ID {
		return nil, ErrFactoryConfigurationClaimExpired
	}
	return source, nil
}

func (c *FactoryConfigurationSyncClaim) SetCommit(tx *gorm.DB, commit string) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		source, err := c.LockCurrent(tx, time.Now())
		if err != nil {
			return err
		}
		if err := tx.Model(&c.Attempt).Update("commit", commit).Error; err != nil {
			return err
		}
		return tx.Model(source).Update("attempted_commit", commit).Error
	})
}

func (c *FactoryConfigurationSyncClaim) Complete(tx *gorm.DB, commit string, changes, diagnostics datatypes.JSON, now time.Time) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		source, err := c.LockCurrent(tx, now)
		if err != nil {
			return err
		}
		if err := c.finish(tx, commit, FactoryConfigurationSyncStatusSuccessful, changes, diagnostics, now); err != nil {
			return err
		}
		source.Status = FactoryConfigurationSyncStatusSuccessful
		if source.Queued {
			source.Status = FactoryConfigurationSyncStatusPending
		}
		source.AttemptedCommit = commit
		source.SuccessfulCommit = commit
		source.SuccessfulAt = &now
		source.SuccessfulSourceSnapshot = c.Attempt.SourceSnapshot
		source.Diagnostics = configurationJSON(diagnostics)
		source.RetryCount = 0
		source.clearClaim()
		source.UpdatedAt = now
		return tx.Save(source).Error
	})
}

func (c *FactoryConfigurationSyncClaim) Fail(tx *gorm.DB, commit string, diagnostics datatypes.JSON, retryAt *time.Time, now time.Time) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		source, err := c.LockCurrent(tx, now)
		if err != nil {
			return err
		}
		if err := c.finish(tx, commit, FactoryConfigurationSyncStatusFailed, datatypes.JSON(`[]`), diagnostics, now); err != nil {
			return err
		}
		source.Status = FactoryConfigurationSyncStatusFailed
		if source.Queued {
			source.Status = FactoryConfigurationSyncStatusPending
		} else if retryAt != nil {
			source.Queued = true
			source.RunAt = retryAt
			source.Trigger = FactoryConfigurationSyncTriggerRetry
			source.InitiatingUserID = nil
		}
		source.AttemptedCommit = commit
		source.Diagnostics = configurationJSON(diagnostics)
		source.clearClaim()
		source.UpdatedAt = now
		return tx.Save(source).Error
	})
}

// ValidateAccess holds dependency state until the transaction commits. The
// binding lock is shared with grant reconciliation, including task settings.
func (s *FactoryConfigurationSource) ValidateAccess(tx *gorm.DB) error {
	locked := tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{})
	installation, err := FindVCSProviderInstallation(locked, ProviderGitHub, s.InstallationID)
	if err != nil {
		return configurationSourceAccessError(err)
	}
	if installation.SuspendedAt != nil {
		return fmt.Errorf("%w: GitHub installation is suspended", ErrFactoryConfigurationSourceUnavailable)
	}
	integration, err := FindIntegrationInTransaction(locked, s.OrganizationID, s.IntegrationID)
	if err != nil {
		return configurationSourceAccessError(err)
	}
	if integration.AppName != ProviderGitHub || integration.State != IntegrationStateReady {
		return fmt.Errorf("%w: GitHub connection is not ready", ErrFactoryConfigurationSourceUnavailable)
	}
	binding, err := FindVCSProviderIntegrationBinding(locked, s.IntegrationID)
	if err != nil {
		return configurationSourceAccessError(err)
	}
	if binding.OrganizationID != s.OrganizationID || binding.Provider != ProviderGitHub || binding.InstallationID != s.InstallationID {
		return fmt.Errorf("%w: GitHub connection does not match the source", ErrFactoryConfigurationSourceUnavailable)
	}
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", fmt.Sprintf("vcs-provider-binding-repositories:%s", s.IntegrationID)).Error; err != nil {
		return err
	}
	repository, err := FindVCSProviderRepository(locked, ProviderGitHub, s.RepositoryID)
	if err != nil {
		return configurationSourceAccessError(err)
	}
	if repository.InstallationID != s.InstallationID {
		return fmt.Errorf("%w: source repository is no longer installed", ErrFactoryConfigurationSourceUnavailable)
	}
	var grant VCSProviderIntegrationRepository
	if err := locked.Where("integration_id = ? AND provider = ? AND repository_id = ?", s.IntegrationID, ProviderGitHub, s.RepositoryID).First(&grant).Error; err != nil {
		return configurationSourceAccessError(err)
	}
	actor, err := FindActiveUserByIDAnyOrg(locked, s.ServiceActorID)
	if err != nil {
		return configurationSourceAccessError(err)
	}
	if actor.OrganizationID != s.OrganizationID || !actor.IsManagedService() || actor.AccountID != nil || actor.TokenHash != "" || actor.IsOwner {
		return fmt.Errorf("%w: service actor is not authorized", ErrFactoryConfigurationSourceUnavailable)
	}
	return nil
}

func lockFactoryConfigurationSource(tx *gorm.DB, organizationID, factoryID uuid.UUID) (*FactoryConfigurationSource, error) {
	factory := &Factory{ID: factoryID, OrganizationID: organizationID}
	if err := factory.LockForUpdate(tx); err != nil {
		return nil, err
	}
	return FindFactoryConfigurationSource(tx.Clauses(clause.Locking{Strength: "UPDATE"}), organizationID, factoryID)
}

func (s *FactoryConfigurationSource) enqueue(tx *gorm.DB, trigger string, userID *uuid.UUID, now time.Time) error {
	// Keep the oldest pending work in place while allowing pushes to advance a retry.
	if !s.Queued || s.RunAt == nil || now.Before(*s.RunAt) {
		s.RunAt = &now
	}
	s.Queued = true
	s.QueueVersion++
	s.Trigger = trigger
	s.InitiatingUserID = userID
	s.RetryCount = 0
	if s.ClaimID == nil || s.ClaimExpiresAt == nil || !s.ClaimExpiresAt.After(now) {
		s.Status = FactoryConfigurationSyncStatusPending
	}
	s.UpdatedAt = now
	return tx.Save(s).Error
}

func (s *FactoryConfigurationSource) clearClaim() {
	s.ClaimID = nil
	s.ClaimedAt = nil
	s.ClaimExpiresAt = nil
	s.ClaimedQueueVersion = 0
}

func (s *FactoryConfigurationSource) finishInterruptedAttempt(tx *gorm.DB, now time.Time, message string) error {
	if s.ClaimID == nil || s.LatestAttemptID == nil {
		return nil
	}
	diagnostics, err := json.Marshal([]map[string]string{{"field": "source", "message": message}})
	if err != nil {
		return err
	}
	return tx.Model(&FactoryConfigurationSyncAttempt{}).
		Where("id = ? AND outcome = ?", *s.LatestAttemptID, FactoryConfigurationSyncStatusSyncing).
		Updates(map[string]any{"outcome": FactoryConfigurationSyncStatusFailed, "finished_at": now, "diagnostics": datatypes.JSON(diagnostics), "changes": datatypes.JSON(`[]`)}).Error
}

func (c *FactoryConfigurationSyncClaim) finish(tx *gorm.DB, commit, outcome string, changes, diagnostics datatypes.JSON, now time.Time) error {
	result := tx.Model(&FactoryConfigurationSyncAttempt{}).
		Where("id = ? AND factory_id = ? AND generation = ? AND outcome = ?", c.Attempt.ID, c.Source.FactoryID, c.Source.Generation, FactoryConfigurationSyncStatusSyncing).
		Updates(map[string]any{"commit": commit, "outcome": outcome, "changes": configurationJSON(changes), "diagnostics": configurationJSON(diagnostics), "finished_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrFactoryConfigurationClaimExpired
	}
	return nil
}

func configurationJSON(value datatypes.JSON) datatypes.JSON {
	if len(value) == 0 || string(value) == "null" {
		return datatypes.JSON(`[]`)
	}
	return value
}

func configurationSourceAccessError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("%w: source access was removed", ErrFactoryConfigurationSourceUnavailable)
	}
	return err
}
