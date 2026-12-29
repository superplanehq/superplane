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
	rows     []models.FactoryVelocityPR
	syncedAt time.Time
	nextPage int
}

type githubPullPages struct {
	pulls    []*github.PullRequest
	nextPage int
}

func (pages githubPullPages) covers(from time.Time) bool {
	return pages.nextPage == 0 || (len(pages.pulls) > 0 && pages.pulls[len(pages.pulls)-1].GetUpdatedAt().Time.Before(from))
}

// The all-state walk normally serves both reports. If open PRs crowd older
// merges out of its page budget, keep the legacy report's full closed walk.
func listGitHubVelocityPRs(
	ctx context.Context,
	client *common.Client,
	repository string,
	mergeFrom time.Time,
	sync *models.FactoryVelocitySync,
	now time.Time,
	appSlug string,
) (githubPullPages, *githubPRSnapshot, error) {
	if sync == nil {
		closed, err := listGitHubPullPages(ctx, client, repository, "closed", mergeFrom, 1)
		return closed, nil, err
	}
	start := models.FactoryVelocityPRHistoryStart(now)
	since := start
	if sync.PRSyncedAt != nil {
		// Include late updates and any interval missed while Metrics was off.
		if overlap := sync.PRSyncedAt.Add(-time.Hour); overlap.After(start) {
			since = overlap
		}
	}
	headFrom := since
	if mergeFrom.Before(headFrom) {
		headFrom = mergeFrom
	}
	head, err := listGitHubPullPages(ctx, client, repository, "all", headFrom, 1)
	if err != nil {
		return githubPullPages{}, nil, err
	}

	snapshot := &githubPRSnapshot{syncedAt: now}
	pulls := head.pulls
	if sync.PRNextPage > 0 && !head.covers(start) {
		// Updates move PRs toward page one. Only jump to the saved cursor
		// after seeing every update since the last scan. Otherwise continue
		// directly from the head so no unseen gap is marked complete.
		page := head.nextPage
		if head.covers(since) {
			page = max(page, sync.PRNextPage-1)
		}
		tail, err := listGitHubPullPages(ctx, client, repository, "all", start, page)
		if err != nil {
			return githubPullPages{}, nil, err
		}
		pulls = append(pulls, tail.pulls...)
		if !tail.covers(start) {
			snapshot.nextPage = tail.nextPage
		}
	} else if !head.covers(since) {
		snapshot.nextPage = head.nextPage
	}
	snapshot.rows, err = velocityPRRows(sync, repository, pulls, start, appSlug)
	if err != nil {
		return githubPullPages{}, nil, err
	}
	if !head.covers(mergeFrom) {
		closed, err := listGitHubPullPages(ctx, client, repository, "closed", mergeFrom, 1)
		return closed, snapshot, err
	}
	return head, snapshot, nil
}

func listGitHubPullPages(
	ctx context.Context,
	client *common.Client,
	repository, state string,
	from time.Time,
	page int,
) (githubPullPages, error) {
	opts := &github.PullRequestListOptions{
		State:       state,
		Sort:        "updated",
		Direction:   "desc",
		ListOptions: github.ListOptions{PerPage: velocitySyncPageSize, Page: page},
	}
	var pages githubPullPages
	for range velocitySyncMaxPages {
		pulls, resp, err := client.ListPullRequests(ctx, repository, opts)
		if err != nil {
			return githubPullPages{}, fmt.Errorf("list repository pull requests: %w", err)
		}
		pages.pulls = append(pages.pulls, pulls...)
		pages.nextPage = resp.NextPage
		if pages.nextPage != 0 && (len(pulls) == 0 || pulls[len(pulls)-1].GetUpdatedAt().Time.IsZero()) {
			return githubPullPages{}, fmt.Errorf("missing GitHub pull request timestamp on page %d", opts.Page)
		}
		if pages.covers(from) {
			break
		}
		if pages.nextPage <= opts.Page {
			return githubPullPages{}, fmt.Errorf("GitHub pull request pagination did not advance past page %d", opts.Page)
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
