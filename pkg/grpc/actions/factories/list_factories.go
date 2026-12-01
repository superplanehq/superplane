package factories

import (
	"context"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

func ListFactories(ctx context.Context, organizationID string) (*pb.ListFactoriesResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list factories")
	}

	db := database.DB(ctx)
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
	return &pb.ListFactoriesResponse{Factories: serialized}, nil
}

func groupFactoryLinesByFactoryID(lines []models.FactoryLine) map[uuid.UUID][]models.FactoryLine {
	grouped := make(map[uuid.UUID][]models.FactoryLine)
	for i := range lines {
		factoryID := lines[i].FactoryID
		grouped[factoryID] = append(grouped[factoryID], lines[i])
	}
	return grouped
}
