package organizations

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/registry"
)

func ListSelectableLLMModels(
	ctx context.Context,
	reg *registry.Registry,
	orgID string,
	req *pb.ListSelectableLLMModelsRequest,
) (*pb.ListSelectableLLMModelsResponse, error) {
	tx := database.DB(ctx)
	organization, err := models.FindOrganizationByIDOrSlug(tx, orgID)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "invalid organization id")
	}
	factoryID, err := parseOptionalFactoryID(req.GetFactoryId())
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "invalid factory id")
	}
	if factoryID != nil {
		if _, err := models.FindFactory(tx, organization.ID, *factoryID); err != nil {
			if errors.Is(err, models.ErrFactoryNotFound) {
				return nil, grpcerrors.NotFound(err, "factory not found")
			}
			return nil, grpcerrors.Internal(err, "failed to list selectable models")
		}
	}

	if factoryID != nil {
		f, err := models.FindFactory(tx, organization.ID, *factoryID)
		if err != nil {
			return nil, grpcerrors.Internal(err, "failed to load workspace")
		}
		if subscription := f.SubscriptionProvider(); subscription != "" {
			providerID, providerName, sourceName := models.UsageProviderOpenAI, "OpenAI", "ChatGPT subscription"
			if subscription == models.SubscriptionProviderClaude {
				if err := models.CheckClaudeSubscriptionAccess(tx, organization.ID); err != nil {
					if errors.Is(err, models.ErrClaudeCodeBYOSDisabled) {
						return nil, grpcerrors.PermissionDenied(err, err.Error())
					}
					return nil, grpcerrors.Internal(err, "failed to load Claude subscription access")
				}
				providerID, providerName, sourceName = models.UsageProviderAnthropic, "Anthropic", "Claude subscription"
			}
			rawCaller, _ := authentication.GetUserIdFromMetadata(ctx)
			callerID, err := uuid.Parse(rawCaller)
			if err != nil {
				return nil, grpcerrors.Unauthenticated(err, "Sign in to view subscription models")
			}
			ownerID, err := f.ResolveSubscriptionCatalogOwner(tx, callerID, req.GetOrderId())
			if err != nil {
				return nil, grpcerrors.InvalidArgument(err, err.Error())
			}
			ids, err := models.FactorySubscriptionModels(tx, subscription, organization.ID, f.ID, ownerID)
			if err != nil {
				return nil, grpcerrors.Internal(err, "failed to load subscription models")
			}
			out := &pb.ListSelectableLLMModelsResponse{}
			for _, id := range ids {
				portableID, err := models.PortableAutomationModelID(id, providerID)
				if err != nil {
					return nil, grpcerrors.Internal(err, "failed to identify subscription model")
				}
				out.Models = append(out.Models, &pb.SelectableLLMModel{
					Source:   &pb.SelectableLLMNamedID{Id: "subscription", Name: sourceName},
					Provider: &pb.SelectableLLMNamedID{Id: providerID, Name: providerName},
					Model:    &pb.SelectableLLMNamedID{Id: id, Name: id}, Key: id, Label: id,
					PortableId: portableID,
				})
			}
			return out, nil
		}
	}

	byokAllowed, err := models.OrganizationBYOKAccess(tx, organization.ID, "")
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to load model access")
	}
	if reg != nil && byokAllowed {
		enableAllConnectedBYOKModelsByDefault(tx, reg, organization.ID)
	}

	listed, err := models.ListSelectableLLMModels(tx, organization.ID, factoryID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to list selectable models")
	}
	serialized, err := serializeSelectableLLMModels(listed)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to identify selectable models")
	}
	return &pb.ListSelectableLLMModelsResponse{Models: serialized}, nil
}

func serializeSelectableLLMModels(listed []models.SelectableLLMModel) ([]*pb.SelectableLLMModel, error) {
	out := make([]*pb.SelectableLLMModel, 0, len(listed))
	for _, model := range listed {
		portableID, err := models.PortableAutomationModelID(model.Model.ID, model.Provider.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, &pb.SelectableLLMModel{
			Source:     &pb.SelectableLLMNamedID{Id: model.Source.ID, Name: model.Source.Name},
			Provider:   &pb.SelectableLLMNamedID{Id: model.Provider.ID, Name: model.Provider.Name},
			Model:      &pb.SelectableLLMNamedID{Id: model.Model.ID, Name: model.Model.Name},
			Key:        model.Key,
			Label:      model.Label,
			PortableId: portableID,
		})
	}
	return out, nil
}
