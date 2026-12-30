package canvases

import (
	"context"
	"fmt"
	"maps"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/configuration/canvasconfig"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

func serializePreparedCanvas(
	tx *gorm.DB,
	reg *registry.Registry,
	canvas *models.Canvas,
	liveVersion *models.CanvasVersion,
	user *models.User,
	status *pb.Canvas_Status,
) (*pb.Canvas, error) {
	prepared := liveVersion
	if canvas != nil && liveVersion != nil {
		clone := *liveVersion
		clone.Nodes = prepareCanvasNodesForResponse(tx, reg, canvas, liveVersion)
		prepared = &clone
	}

	var createdBy *pb.UserRef
	if user != nil {
		createdBy = &pb.UserRef{Id: user.ID.String(), Name: user.Name}
	}

	liveVersionID := ""
	if canvas.LiveVersionID != nil {
		liveVersionID = canvas.LiveVersionID.String()
	}

	factoryID := ""
	if canvas.FactoryID != nil {
		factoryID = canvas.FactoryID.String()
	}

	return &pb.Canvas{
		Metadata: &pb.Canvas_Metadata{
			Id:             canvas.ID.String(),
			OrganizationId: canvas.OrganizationID.String(),
			Name:           canvas.Name,
			Description:    canvas.Description,
			CreatedAt:      timestamppb.New(*canvas.CreatedAt),
			UpdatedAt:      timestamppb.New(*canvas.UpdatedAt),
			CreatedBy:      createdBy,
			LiveVersionId:  liveVersionID,
			FactoryId:      factoryID,
		},
		Spec: &pb.Canvas_Spec{
			Nodes: actions.NodesToProto(prepared.Nodes),
			Edges: actions.EdgesToProto(prepared.Edges),
		},
		Status: status,
	}, nil
}

func serializeCanvas(
	ctx context.Context,
	reg *registry.Registry,
	canvas *models.Canvas,
	liveVersion *models.CanvasVersion,
	user *models.User,
	status *pb.Canvas_Status,
) (proto *pb.Canvas, err error) {
	ctx, done := telemetry.Span(ctx, "canvases.serialize")
	defer done(&err)

	return serializePreparedCanvas(database.DB(ctx), reg, canvas, liveVersion, user, status)
}

func prepareCanvasNodesForResponse(tx *gorm.DB, reg *registry.Registry, canvas *models.Canvas, version *models.CanvasVersion) []models.Node {
	nodes := version.Nodes
	prepared := make([]models.Node, len(nodes))
	copy(prepared, nodes)
	for i := range prepared {
		if prepared[i].Configuration != nil {
			prepared[i].Configuration = maps.Clone(prepared[i].Configuration)
		}
		if prepared[i].Ref.Component != nil {
			component := *prepared[i].Ref.Component
			prepared[i].Ref.Component = &component
		}
	}
	models.RewriteHostedProviderRunnerNodes(prepared)
	if tx != nil && canvas != nil {
		_ = models.AnnotateSuperPlaneRunnerNodes(tx, canvas.OrganizationID, canvas.FactoryID, prepared)
	}
	scope := canvasconfig.Scope{CanvasID: version.WorkflowID, VersionID: version.ID}
	for i, node := range prepared {
		prepared[i] = canvasconfig.ProtectNode(reg, scope, node)
	}
	return prepared
}

func SerializeCanvasRunRef(run models.CanvasRun) *pb.CanvasRunRef {
	ref := &pb.CanvasRunRef{
		Id:       run.ID.String(),
		CanvasId: run.WorkflowID.String(),
		State:    RunStateToProto(run.State),
		Result:   RunResultToProto(run.Result),
		Errors:   run.ErrorMessages(),
	}
	if run.CreatedAt != nil {
		ref.CreatedAt = timestamppb.New(*run.CreatedAt)
	}
	if run.UpdatedAt != nil {
		ref.UpdatedAt = timestamppb.New(*run.UpdatedAt)
	}
	if run.FinishedAt != nil {
		ref.FinishedAt = timestamppb.New(*run.FinishedAt)
	}
	return ref
}

func SerializeCanvasRunRefs(runs []models.CanvasRun) []*pb.CanvasRunRef {
	refs := make([]*pb.CanvasRunRef, 0, len(runs))
	for _, run := range runs {
		refs = append(refs, SerializeCanvasRunRef(run))
	}
	return refs
}

func parentRunCacheKey(workflowID, runID uuid.UUID) string {
	return fmt.Sprintf("%s:%s", workflowID, runID)
}

func groupChildRunsByParentExecutionID(runs []models.CanvasRun) map[string][]models.CanvasRun {
	grouped := make(map[string][]models.CanvasRun)
	for _, run := range runs {
		if run.ParentExecutionID == nil {
			continue
		}

		key := run.ParentExecutionID.String()
		grouped[key] = append(grouped[key], run)
	}

	return grouped
}

func indexParentRunsByChildID(runs []models.CanvasRun, parents []models.CanvasRun) map[string]models.CanvasRun {
	parentByKey := make(map[string]models.CanvasRun, len(parents))
	for _, parent := range parents {
		parentByKey[parentRunCacheKey(parent.WorkflowID, parent.ID)] = parent
	}

	indexed := make(map[string]models.CanvasRun)
	for _, run := range runs {
		if run.ParentRunID == nil || run.ParentWorkflowID == nil {
			continue
		}

		key := parentRunCacheKey(*run.ParentWorkflowID, *run.ParentRunID)
		parent, ok := parentByKey[key]
		if !ok {
			continue
		}

		indexed[run.ID.String()] = parent
	}

	return indexed
}
