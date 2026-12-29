package workers

import (
	"context"
	"fmt"
	"time"

	"github.com/google/go-github/v84/github"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
)

type githubPRScan struct {
	client    *common.Client
	remaining int
}

type githubPRSnapshot struct {
	host       string
	rows       []models.FactoryVelocityPR
	syncedAt   time.Time
	nextPage   int
	resumeFrom *time.Time
}

type githubPullPages struct {
	requests        int
	pulls           []*github.PullRequest
	nextPage        int
	oldestUpdate    time.Time
	deferredUpdates bool
}

// Metrics runs after the merge transaction commits. Failed attempts leave
// the People report and the last successful PR cursor intact.
func (w *FactoryVelocitySyncWorker) syncPRActivity(
	ctx context.Context,
	target models.FactoryVelocitySyncTarget,
	sync *models.FactoryVelocitySync,
	scan *githubPRScan,
) {
	if scan.remaining == 0 {
		return
	}
	host := scan.client.Host().WebHostname()
	now := w.now()
	if sync.PRHost == host && sync.PRNextPage == 0 && sync.PRSyncedAt != nil &&
		now.Before(sync.PRSyncedAt.Add(models.FactoryVelocityPRRefreshInterval)) {
		return
	}
	db := database.DB(ctx)
	enabled, err := models.OrganizationHasExperimentalFeatures(db, target.OrganizationID, features.FeatureFactoryMetrics)
	if err != nil {
		w.logger.WithError(err).Warnf("Could not check Metrics access for workspace %s", target.FactoryID)
		return
	}
	if !enabled {
		return
	}
	cursor := sync
	if sync.PRHost != host {
		// Keep the original claim until the new host's snapshot commits.
		cursor = &models.FactoryVelocitySync{FactoryID: sync.FactoryID, ScopeRepository: sync.ScopeRepository}
	}
	prs, err := listGitHubVelocityPRs(ctx, scan.client, target.Repository, cursor, now, scan.remaining)
	if err == nil {
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := sync.LockClaim(tx, target.IntegrationID); err != nil {
				return err
			}
			return sync.StorePullRequests(tx, prs.host, prs.rows, prs.syncedAt, prs.nextPage, prs.resumeFrom)
		})
	}
	if err == nil {
		return
	}
	w.logger.WithError(err).Warnf("Could not refresh GitHub PR activity for workspace %s", target.FactoryID)
	if sync.PRSyncedAt != nil && sync.PRHost == host {
		return
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := sync.LockClaim(tx, target.IntegrationID); err != nil {
			return err
		}
		return sync.RecordPRFailure(tx, host)
	})
	if err != nil {
		w.logger.WithError(err).Warnf("Could not record GitHub PR sync failure for workspace %s", target.FactoryID)
	}
}

// Keep the original cutoff across batches. PRSyncedAt advances only
// after the worker covers the newest updates.
func githubPRUpdateStart(sync *models.FactoryVelocitySync, historyStart time.Time) time.Time {
	if sync.PRNextPage > 0 {
		if sync.PRResumeFrom != nil && sync.PRResumeFrom.After(historyStart) {
			return *sync.PRResumeFrom
		}
		return historyStart
	}
	if sync.PRSyncedAt == nil {
		return historyStart
	}
	from := sync.PRSyncedAt.Add(-time.Hour)
	if from.Before(historyStart) {
		return historyStart
	}
	return from
}

// Fetch the latest 60 days first. On later syncs, refresh recent changes
// before resuming older history.
func listGitHubVelocityPRs(
	ctx context.Context,
	client *common.Client,
	repository string,
	sync *models.FactoryVelocitySync,
	now time.Time,
	budget int,
) (*githubPRSnapshot, error) {
	start := models.FactoryVelocityPRHistoryStart(now)
	updateFrom := githubPRUpdateStart(sync, start)
	from := updateFrom
	if sync.PRSyncedAt == nil {
		from = now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -velocitySyncBackfillDays)
	}
	pages, err := readGitHubPRPages(ctx, client, repository, "all", from, sync, budget)
	if err != nil {
		return nil, err
	}
	rows, err := velocityPRRows(sync, repository, pages.pulls, start)
	if err != nil {
		return nil, err
	}
	snapshot := &githubPRSnapshot{host: client.Host().WebHostname(), rows: rows, syncedAt: now}
	if pages.deferredUpdates {
		// The next refresh must still include changes at the front of the list.
		snapshot.syncedAt = *sync.PRSyncedAt
	}
	if pages.nextPage != 0 && !pages.oldestUpdate.Before(updateFrom) {
		snapshot.nextPage = pages.nextPage
		snapshot.resumeFrom = &updateFrom
	}
	return snapshot, nil
}

func readGitHubPRPages(
	ctx context.Context,
	client *common.Client,
	repository, state string,
	from time.Time,
	sync *models.FactoryVelocitySync,
	budget int,
) (githubPullPages, error) {
	opts := &github.PullRequestListOptions{
		State: state, Sort: "updated", Direction: "desc",
		ListOptions: github.ListOptions{PerPage: velocitySyncPageSize, Page: 1},
	}
	var pages githubPullPages
	for remaining := budget; remaining > 0; remaining-- {
		if sync != nil && sync.PRSyncedAt != nil && opts.Page < sync.PRNextPage {
			// Reserve one request for new history. Overlap the preceding page
			// only when it cannot consume the last request.
			caughtUp := pages.requests > 0 && pages.oldestUpdate.Before(sync.PRSyncedAt.Add(-time.Hour))
			if remaining == 1 {
				opts.Page = sync.PRNextPage
				pages.deferredUpdates = !caughtUp
			} else if caughtUp {
				opts.Page = sync.PRNextPage - 1
			}
		}
		pulls, resp, err := client.ListPullRequests(ctx, repository, opts)
		if err != nil {
			return githubPullPages{}, fmt.Errorf("list repository pull requests: %w", err)
		}
		pages.requests++
		pages.pulls = append(pages.pulls, pulls...)
		pages.nextPage = resp.NextPage
		if pages.nextPage == 0 {
			pages.oldestUpdate = time.Time{}
			break
		}
		if pages.nextPage <= opts.Page {
			return githubPullPages{}, fmt.Errorf("GitHub pull request pagination did not advance past page %d", opts.Page)
		}
		if len(pulls) == 0 || pulls[len(pulls)-1].GetUpdatedAt().Time.IsZero() {
			return githubPullPages{}, fmt.Errorf("missing GitHub pull request timestamp on page %d", opts.Page)
		}
		oldest := pulls[len(pulls)-1].GetUpdatedAt().Time
		pages.oldestUpdate = oldest
		if oldest.Before(from) {
			break
		}
		opts.Page = pages.nextPage
	}
	return pages, nil
}

func velocityPRRows(
	sync *models.FactoryVelocitySync,
	repository string,
	pulls []*github.PullRequest,
	start time.Time,
) ([]models.FactoryVelocityPR, error) {
	repository = models.CanonicalContextRepo(repository)
	rows := make([]models.FactoryVelocityPR, 0, len(pulls))
	index := make(map[int64]int, len(pulls))
	for _, pull := range pulls {
		if pull.GetNumber() == 0 || pull.GetCreatedAt().Time.IsZero() || pull.GetUpdatedAt().Time.IsZero() {
			return nil, fmt.Errorf("incomplete GitHub PR data for %s#%d", repository, pull.GetNumber())
		}
		if pull.GetCreatedAt().Time.Before(start) && pull.GetMergedAt().Time.Before(start) {
			continue
		}
		row := models.FactoryVelocityPR{
			FactoryID:  sync.FactoryID,
			Repository: repository,
			Number:     int64(pull.GetNumber()),
			OpenedAt:   pull.GetCreatedAt().Time,
			UpdatedAt:  pull.GetUpdatedAt().Time,
		}
		if pull.MergedAt != nil {
			row.MergedAt = &pull.MergedAt.Time
		}
		if pull.ClosedAt != nil {
			row.ClosedAt = &pull.ClosedAt.Time
		}
		if i, seen := index[row.Number]; seen {
			if row.UpdatedAt.After(rows[i].UpdatedAt) {
				rows[i] = row
			}
			continue
		}
		index[row.Number] = len(rows)
		rows = append(rows, row)
	}
	return rows, nil
}
