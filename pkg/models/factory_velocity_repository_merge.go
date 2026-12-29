package models

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Who wrote the merge. The velocity report draws one series per source.
const (
	// FactoryVelocityMergeSourcePeople is work a person wrote by hand.
	FactoryVelocityMergeSourcePeople = "people"

	// FactoryVelocityMergeSourceAgent is work the SuperPlane agent wrote. The
	// sync recognizes it by the agent co-author trailer on the merge commit,
	// which names the agent whichever instance opened the pull request.
	FactoryVelocityMergeSourceAgent = "agent"
)

const factoryVelocityRepositoryMergeBatchSize = 200

// FactoryVelocityRepositoryMerge records a repository merge that no workspace
// task tracked when the worker synced it.
//
// MergedAt keeps the exact merge instant, so the velocity chart buckets a merge
// into the correct day whatever timezone it is rendered in.
//
// Provider qualifies the merge by Git host. Rows written before provider
// tracking backfilled as github. AuthorUUID carries the Bitbucket account
// UUID for identity matching; GitHub rows match on login and leave it empty.
type FactoryVelocityRepositoryMerge struct {
	ID              uuid.UUID
	OrganizationID  uuid.UUID
	FactoryID       uuid.UUID
	Provider        string
	Repository      string
	Number          int64
	Source          string
	AuthorLogin     string
	AuthorUUID      string
	AuthorName      string
	AuthorAvatarURL string
	MergedAt        time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// NewFactoryVelocityRepositoryMerge normalizes the repository so the unique
// index matches whatever case the provider reported. An empty provider means
// github, so existing callers keep writing GitHub rows.
func NewFactoryVelocityRepositoryMerge(
	organizationID, factoryID uuid.UUID,
	repository string,
	number int64,
	source string,
	mergedAt time.Time,
) FactoryVelocityRepositoryMerge {
	now := time.Now()
	return FactoryVelocityRepositoryMerge{
		ID:             uuid.New(),
		OrganizationID: organizationID,
		FactoryID:      factoryID,
		Provider:       ProviderGitHub,
		Repository:     strings.ToLower(strings.TrimSpace(repository)),
		Number:         number,
		Source:         source,
		MergedAt:       mergedAt,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func (FactoryVelocityRepositoryMerge) TableName() string {
	return "factory_velocity_repository_merges"
}

// IsAgent reports whether the SuperPlane agent wrote the merge.
func (m FactoryVelocityRepositoryMerge) IsAgent() bool {
	return m.Source == FactoryVelocityMergeSourceAgent
}

// ReplaceFactoryVelocityRepositoryMerges swaps the stored merges of a window for
// a freshly computed set.
//
// The sync recomputes a whole window rather than adding to it, so a pull request
// that SuperPlane recorded after the merge was first seen, or a merge that
// changed source, stops counting the old way on the next tick.
//
// The delete scopes to the given provider so one host never wipes the other.
func ReplaceFactoryVelocityRepositoryMerges(
	tx *gorm.DB,
	factoryID uuid.UUID,
	provider string,
	from, to time.Time,
	merges []FactoryVelocityRepositoryMerge,
	repository ...string,
) error {
	if strings.TrimSpace(provider) == "" {
		provider = ProviderGitHub
	}
	for i := range merges {
		if strings.TrimSpace(merges[i].Provider) == "" {
			merges[i].Provider = provider
		}
	}
	query := tx.Where("factory_id = ? AND provider = ? AND merged_at >= ? AND merged_at < ?", factoryID, provider, from, to)
	if len(repository) > 0 {
		query = query.Where("repository = ?", CanonicalContextRepo(repository[0]))
	} else if len(merges) > 0 {
		query = query.Where("repository = ?", merges[0].Repository)
	}
	err := query.
		Delete(&FactoryVelocityRepositoryMerge{}).Error
	if err != nil {
		return err
	}

	if len(merges) == 0 {
		return nil
	}

	// A merge that arrives twice in one window, or one just outside the
	// deleted range, must not break the write.
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "factory_id"},
			{Name: "provider"},
			{Name: "repository"},
			{Name: "number"},
		},
		DoUpdates: clause.AssignmentColumns([]string{
			"source",
			"author_login",
			"author_uuid",
			"author_name",
			"author_avatar_url",
			"merged_at",
			"updated_at",
		}),
	}).CreateInBatches(merges, factoryVelocityRepositoryMergeBatchSize).Error
}

// ReconcileFactoryVelocityRepositories removes excluded history and progress.
// A repository added again must backfill rather than reuse an old watermark.
func ReconcileFactoryVelocityRepositories(tx *gorm.DB, factoryID uuid.UUID, repositories []string) error {
	canonical := make([]string, 0, len(repositories))
	for _, repository := range repositories {
		canonical = append(canonical, CanonicalContextRepo(repository))
	}
	return tx.Transaction(func(tx *gorm.DB) error {
		merges := tx.Where("factory_id = ?", factoryID)
		syncs := tx.Where("factory_id = ? AND scope_repository <> ''", factoryID)
		if len(canonical) > 0 {
			merges = merges.Where("repository NOT IN ?", canonical)
			syncs = syncs.Where("scope_repository NOT IN ?", canonical)
		}
		// Lock progress before history, in the same order as a worker's save.
		if err := syncs.Delete(&FactoryVelocitySync{}).Error; err != nil {
			return err
		}
		return merges.Delete(&FactoryVelocityRepositoryMerge{}).Error
	})
}

// DeleteFactoryVelocityRepositoryMerges drops every stored merge of a workspace.
// The sync calls it when the workspace changed its repository, so merges of the
// repository it no longer reports on do not linger.
func DeleteFactoryVelocityRepositoryMerges(tx *gorm.DB, factoryID uuid.UUID) error {
	return tx.Where("factory_id = ?", factoryID).
		Delete(&FactoryVelocityRepositoryMerge{}).Error
}

// ListFactoryVelocityRepositoryMerges returns untracked merges in [from, to),
// oldest first. A task can link a PR after its merge leaves the sync window.
func ListFactoryVelocityRepositoryMerges(
	tx *gorm.DB,
	factoryID uuid.UUID,
	from, to time.Time,
) ([]FactoryVelocityRepositoryMerge, error) {
	var merges []FactoryVelocityRepositoryMerge
	err := tx.
		Table("factory_velocity_repository_merges AS m").
		Select("m.*").
		Joins(`LEFT JOIN factory_velocity_syncs s ON s.factory_id = m.factory_id
			AND s.scope_repository = m.repository AND m.provider = ?`, ProviderGitHub).
		Where("m.factory_id = ? AND m.merged_at >= ? AND m.merged_at < ?", factoryID, from, to).
		Where(`NOT EXISTS (
			SELECT 1 FROM factory_pull_requests p
			WHERE p.factory_id = m.factory_id AND p.provider = m.provider
				AND lower(p.repository) = m.repository AND p.number = m.number
				AND (NULLIF(s.pr_host, '') IS NULL OR ` + velocityPRLinkHostSQL + ` = s.pr_host)
		)`).
		Order("m.merged_at ASC").
		Find(&merges).Error
	if err != nil {
		return nil, err
	}
	return merges, nil
}
