package canvases

import (
	"context"
	"maps"

	log "github.com/sirupsen/logrus"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"gorm.io/gorm"
)

func loadCanvasCreator(ctx context.Context, db *gorm.DB, canvas *models.Canvas) (user *models.User, err error) {
	ctx, done := telemetry.Span(ctx, "canvases.load_creator")
	defer done(&err)

	return models.FindMaybeDeletedUserByIDInTransaction(db.WithContext(ctx), canvas.OrganizationID.String(), canvas.CreatedBy.String())
}

func DescribeCanvas(ctx context.Context, db *gorm.DB, canvas *models.Canvas, reg *registry.Registry) (*pb.DescribeCanvasResponse, error) {
	var err error
	var user *models.User
	if canvas.CreatedBy != nil {
		user, err = loadCanvasCreator(ctx, db, canvas)
		if err != nil {
			return nil, err
		}
	}

	liveVersion, err := loadLiveCanvasVersion(ctx, db, canvas)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to load canvas spec")
	}
	if err := loadIncidentSigningSecretStatus(db, canvas, liveVersion); err != nil {
		return nil, grpcerrors.Internal(err, "failed to load signing secret status")
	}

	canvasStatus, err := loadCanvasStatus(ctx, db, canvas.ID, reg)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to load canvas status")
	}

	proto, err := serializeCanvas(ctx, reg, canvas, liveVersion, user, canvasStatus)
	if err != nil {
		log.Errorf("failed to serialize canvas %s: %v", canvas.ID.String(), err)
		return nil, grpcerrors.Internal(err, "failed to serialize workflow")
	}

	return &pb.DescribeCanvasResponse{
		Canvas: proto,
	}, nil
}

func loadIncidentSigningSecretStatus(db *gorm.DB, canvas *models.Canvas, version *models.CanvasVersion) error {
	const statusField = "signingSecretConfigured"
	var ids []string
	for _, node := range version.Nodes {
		if node.Type == models.NodeTypeTrigger && node.ComponentName() == "incident.onIncident" {
			ids = append(ids, node.ID)
		}
	}
	nodes, err := models.FindCanvasNodesByIDs(db, canvas.ID, ids)
	if err != nil {
		return err
	}
	configured := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		if status, ok := node.Metadata.Data()[statusField].(bool); ok && node.ComponentName() == "incident.onIncident" {
			configured[node.NodeID] = status
		}
	}
	for i := range version.Nodes {
		node := &version.Nodes[i]
		if status, ok := configured[node.ID]; ok {
			node.Metadata = maps.Clone(node.Metadata)
			if node.Metadata == nil {
				node.Metadata = map[string]any{}
			}
			node.Metadata[statusField] = status
		}
	}
	return nil
}
