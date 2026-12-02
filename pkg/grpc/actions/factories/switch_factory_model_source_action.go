package factories

import (
	"context"
	"strings"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/me"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/registry"
)

func SwitchFactoryModelSource(
	ctx context.Context,
	reg *registry.Registry,
	organizationID string,
	req *pb.SwitchFactoryModelSourceRequest,
) (*pb.SwitchFactoryModelSourceResponse, error) {
	if req == nil {
		return nil, grpcerrors.InvalidArgument(nil, "request is required")
	}
	if strings.TrimSpace(req.GetSource()) == modelSourceCursor && !me.CursorLoginAvailable() {
		return nil, grpcerrors.FailedPrecondition(nil, "Cursor requires the local Docker SDK.")
	}

	changed, integrationID, err := SwitchFactoryModelSourceInTransaction(
		ctx,
		reg,
		organizationID,
		req.GetId(),
		req.GetSource(),
		req.GetApiKey(),
		req.GetBaseUrl(),
		req.GetApiType(),
		req.GetDefaultOwnerId(),
	)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to switch model source")
	}

	for _, canvasID := range changed {
		publishCanvasUpdated(canvasID, organizationID)
	}

	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to switch model source")
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to switch model source")
	}
	if err := messages.PublishFactoryWorkOrderUpdated(factory.ID.String(), "", "model_policy"); err != nil {
		log.WithError(err).Warn("Failed to publish workspace model source change")
	}

	serialized := serializeFactory(factory)
	serialized.ConfigurationSource, err = loadFactoryConfigurationSourceSummary(db, factory, false)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to switch model source")
	}

	return &pb.SwitchFactoryModelSourceResponse{
		Factory:       serialized,
		IntegrationId: integrationID,
	}, nil
}

func publishCanvasUpdated(canvasID uuid.UUID, organizationID string) {
	if err := messages.NewCanvasUpdatedMessage(canvasID.String(), organizationID).PublishUpdated(); err != nil {
		return
	}
}
