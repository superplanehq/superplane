package organizations

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"

	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/registry"
	"gorm.io/gorm"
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
	if req.GetProvider() != "" || req.GetFundingSource() != "" {
		if !strings.EqualFold(strings.TrimSpace(req.GetProvider()), models.UsageProviderCursor) ||
			!strings.EqualFold(strings.TrimSpace(req.GetFundingSource()), models.UsageFundingSourceSubscription) {
			return nil, grpcerrors.InvalidArgument(nil, "Select Cursor and subscription to preview Cursor models.")
		}
		return listSelectableCursorModels(ctx, tx, organization.ID, factoryID, req.GetOrderId())
	}

	if factoryID != nil {
		f, err := models.FindFactory(tx, organization.ID, *factoryID)
		if err != nil {
			return nil, selectableModelReadError(err)
		}
		if f.OnboardingConfigValue().CodexSubscription {
			rawCaller, _ := authentication.GetUserIdFromMetadata(ctx)
			callerID, err := uuid.Parse(rawCaller)
			if err != nil {
				return nil, grpcerrors.Unauthenticated(err, "Sign in to view subscription models")
			}
			ownerID, err := f.ResolveSubscriptionCatalogOwner(tx, callerID, req.GetOrderId())
			if err != nil {
				return nil, grpcerrors.InvalidArgument(err, err.Error())
			}
			ids, err := models.FactoryCodexSubscriptionModels(tx, organization.ID, f.ID, ownerID)
			if err != nil {
				return nil, grpcerrors.Internal(err, "failed to load subscription models")
			}
			out := &pb.ListSelectableLLMModelsResponse{}
			for _, id := range ids {
				portableID, err := models.PortableAutomationModelID(id, models.UsageProviderOpenAI)
				if err != nil {
					return nil, grpcerrors.Internal(err, "failed to identify subscription model")
				}
				out.Models = append(out.Models, &pb.SelectableLLMModel{
					Source:   &pb.SelectableLLMNamedID{Id: "subscription", Name: "ChatGPT subscription"},
					Provider: &pb.SelectableLLMNamedID{Id: "openai", Name: "OpenAI"},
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

// A picker can call the personal refresh endpoint on refresh_required for its
// own catalog, then reread this endpoint. Reads never wait for Cursor.
func listSelectableCursorModels(ctx context.Context, db *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID, taskRef string) (*pb.ListSelectableLLMModelsResponse, error) {
	rawCaller, _ := authentication.GetUserIdFromMetadata(ctx)
	callerID, err := uuid.Parse(rawCaller)
	if err != nil {
		return nil, grpcerrors.Unauthenticated(err, "Sign in to view subscription models")
	}
	var selection models.CursorModelSelection
	err = db.Transaction(func(tx *gorm.DB) error {
		var factory *models.Factory
		var err error
		if factoryID != nil {
			factory, err = models.FindFactory(tx, orgID, *factoryID)
			if err != nil {
				return err
			}
		}
		selection, err = models.SelectableCursorModels(tx, orgID, factory, callerID, taskRef)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, selectableModelReadError(err)
	}
	serialized, err := serializeSelectableLLMModels(selection.Models)
	if err != nil {
		return nil, selectableModelReadError(err)
	}
	return &pb.ListSelectableLLMModelsResponse{
		Models: serialized, EffectiveDefaultModelId: selection.DefaultModelID, CatalogStatus: selection.Status,
	}, nil
}

func selectableModelReadError(err error) error {
	switch {
	case errors.Is(err, models.ErrFactoryNotFound):
		return grpcerrors.NotFound(err, "factory not found")
	case errors.Is(err, models.ErrFactoryWorkOrderNotFound):
		return grpcerrors.NotFound(err, "task not found in this workspace")
	case errors.Is(err, models.ErrSubscriptionTaskAssociation):
		return grpcerrors.InvalidArgument(err, "Select the workspace for this task.")
	case errors.Is(err, models.ErrCursorMemberIneligible):
		return grpcerrors.PermissionDenied(err, "Cursor requires an active workspace member.")
	default:
		return grpcerrors.Internal(err, "failed to list selectable models")
	}
}

func serializeSelectableLLMModels(listed []models.SelectableLLMModel) ([]*pb.SelectableLLMModel, error) {
	out := make([]*pb.SelectableLLMModel, 0, len(listed))
	for _, model := range listed {
		modelID := model.Model.ID
		if model.Provider.ID == models.UsageProviderCursor {
			modelID = model.Key
		}
		portableID, err := models.PortableAutomationModelID(modelID, model.Provider.ID)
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
