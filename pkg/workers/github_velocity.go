package workers

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/factories/vcs"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
)

// githubVelocity lists merged pull requests through the factory Git host seam.
// Metrics has its own cursor and uses the remaining PR request budget.
type githubVelocity struct {
	vcs.Unsupported
	organizationID uuid.UUID
	integration    core.IntegrationContext
	http           core.HTTPContext
	now            time.Time
	sync           *models.FactoryVelocitySync
	coverage       velocityReadCoverage
}

func (g *githubVelocity) ListMergedPullRequests(
	ctx context.Context,
	repository string,
	from, to time.Time,
) ([]vcs.MergedPullRequest, error) {
	client, err := common.NewClient(g.integration, g.http)
	if err != nil {
		return nil, fmt.Errorf("build GitHub client: %w", err)
	}
	agentCommits, err := listAgentCommits(ctx, client, repository, from, to)
	if err != nil {
		return nil, err
	}
	// Read closed PRs first so open PR updates cannot displace People
	// merges from a scheduled refresh or a manual rebuild.
	pages, err := readGitHubPRPages(ctx, client, repository, "closed", from, nil, velocitySyncMaxPages)
	if err != nil {
		return nil, err
	}
	g.coverage = completeVelocityRead()
	if !pages.oldestUpdate.Before(from) {
		// The last timestamp can straddle two pages.
		g.coverage = velocityReadCoverage{ContinueBefore: pages.oldestUpdate.Add(time.Second)}
	}
	g.coverage.githubPRs = g.readPRActivity(ctx, client, repository, velocitySyncMaxPages-pages.requests)
	var rows []vcs.MergedPullRequest
	seen := make(map[int64]bool)
	for _, pull := range pages.pulls {
		merge, ok := toRepositoryMerge(pull, repository, agentCommits, from, to)
		if !ok || seen[merge.number] {
			continue
		}
		seen[merge.number] = true
		rows = append(rows, vcs.MergedPullRequest{
			Repository:      merge.repository,
			Number:          merge.number,
			Source:          merge.source,
			AuthorLogin:     merge.authorLogin,
			AuthorName:      merge.authorName,
			AuthorAvatarURL: merge.authorAvatarURL,
			MergedAt:        merge.mergedAt,
		})
	}
	return rows, nil
}

func (g *githubVelocity) readPRActivity(ctx context.Context, client *common.Client, repository string, budget int) *githubPRSnapshot {
	sync := g.sync
	if sync == nil || budget == 0 {
		return nil
	}
	host := client.Host().WebHostname()
	if sync.PRHost == host && sync.PRNextPage == 0 && sync.PRSyncedAt != nil &&
		g.now.Before(sync.PRSyncedAt.Add(models.FactoryVelocityPRRefreshInterval)) {
		return nil
	}
	enabled, err := models.OrganizationHasExperimentalFeatures(database.DB(ctx), g.organizationID, features.FeatureFactoryMetrics)
	if err != nil {
		log.WithError(err).Warnf("Could not check Metrics access for workspace %s", sync.FactoryID)
		return nil
	}
	if !enabled {
		return nil
	}
	if sync.PRHost != host {
		// The original host stays on the claim until the new snapshot commits.
		sync = &models.FactoryVelocitySync{FactoryID: sync.FactoryID, ScopeRepository: sync.ScopeRepository}
	}
	snapshot, err := listGitHubVelocityPRs(ctx, client, repository, sync, g.now, budget)
	if err != nil {
		return &githubPRSnapshot{host: host, readErr: err}
	}
	return snapshot
}
