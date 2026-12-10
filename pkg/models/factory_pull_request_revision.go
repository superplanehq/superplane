package models

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type FactoryPullRequestRevision struct {
	ID            uuid.UUID
	PullRequestID uuid.UUID
	SHA           string
	ObservedAt    time.Time
}

type FactoryPullRequestObserveResult struct {
	Revision *FactoryPullRequestRevision
	Current  bool
}

func (FactoryPullRequestRevision) TableName() string {
	return "factory_pull_request_revisions"
}

func (p *FactoryPullRequest) LockForUpdate(tx *gorm.DB) error {
	return p.lock(tx, "")
}

// TryLockForUpdate locks the pull request without waiting.
func (p *FactoryPullRequest) TryLockForUpdate(tx *gorm.DB) error {
	return p.lock(tx, "NOWAIT")
}

func (p *FactoryPullRequest) lock(tx *gorm.DB, options string) error {
	var locked FactoryPullRequest
	err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: options}).
		Where("id = ?", p.ID).
		First(&locked).
		Error
	if err != nil {
		return err
	}
	*p = locked
	return nil
}

func (p *FactoryPullRequest) ObserveRevision(tx *gorm.DB, sha string) (*FactoryPullRequestObserveResult, error) {
	if err := p.LockForUpdate(tx); err != nil {
		return nil, err
	}

	sha = strings.TrimSpace(sha)
	if sha == "" {
		return nil, fmt.Errorf("%w: revision sha is required", ErrFactoryPullRequestInvalid)
	}

	revision, _, err := findOrCreatePullRequestRevision(tx, p.ID, sha)
	if err != nil {
		return nil, err
	}

	result := &FactoryPullRequestObserveResult{Revision: revision}
	if p.CurrentRevisionID != nil && *p.CurrentRevisionID == revision.ID {
		result.Current = true
		return result, nil
	}

	// The caller observed the live head. Always move the pointer, including
	// a force-push back to a SHA we already stored. Do not cancel runs
	// still bound to the former SHA. A check fixer often creates that head.
	p.CurrentRevisionID = &revision.ID
	updates := map[string]any{"current_revision_id": revision.ID}
	if p.MergeableHeadSHA != sha {
		p.Mergeable = false
		p.MergeBlockedReason = ""
		p.MergeBlockedMessage = ""
		p.MergeableHeadSHA = ""
		p.MergeableAllowedMethods = ""
		updates["mergeable"] = false
		updates["merge_blocked_reason"] = ""
		updates["merge_blocked_message"] = ""
		updates["mergeable_head_sha"] = ""
		updates["mergeable_allowed_methods"] = ""
	}
	if err := tx.Model(p).Updates(updates).Error; err != nil {
		return nil, err
	}
	result.Current = true
	return result, nil
}

func FindPullRequestRevision(tx *gorm.DB, id uuid.UUID) (*FactoryPullRequestRevision, error) {
	var revision FactoryPullRequestRevision
	err := tx.Where("id = ?", id).First(&revision).Error
	if err != nil {
		return nil, err
	}
	return &revision, nil
}

func findOrCreatePullRequestRevision(tx *gorm.DB, pullRequestID uuid.UUID, sha string) (*FactoryPullRequestRevision, bool, error) {
	var existing FactoryPullRequestRevision
	err := tx.Where("pull_request_id = ? AND sha = ?", pullRequestID, sha).First(&existing).Error
	if err == nil {
		return &existing, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}

	now := time.Now()
	revision := &FactoryPullRequestRevision{
		ID:            uuid.New(),
		PullRequestID: pullRequestID,
		SHA:           sha,
		ObservedAt:    now,
	}
	if err := tx.Create(revision).Error; err != nil {
		if isPullRequestRevisionSHAConflict(err) {
			if reloadErr := tx.Where("pull_request_id = ? AND sha = ?", pullRequestID, sha).First(&existing).Error; reloadErr != nil {
				return nil, false, reloadErr
			}
			return &existing, false, nil
		}
		return nil, false, err
	}
	return revision, true, nil
}

func isPullRequestRevisionSHAConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.ConstraintName == factoryPullRequestRevisionSHAUniqueConstraint
}
