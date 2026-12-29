package factories

import (
	"context"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

// SyncFactoryVelocity asks the velocity sync worker to read a workspace now and
// returns before the read finishes.
//
// Velocity reads stored merges rather than calling GitHub while rendering, which
// is what keeps the page fast and its data durable. The cost is that a merge is
// only visible once a sync collected it, so a user who just merged something
// needs a way to ask for a fresh read.
//
// The work is handed to the worker over the message broker instead of running
// here. The API process does not run the sync worker in production, and a read
// of sixty days of history must not depend on the request that started it.
func SyncFactoryVelocity(
	ctx context.Context,
	organizationID string,
	req *pb.SyncFactoryVelocityRequest,
) (*pb.SyncFactoryVelocityResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to sync factory velocity")
	}

	factory, err := findFactory(database.DB(ctx), orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to sync factory velocity")
	}
	factoryID := factory.ID

	// A workspace with no repository has nothing to read, and the UI explains
	// that instead of showing progress that never finishes.
	if !factoryHasVelocityRepository(factory) {
		return &pb.SyncFactoryVelocityResponse{Started: false}, nil
	}

	publish := messages.PublishFactoryVelocitySyncRequested
	if req.GetInitialOnly() {
		publish = messages.PublishInitialFactoryVelocitySync
	}
	if err := publish(factoryID.String()); err != nil {
		return nil, factoryErrorToStatus(err, "failed to sync factory velocity")
	}

	return &pb.SyncFactoryVelocityResponse{Started: true}, nil
}

func factoryHasVelocityRepository(factory *models.Factory) bool {
	config := factory.OnboardingConfigValue()
	return config.VCSIntegrationID != "" && config.AppRepository != ""
}

func velocityPrimaryRepository(factory *models.Factory) string {
	if factory == nil || !factoryHasVelocityRepository(factory) {
		return ""
	}
	config := factory.OnboardingConfigValue()
	if config.EffectiveVCSProvider() != models.ProviderGitHub {
		return ""
	}
	return config.VCSIntegrationID + "/" + models.CanonicalContextRepo(config.AppRepository)
}

func velocityContextRepository(factory *models.Factory, resource *models.FactoryAgentResource) string {
	if resource.Kind != models.FactoryAgentResourceKindContextRepo || !resource.Enabled {
		return ""
	}
	config := resource.Config.Data().NormalizedContextRepo()
	if config.VCSProvider != models.ProviderGitHub || !config.ContextRepoWritable() {
		return ""
	}
	primary := velocityPrimaryRepository(factory)
	repository := models.CanonicalContextRepo(config.Repository)
	if primary == "" || models.CanonicalContextRepo(factory.OnboardingConfigValue().AppRepository) == repository {
		return ""
	}
	return repository
}

// Call after the repository change commits. The scheduled worker also discovers
// new repositories, so a failed notification must not fail the connection.
func requestInitialVelocitySync(ctx context.Context, factory *models.Factory, previous, current string) {
	if current == "" || previous == current {
		return
	}
	enabled, err := models.OrganizationHasExperimentalFeatures(database.DB(ctx), factory.OrganizationID, features.FeatureFactoryMetrics)
	if err == nil && enabled {
		err = messages.PublishInitialFactoryVelocitySync(factory.ID.String())
	}
	if err != nil {
		log.WithError(err).Warnf("factory %s: could not request initial Velocity sync", factory.ID)
	}
}
