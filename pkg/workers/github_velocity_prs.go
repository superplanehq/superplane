package workers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/go-github/v84/github"

	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
)

type githubPRSnapshot struct {
	host       string
	rows       []models.FactoryVelocityPR
	syncedAt   time.Time
	nextPage   int
	resumeFrom *time.Time
}

type githubPullPages struct {
	pulls        []*github.PullRequest
	nextPage     int
	oldestUpdate time.Time
}

// Keep the original cutoff across batches. PRSyncedAt advances each time
// the worker reads the newest pages, even while older updates are pending.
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
	appSlug string,
) (*githubPRSnapshot, error) {
	start := models.FactoryVelocityPRHistoryStart(now)
	updateFrom := githubPRUpdateStart(sync, start)
	from := updateFrom
	if sync.PRSyncedAt == nil {
		from = now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -velocitySyncBackfillDays)
	}
	pages, err := readGitHubPRPages(ctx, client, repository, "all", from, sync)
	if err != nil {
		return nil, err
	}
	rows, err := velocityPRRows(sync, repository, pages.pulls, start, appSlug)
	if err != nil {
		return nil, err
	}
	snapshot := &githubPRSnapshot{host: client.Host().WebHostname(), rows: rows, syncedAt: now}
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
) (githubPullPages, error) {
	opts := &github.PullRequestListOptions{
		State: state, Sort: "updated", Direction: "desc",
		ListOptions: github.ListOptions{PerPage: velocitySyncPageSize, Page: 1},
	}
	var pages githubPullPages
	var resumed bool
	for range velocitySyncMaxPages {
		pulls, resp, err := client.ListPullRequests(ctx, repository, opts)
		if err != nil {
			return githubPullPages{}, fmt.Errorf("list repository pull requests: %w", err)
		}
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
		// A PR may move to the front when it changes. Read all updates
		// since the last sync, then overlap one page at the saved cursor.
		if !resumed && sync != nil && sync.PRSyncedAt != nil && sync.PRNextPage-1 > opts.Page &&
			oldest.Before(sync.PRSyncedAt.Add(-time.Hour)) {
			opts.Page = sync.PRNextPage - 1
			resumed = true
		}
	}
	return pages, nil
}

func velocityPRRows(
	sync *models.FactoryVelocitySync,
	repository string,
	pulls []*github.PullRequest,
	start time.Time,
	appSlug string,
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
		login := pull.GetUser().GetLogin()
		createdByApp := strings.EqualFold(login, "superplaneagent[bot]") ||
			(appSlug != "" && strings.EqualFold(login, appSlug+"[bot]"))
		row := models.FactoryVelocityPR{
			FactoryID:    sync.FactoryID,
			Repository:   repository,
			Number:       int64(pull.GetNumber()),
			OpenedAt:     pull.GetCreatedAt().Time,
			UpdatedAt:    pull.GetUpdatedAt().Time,
			CreatedByApp: createdByApp,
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
