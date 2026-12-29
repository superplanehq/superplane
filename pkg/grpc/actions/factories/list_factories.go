package factories

import (
	"context"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

func ListFactories(ctx context.Context, organizationID string) (*pb.ListFactoriesResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list factories")
	}

	db := database.DB(ctx)
	organization, err := models.FindOrganizationByIDInTransaction(db.Select("slug"), orgID.String())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list factories")
	}
	factories, err := models.ListFactories(db, orgID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list factories")
	}

	factoryIDs := make([]uuid.UUID, len(factories))
	for i := range factories {
		factoryIDs[i] = factories[i].ID
	}

	lines, err := models.ListFactoryLinesByFactoryIDs(db, orgID, factoryIDs)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list factories")
	}

	sources, err := models.ListFactoryConfigurationSources(db, orgID, factoryIDs)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to list configuration sources.")
	}
	attempts, err := loadFactoryConfigurationSourceAttempts(db, orgID, sources)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to list configuration attempts.")
	}
	hooks, err := models.ListFactoryConfigurationSyncWebhooks(db, sources)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to list configuration webhooks.")
	}
	serialized := serializeFactories(factories, groupFactoryLinesByFactoryID(lines))
	workspaceConnections := make(map[*pb.Factory]uuid.UUID)
	repositoryHosts := make(map[uuid.UUID]string)
	for _, factory := range serialized {
		if factory.Onboarding.GetAppRepository() == "" {
			continue
		}
		integrationID, err := uuid.Parse(factory.Onboarding.GetVcsIntegrationId())
		if err == nil {
			workspaceConnections[factory] = integrationID
			repositoryHosts[integrationID] = ""
		}
	}
	if len(repositoryHosts) > 0 {
		query := db.Select("id", "app_name", "configuration", "properties").Where("id IN ?", slices.Collect(maps.Keys(repositoryHosts)))
		connections, err := models.ListIntegrations(query, orgID)
		if err != nil {
			return nil, factoryErrorToStatus(err, "Failed to list VCS connections.")
		}
		for i := range connections {
			repositoryHosts[connections[i].ID] = workspaceRepositoryHost(&connections[i])
		}
		for factory, integrationID := range workspaceConnections {
			factory.Onboarding.RepositoryHost = repositoryHosts[integrationID]
		}
	}
	byID := make(map[string]*pb.Factory, len(serialized))
	for _, factory := range serialized {
		byID[factory.Id] = factory
	}
	for i := range sources {
		state, err := serializeFactoryConfigurationSourceWithAttempts(&sources[i], attempts, hooks[sources[i].FactoryID], false)
		if err != nil {
			return nil, factoryErrorToStatus(err, "Failed to list configuration sources.")
		}
		if factory := byID[sources[i].FactoryID.String()]; factory != nil {
			factory.ConfigurationSource = state
		}
	}
	return &pb.ListFactoriesResponse{
		Factories: serialized, OrganizationId: orgID.String(), OrganizationSlug: organization.Slug,
	}, nil
}

func workspaceRepositoryHost(connection *models.Integration) string {
	if connection == nil {
		return ""
	}
	switch connection.AppName {
	case models.ProviderBitbucket:
		return workspaceconfig.BitbucketRepositoryHost
	case models.ProviderGitHub:
		if host, err := githubcommon.ConfirmedHostFromModel(connection); err == nil {
			return host.WebHostname()
		}
	}
	return ""
}

func groupFactoryLinesByFactoryID(lines []models.FactoryLine) map[uuid.UUID][]models.FactoryLine {
	grouped := make(map[uuid.UUID][]models.FactoryLine)
	for i := range lines {
		factoryID := lines[i].FactoryID
		grouped[factoryID] = append(grouped[factoryID], lines[i])
	}
	return grouped
}
