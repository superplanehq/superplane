package factories

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func ListWorkOrderArtifacts(
	ctx context.Context,
	organizationID string,
	req *pb.ListWorkOrderArtifactsRequest,
	canReadAgentContent bool,
) (*pb.ListWorkOrderArtifactsResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work order artifacts")
	}

	db := database.DB(ctx)
	factoryModel, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work order artifacts")
	}

	order, err := findWorkOrder(db, factoryModel, req.GetOrderId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work order artifacts")
	}

	artifacts, err := order.ListArtifacts(db)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work order artifacts")
	}

	result := make([]*pb.WorkOrderArtifact, 0, len(artifacts))
	for i := range artifacts {
		artifact := &artifacts[i]
		serialized, err := serializeArtifactData(artifact, artifact.ReadableDataForAgentContentAccess(canReadAgentContent))
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to list work order artifacts")
		}
		if !canReadAgentContent && artifact.CreatedByID == nil {
			serialized.Key = ""
		}
		result = append(result, serialized)
	}
	return &pb.ListWorkOrderArtifactsResponse{Artifacts: result}, nil
}

func serializeArtifact(artifact *models.FactoryWorkOrderArtifact) (*pb.WorkOrderArtifact, error) {
	return serializeArtifactData(artifact, artifact.ReadableData())
}

func serializeArtifactData(artifact *models.FactoryWorkOrderArtifact, readableData []byte) (*pb.WorkOrderArtifact, error) {
	data, err := decodeArtifactStruct(readableData)
	if err != nil {
		return nil, err
	}

	return &pb.WorkOrderArtifact{
		Id:        artifact.ID.String(),
		Type:      artifactTypeToProto(artifact.Type),
		Data:      data,
		CreatedBy: serializeArtifactCreator(artifact),
		CreatedAt: timestamppb.New(artifact.CreatedAt),
		Key:       artifactDisplayKey(artifact),
	}, nil
}

// Runner keys are stored as "<order id>:<key>" so they stay unique per task.
func artifactDisplayKey(artifact *models.FactoryWorkOrderArtifact) string {
	if artifact.Key == nil {
		return ""
	}
	return strings.TrimPrefix(*artifact.Key, artifact.WorkOrderID.String()+":")
}

func serializeArtifactCreator(artifact *models.FactoryWorkOrderArtifact) *pb.UserRef {
	if artifact.CreatedByID == nil {
		return nil
	}

	return &pb.UserRef{
		Id:           artifact.CreatedByID.String(),
		Name:         loadedMemberName(artifact.CreatedBy),
		Deleted:      loadedMemberDeleted(artifact.CreatedBy),
		FormerMember: loadedMemberFormer(artifact.CreatedBy),
	}
}

func artifactTypeToProto(t string) pb.WorkOrderArtifact_Type {
	switch t {
	case models.FactoryWorkOrderArtifactTypeMarkdown:
		return pb.WorkOrderArtifact_TYPE_MARKDOWN
	case models.FactoryWorkOrderArtifactTypeBranch:
		return pb.WorkOrderArtifact_TYPE_BRANCH
	case models.FactoryWorkOrderArtifactTypeLink:
		return pb.WorkOrderArtifact_TYPE_LINK
	case models.FactoryWorkOrderArtifactTypeFile:
		return pb.WorkOrderArtifact_TYPE_FILE
	default:
		return pb.WorkOrderArtifact_TYPE_UNSPECIFIED
	}
}

func artifactTypeFromProto(t pb.WorkOrderArtifact_Type) (string, bool) {
	switch t {
	case pb.WorkOrderArtifact_TYPE_MARKDOWN:
		return models.FactoryWorkOrderArtifactTypeMarkdown, true
	case pb.WorkOrderArtifact_TYPE_BRANCH:
		return models.FactoryWorkOrderArtifactTypeBranch, true
	case pb.WorkOrderArtifact_TYPE_LINK:
		return models.FactoryWorkOrderArtifactTypeLink, true
	case pb.WorkOrderArtifact_TYPE_FILE:
		return models.FactoryWorkOrderArtifactTypeFile, true
	}
	return "", false
}

func decodeArtifactStruct(raw []byte) (*structpb.Struct, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}

	if len(data) == 0 {
		return nil, nil
	}

	return structpb.NewStruct(data)
}
