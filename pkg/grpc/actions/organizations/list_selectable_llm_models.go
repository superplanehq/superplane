package organizations

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	conf "github.com/superplanehq/superplane/pkg/protos/configuration"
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
			return nil, grpcerrors.InvalidArgument(nil, "Select a Grok Build subscription to preview its models.")
		}
		return listSelectableCursorModels(ctx, tx, organization.ID, factoryID, req.GetOrderId(), false)
	}

	if factoryID != nil {
		f, err := models.FindFactory(tx, organization.ID, *factoryID)
		if err != nil {
			return nil, selectableModelReadError(err)
		}
		if subscription := f.SubscriptionProvider(); subscription != "" {
			if subscription == models.SubscriptionProviderCursor {
				return listSelectableCursorModels(ctx, tx, organization.ID, factoryID, req.GetOrderId(), true)
			}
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
			var ids []string
			var claudeCatalog models.ClaudeSubscriptionModelCatalog
			if subscription == models.SubscriptionProviderClaude {
				claudeCatalog, err = models.LoadClaudeSubscriptionModelCatalog(tx, organization.ID, f.ID, ownerID)
				ids = claudeCatalog.IDs
			} else {
				ids, err = models.FactorySubscriptionModels(tx, subscription, organization.ID, f.ID, ownerID)
			}
			if err != nil {
				return nil, grpcerrors.Internal(err, "failed to load subscription models")
			}
			out := &pb.ListSelectableLLMModelsResponse{DefaultThinking: serializeClaudeThinking(claudeCatalog.DefaultModel())}
			for _, id := range ids {
				name := id
				model := claudeCatalog.Models[id]
				if model != nil && strings.TrimSpace(model.DisplayName) != "" {
					name = strings.TrimSpace(model.DisplayName)
				}
				portableID, err := models.PortableAutomationModelID(id, providerID)
				if err != nil {
					return nil, grpcerrors.Internal(err, "failed to identify subscription model")
				}
				out.Models = append(out.Models, &pb.SelectableLLMModel{
					Source:   &pb.SelectableLLMNamedID{Id: "subscription", Name: sourceName},
					Provider: &pb.SelectableLLMNamedID{Id: providerID, Name: providerName},
					Model:    &pb.SelectableLLMNamedID{Id: id, Name: name}, Key: id, Label: name,
					PortableId: portableID,

					Thinking: serializeClaudeThinking(model),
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
		enableAllConnectedBYOKModelsByDefault(ctx, tx, reg, organization.ID)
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
func listSelectableCursorModels(ctx context.Context, db *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID, taskRef string, shared bool) (*pb.ListSelectableLLMModelsResponse, error) {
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
		ownerID := callerID
		if shared && factory != nil && taskRef == "" {
			if err := models.CheckCursorMemberForRead(tx, orgID, callerID); err != nil {
				return err
			}
			ownerID, err = uuid.Parse(factory.OnboardingConfigValue().CodexDefaultOwnerID)
			if err != nil || factory.SubscriptionProvider() != models.SubscriptionProviderCursor {
				selection.Status = models.CursorCatalogUnavailable
				return nil
			}
		}
		selection, err = models.SelectableCursorModels(tx, orgID, factory, ownerID, taskRef)
		if ownerID != callerID && errors.Is(err, models.ErrCursorMemberIneligible) {
			selection.Status = models.CursorCatalogUnavailable
			return nil
		}
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, selectableModelReadError(err)
	}
	if selection.Status == models.CursorCatalogRefreshRequired && selection.OwnerID != callerID {
		selection.Status = models.CursorCatalogOwnerRefreshRequired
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
		return grpcerrors.PermissionDenied(err, "Grok Build requires an active workspace member.")
	default:
		return grpcerrors.Internal(err, "failed to list selectable models")
	}
}

func serializeClaudeThinking(model *models.ClaudeModel) *pb.SelectableLLMThinking {
	if model == nil || model.SupportedEffortLevels == nil {
		return nil
	}
	return &pb.SelectableLLMThinking{SupportedEffortLevels: *model.SupportedEffortLevels}
}

func SerializeCursorVariants(variants []cursor.Variant) []*conf.CursorVariant {
	var result []*conf.CursorVariant
	for _, v := range variants {
		result = append(result, &conf.CursorVariant{Id: v.Key(), Name: v.Name, IsDefault: v.Default})
	}
	return result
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
			Source:         &pb.SelectableLLMNamedID{Id: model.Source.ID, Name: model.Source.Name},
			Provider:       &pb.SelectableLLMNamedID{Id: model.Provider.ID, Name: model.Provider.Name},
			Model:          &pb.SelectableLLMNamedID{Id: model.Model.ID, Name: model.Model.Name},
			Key:            model.Key,
			Label:          model.Label,
			PortableId:     portableID,
			CursorVariants: SerializeCursorVariants(model.CursorVariants),
		})
	}
	return out, nil
}
