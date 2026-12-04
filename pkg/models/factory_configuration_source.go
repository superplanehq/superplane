package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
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
	FactoryID               uuid.UUID `gorm:"primaryKey"`
	OrganizationID          uuid.UUID
	LineID                  uuid.UUID
	IntegrationID           uuid.UUID
	InstallationID          int64
	Provider                string
	InstallationExternalID  string
	RepositoryExternalID    string
	RepositoryID            int64
	Repository              string
	Branch                  string
	ManifestPath            string
	ServiceActorID          uuid.UUID
	Generation              int64
	Enabled                 bool
	Status                  string
	LatestAttemptID         *uuid.UUID
	LastSuccessfulAttemptID *uuid.UUID
	DiagnosticAttemptID     *uuid.UUID
	RunAt                   *time.Time
	Trigger                 string
	InitiatingUserID        *uuid.UUID
	ConfiguredByUserID      *uuid.UUID
	ClaimExpiresAt          *time.Time
	RetryCount              int
	CreatedAt               time.Time
	UpdatedAt               time.Time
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
}

func (FactoryConfigurationSource) TableName() string {
	return "factory_configuration_sources"
}

func (FactoryConfigurationSyncAttempt) TableName() string {
	return "factory_configuration_sync_attempts"
}

func (s *FactoryConfigurationSource) ProviderName() string {
	if s.Provider == "" {
		return ProviderGitHub
	}
	return s.Provider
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

func ListFactoryConfigurationSyncAttempts(tx *gorm.DB, organizationID uuid.UUID, attemptIDs []uuid.UUID) ([]FactoryConfigurationSyncAttempt, error) {
	if len(attemptIDs) == 0 {
		return nil, nil
	}
	var attempts []FactoryConfigurationSyncAttempt
	err := tx.Where("organization_id = ? AND id IN ?", organizationID, attemptIDs).Find(&attempts).Error
	return attempts, err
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
		desired.Provider = s.ProviderName()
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
			desired.CreatedAt = existing.CreatedAt
			desired.LatestAttemptID = existing.LatestAttemptID
			desired.LastSuccessfulAttemptID = existing.LastSuccessfulAttemptID
			desired.DiagnosticAttemptID = existing.DiagnosticAttemptID
		} else {
			actor, err := CreateFactoryConfigurationServiceActor(tx, s.OrganizationID, s.FactoryID)
			if err != nil {
				return err
			}
			desired.ServiceActorID = actor.ID
			desired.Generation = 1
			desired.CreatedAt = now
		}
		desired.Enabled = true
		desired.Status = FactoryConfigurationSyncStatusPending
		desired.RunAt = &now
		desired.Trigger = FactoryConfigurationSyncTriggerConfigure
		desired.ConfiguredByUserID = desired.InitiatingUserID
		desired.RetryCount = 0
		desired.ClaimExpiresAt = nil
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
		current.RunAt = nil
		current.ClaimExpiresAt = nil
		current.UpdatedAt = now
		if err := tx.Save(current).Error; err != nil {
			return err
		}
		*s = *current
		return RetireUnusedFactoryConfigurationSyncWebhooks(tx, s.IntegrationID)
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
		return SyncVCSProviderBindingRepositories(tx, s.IntegrationID, s.ProviderName())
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

func ClaimFactoryConfigurationSync(tx *gorm.DB, now time.Time, lease time.Duration) (*FactoryConfigurationSyncClaim, error) {
	var claimed *FactoryConfigurationSyncClaim
	err := tx.Transaction(func(tx *gorm.DB) error {
		// Lock the workspace first, as enqueue and disable do, before the source
		// and the attempt insert's foreign key locks.
		var factory Factory
		ready := "((claim_expires_at IS NULL AND run_at <= ?) OR claim_expires_at <= ?)"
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
			LineID                 uuid.UUID  `json:"line_id"`
			IntegrationID          uuid.UUID  `json:"integration_id"`
			InstallationID         int64      `json:"installation_id"`
			Provider               string     `json:"provider"`
			InstallationExternalID string     `json:"installation_external_id,omitempty"`
			RepositoryExternalID   string     `json:"repository_external_id,omitempty"`
			RepositoryID           int64      `json:"repository_id"`
			Repository             string     `json:"repository"`
			Branch                 string     `json:"branch"`
			ManifestPath           string     `json:"manifest_path"`
			ConfiguredByUserID     *uuid.UUID `json:"configured_by_user_id,omitempty"`
		}{Provider: source.ProviderName(), InstallationExternalID: source.InstallationExternalID, RepositoryExternalID: source.RepositoryExternalID, LineID: source.LineID, IntegrationID: source.IntegrationID, InstallationID: source.InstallationID, RepositoryID: source.RepositoryID, Repository: source.Repository, Branch: source.Branch, ManifestPath: source.ManifestPath, ConfiguredByUserID: source.ConfiguredByUserID})
		if err != nil {
			return err
		}
		attempt := FactoryConfigurationSyncAttempt{ID: uuid.New(), OrganizationID: source.OrganizationID, FactoryID: source.FactoryID, Generation: source.Generation, SourceSnapshot: snapshot, Trigger: source.Trigger, InitiatingUserID: source.InitiatingUserID, Outcome: FactoryConfigurationSyncStatusSyncing, Diagnostics: datatypes.JSON(`[]`), Changes: datatypes.JSON(`[]`), StartedAt: now}
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		expiresAt := now.Add(lease)
		source.ClaimExpiresAt = &expiresAt
		source.RunAt = nil
		source.RetryCount++
		source.Status = FactoryConfigurationSyncStatusSyncing
		source.LatestAttemptID = &attempt.ID
		source.UpdatedAt = now
		if err := tx.Save(&source).Error; err != nil {
			return err
		}
		claimed = &FactoryConfigurationSyncClaim{Source: source, Attempt: attempt}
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
	if !source.Enabled || source.Generation != c.Source.Generation || source.ClaimExpiresAt == nil || !source.ClaimExpiresAt.After(now) || source.LatestAttemptID == nil || *source.LatestAttemptID != c.Attempt.ID {
		return nil, ErrFactoryConfigurationClaimExpired
	}
	return source, nil
}

func (c *FactoryConfigurationSyncClaim) SetCommit(tx *gorm.DB, commit string) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		_, err := c.LockCurrent(tx, time.Now())
		if err != nil {
			return err
		}
		return tx.Model(&c.Attempt).Update("commit", commit).Error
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
		if source.RunAt != nil {
			source.Status = FactoryConfigurationSyncStatusPending
		}
		source.LastSuccessfulAttemptID = &c.Attempt.ID
		source.DiagnosticAttemptID = nil
		source.RetryCount = 0
		source.ClaimExpiresAt = nil
		source.UpdatedAt = now
		return tx.Save(source).Error
	})
}

func (c *FactoryConfigurationSyncClaim) Fail(tx *gorm.DB, commit string, diagnostics datatypes.JSON, retryAt *time.Time, now time.Time) error {
	var messages []json.RawMessage
	if err := json.Unmarshal(configurationJSON(diagnostics), &messages); err != nil {
		return err
	}
	return tx.Transaction(func(tx *gorm.DB) error {
		source, err := c.LockCurrent(tx, now)
		if err != nil {
			return err
		}
		if err := c.finish(tx, commit, FactoryConfigurationSyncStatusFailed, datatypes.JSON(`[]`), diagnostics, now); err != nil {
			return err
		}
		source.Status = FactoryConfigurationSyncStatusFailed
		if source.RunAt != nil {
			source.Status = FactoryConfigurationSyncStatusPending
		} else if retryAt != nil {
			source.RunAt = retryAt
			source.Trigger = FactoryConfigurationSyncTriggerRetry
			source.InitiatingUserID = nil
		}
		source.DiagnosticAttemptID = nil
		if len(messages) > 0 {
			source.DiagnosticAttemptID = &c.Attempt.ID
		}
		source.ClaimExpiresAt = nil
		source.UpdatedAt = now
		return tx.Save(source).Error
	})
}

// ValidateAccess holds dependency state until the transaction commits. The
// binding lock is shared with grant reconciliation, including task settings.

func (s *FactoryConfigurationSource) ValidateAccess(tx *gorm.DB) error {
	if s.ProviderName() == ProviderBitbucket {
		return s.validateBitbucketAccess(tx)
	}
	if s.ProviderName() != ProviderGitHub {
		return ErrFactoryConfigurationSourceUnavailable
	}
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

// The source row is the repository grant for a Forge connection. Live user
// permissions are also checked by the sync action before fetch and apply.
func (s *FactoryConfigurationSource) validateBitbucketAccess(tx *gorm.DB) error {
	locked := tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{})
	integration, err := FindIntegrationInTransaction(locked, s.OrganizationID, s.IntegrationID)
	if err != nil {
		return configurationSourceAccessError(err)
	}
	metadata := integration.Metadata.Data()
	if integration.AppName != ProviderBitbucket || integration.State != IntegrationStateReady || metadata["authType"] != "forgeApp" || metadata["forgeInstallationId"] != s.InstallationExternalID {
		return fmt.Errorf("%w: Bitbucket connection does not match the source", ErrFactoryConfigurationSourceUnavailable)
	}
	installation, err := FindBitbucketForgeInstallation(locked, s.InstallationExternalID)
	if err != nil {
		return configurationSourceAccessError(err)
	}
	if installation.Stale(time.Now()) || s.RepositoryExternalID == "" {
		return ErrFactoryConfigurationSourceUnavailable
	}
	workspace, _, ok := strings.Cut(s.Repository, "/")
	installedWorkspace := installation.WorkspaceSlug
	// Forge lifecycle deliveries can identify the workspace only by UUID.
	if installedWorkspace == "" {
		selectedWorkspace, _ := metadata["workspace"].(map[string]any)
		installedWorkspace, _ = selectedWorkspace["slug"].(string)
	}
	if !ok || !strings.EqualFold(workspace, installedWorkspace) && strings.Trim(workspace, "{}") != strings.Trim(installation.WorkspaceUUID, "{}") {
		return fmt.Errorf("%w: source repository is outside the installed workspace", ErrFactoryConfigurationSourceUnavailable)
	}
	if s.ConfiguredByUserID == nil {
		return ErrFactoryConfigurationSourceUnavailable
	}
	editor, err := FindActiveUserByIDAnyOrg(locked, *s.ConfiguredByUserID)
	if err != nil {
		return configurationSourceAccessError(err)
	}
	if editor.OrganizationID != s.OrganizationID || editor.AccountID == nil || editor.IsManagedService() {
		return ErrFactoryConfigurationSourceUnavailable
	}
	if _, err := FindAccountLinkedAccount(locked, *editor.AccountID, ProviderBitbucket); err != nil {
		return configurationSourceAccessError(err)
	}
	actor, err := FindActiveUserByIDAnyOrg(locked, s.ServiceActorID)
	if err != nil {
		return configurationSourceAccessError(err)
	}
	if actor.OrganizationID != s.OrganizationID || !actor.IsManagedService() || actor.AccountID != nil || actor.TokenHash != "" || actor.IsOwner {
		return ErrFactoryConfigurationSourceUnavailable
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
	if s.RunAt == nil || now.Before(*s.RunAt) {
		s.RunAt = &now
	}
	s.Trigger = trigger
	s.InitiatingUserID = userID
	s.RetryCount = 0
	if s.ClaimExpiresAt == nil || !s.ClaimExpiresAt.After(now) {
		s.Status = FactoryConfigurationSyncStatusPending
	}
	s.UpdatedAt = now
	return tx.Save(s).Error
}

func (s *FactoryConfigurationSource) finishInterruptedAttempt(tx *gorm.DB, now time.Time, message string) error {
	if s.ClaimExpiresAt == nil || s.LatestAttemptID == nil {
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
