package grpc

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/components/runner/claude"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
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
	catalog := s.registry.ListActions()
	result := make([]*pb.Action, 0, len(catalog))
	for _, action := range catalog {
		example, _ := structpb.NewStruct(action.ExampleOutput())
		item, err := catalogAction(ctx, action, example)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return &pb.ListActionsResponse{Actions: result}, nil
}

func (s *ActionService) DescribeAction(ctx context.Context, req *pb.DescribeActionRequest) (*pb.DescribeActionResponse, error) {
	action, err := s.registry.GetAction(req.Name)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "action %s not found", req.Name)
	}

	var example *structpb.Struct
	if output := action.ExampleOutput(); output != nil {
		example, _ = structpb.NewStruct(output)
	}
	item, err := catalogAction(ctx, action, example)
	if err != nil {
		return nil, err
	}
	return &pb.DescribeActionResponse{Action: item}, nil
}

func catalogAction(ctx context.Context, action core.Action, example *structpb.Struct) (*pb.Action, error) {
	fields, err := catalogActionFields(ctx, action)
	if err != nil {
		return nil, err
	}
	outputChannels := action.OutputChannels(nil)
	channels := make([]*pb.OutputChannel, len(outputChannels))
	for i, channel := range outputChannels {
		channels[i] = &pb.OutputChannel{
			Name: channel.Name,
		}
	}

	configuration := make([]*configpb.Field, len(fields))
	for i, field := range fields {
		configuration[i] = actions.ConfigurationFieldToProto(field)
	}

	return &pb.Action{
		Name:           action.Name(),
		Label:          action.Label(),
		Description:    action.Description(),
		Icon:           action.Icon(),
		Color:          action.Color(),
		OutputChannels: channels,
		Configuration:  configuration,
		ExampleOutput:  example,
	}, nil
}

func catalogActionFields(ctx context.Context, action core.Action) ([]configuration.Field, error) {
	if action.Name() != claude.ComponentName && action.Name() != factory.ComponentName {
		return action.Configuration(), nil
	}
	org, scoped := authentication.GetOrganizationIdFromMetadata(ctx)
	var orgID uuid.UUID
	if scoped {
		var err error
		orgID, err = uuid.Parse(org)
		if err != nil {
			return nil, grpcerrors.InvalidArgument(err, "invalid organization ID")
		}
	}
	if action.Name() == claude.ComponentName {
		return claude.ConfigurationWithSubscription(scoped), nil
	}

	fields := action.Configuration()
	if scoped {
		enabled, err := models.HasExperimentalFeature(orgID, features.FeatureFactoryTaskLabels)
		if err != nil {
			return nil, grpcerrors.Internal(err, "failed to check task labels")
		}
		if enabled {
			return fields, nil
		}
	}

	return slices.DeleteFunc(fields, func(field configuration.Field) bool { return field.Name == "labels" }), nil
}
