package workers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/factories/vcs"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
)

// githubVelocity lists merged pull requests through the factory Git host seam.
// The same read collects PR lifecycle data when workspace Metrics is enabled.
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
	enabled, err := models.OrganizationHasExperimentalFeatures(database.DB(ctx), g.organizationID, features.FeatureFactoryMetrics)
	if err != nil {
		return nil, err
	}
	var sync *models.FactoryVelocitySync
	var appSlug string
	if enabled && g.sync != nil {
		sync = g.sync
		// A new host can use the same owner, repository and PR numbers.
		// Discard the old cursor before the first read on that host.
		host := client.Host().WebHostname()
		if sync.PRHost != host {
			sync.PRHost = host
			sync.PRSyncedAt, sync.PRNextPage, sync.PRResumeFrom = nil, 0, nil
		}
		appSlug = velocityAppSlug(ctx, g.integration)
	}
	agentCommits, err := listAgentCommits(ctx, client, repository, from, to)
	if err != nil {
		return nil, err
	}
	pages, snapshot, err := listGitHubVelocityPRs(ctx, client, repository, from, sync, g.now, appSlug)
	if err != nil {
		return nil, err
	}
	g.coverage = pages.coverage(from)
	g.coverage.githubPRs = snapshot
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

func velocityAppSlug(ctx context.Context, integration core.IntegrationContext) string {
	if !integration.LegacySetup() {
		slug, _ := integration.Properties().GetString(common.PropertyAppSlug)
		return strings.TrimSpace(slug)
	}
	var metadata common.Metadata
	if err := mapstructure.Decode(integration.GetMetadata(), &metadata); err != nil {
		return ""
	}
	if slug := strings.TrimSpace(metadata.GitHubApp.Slug); slug != "" || !metadata.HostedApp {
		return slug
	}
	// Hosted connections can omit the slug. Use the same app as common.NewClient.
	app, _ := common.ResolveHostedApp(ctx)
	return strings.TrimSpace(app.Slug)
}
