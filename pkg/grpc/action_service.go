package grpc

import (
	"context"
	"slices"

	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/actions"
	configpb "github.com/superplanehq/superplane/pkg/protos/configuration"
	"github.com/superplanehq/superplane/pkg/registry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

type ActionService struct {
	registry *registry.Registry
}

func NewActionService(registry *registry.Registry) *ActionService {
	return &ActionService{registry: registry}
}

func (s *ActionService) ListActions(ctx context.Context, req *pb.ListActionsRequest) (*pb.ListActionsResponse, error) {
	available := s.registry.ListActions()
	showCursor := false
	if ref, _ := ctx.Value(authorization.OrganizationContextKey).(string); ref != "" {
		org, err := models.FindOrganizationByIDOrSlug(database.DB(ctx), ref)
		if err != nil {
			return nil, grpcerrors.Internal(err, "failed to load organization features")
		}
		showCursor = org.HasExperimentalFeature(features.FeatureCursorAgent)
	}
	if !showCursor {
		available = slices.DeleteFunc(available, func(action core.Action) bool { return action.Name() == models.CursorRunnerComponent })
	}
	return &pb.ListActionsResponse{
		Actions: actions.SerializeActions(available),
	}, nil
}

func (s *ActionService) DescribeAction(ctx context.Context, req *pb.DescribeActionRequest) (*pb.DescribeActionResponse, error) {
	action, err := s.registry.GetAction(req.Name)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "action %s not found", req.Name)
	}

	outputChannels := action.OutputChannels(nil)
	channels := make([]*pb.OutputChannel, len(outputChannels))
	for i, channel := range outputChannels {
		channels[i] = &pb.OutputChannel{
			Name: channel.Name,
		}
	}

	configFields := action.Configuration()
	configuration := make([]*configpb.Field, len(configFields))
	for i, field := range configFields {
		configuration[i] = actions.ConfigurationFieldToProto(field)
	}

	var exampleOutput *structpb.Struct
	if output := action.ExampleOutput(); output != nil {
		exampleOutput, _ = structpb.NewStruct(output)
	}

	return &pb.DescribeActionResponse{
		Action: &pb.Action{
			Name:           action.Name(),
			Label:          action.Label(),
			Description:    action.Description(),
			Icon:           action.Icon(),
			Color:          action.Color(),
			OutputChannels: channels,
			Configuration:  configuration,
			ExampleOutput:  exampleOutput,
		},
	}, nil
}
