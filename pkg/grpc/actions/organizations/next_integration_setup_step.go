package organizations

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"google.golang.org/protobuf/types/known/structpb"
)

func NextIntegrationSetupStep(
	ctx context.Context,
	registry *registry.Registry,
	baseURL, webhooksBaseURL,
	orgID, id string,
	inputs *structpb.Struct,
	capabilities []string,
) (*pb.NextIntegrationSetupStepResponse, error) {
	org, err := resolveOrganizationID(ctx, orgID)
	if err != nil {
		return nil, err
	}

	integrationID, err := uuid.Parse(id)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(nil, "invalid integration ID")
	}

	db := database.DB(ctx)
	integration, err := models.FindIntegrationInTransaction(db, org, integrationID)
	if err != nil {
		logrus.WithError(err).Error("failed to find integration")

		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, grpcerrors.NotFound(err, "integration not found")
		}

		return nil, grpcerrors.Internal(err, "failed to find integration")
	}

	if integration.SetupState == nil {
		return nil, grpcerrors.InvalidArgument(nil, "current step is not set, cannot submit")
	}

	setupState := integration.SetupState.Data()
	if setupState.CurrentStep == nil {
		return nil, grpcerrors.InvalidArgument(nil, "current step is not set, cannot submit")
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		// Lock before the provider can write secrets, in the same order as Back.
		var err error
		integration, err = models.FindIntegrationInTransaction(tx.Clauses(clause.Locking{Strength: "UPDATE"}), org, integrationID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return grpcerrors.NotFound(err, "integration not found")
		}
		if err != nil {
			return grpcerrors.Internal(err, "failed to find integration")
		}
		if integration.SetupState == nil || !reflect.DeepEqual(setupState, integration.SetupState.Data()) {
			return grpcerrors.FailedPrecondition(nil, "the integration setup step changed. Reload and try again.")
		}

		if setupState.CurrentStep.Type == core.SetupStepTypeDone {
			integration.SetupState = nil
			integration.State = models.IntegrationStateReady
			if err := tx.Save(integration).Error; err != nil {
				return grpcerrors.Internal(err, "failed to clear integration setup state")
			}
			return nil
		}

		return submitStep(tx, registry, integration, baseURL, webhooksBaseURL, &setupState, inputs, capabilities)
	})
	if err != nil {
		if _, _, ok := grpcerrors.HandlerStatus(err); ok {
			return nil, err
		}
		if isGitHubEnterpriseClientError(err) {
			return nil, err
		}
		logrus.WithError(err).Error("failed to submit integration setup step")
		return nil, grpcerrors.Internal(err, "failed to submit integration setup step")
	}

	proto, err := serializeIntegration(registry, integration, []models.CanvasNodeReference{})
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to serialize integration")
	}

	return &pb.NextIntegrationSetupStepResponse{
		Integration: proto,
	}, nil
}

func getStepInputs(inputs *structpb.Struct) map[string]any {
	if inputs == nil {
		return map[string]any{}
	}

	return inputs.AsMap()
}

func submitStep(
	tx *gorm.DB,
	registry *registry.Registry,
	integration *models.Integration,
	baseURL,
	webhooksBaseURL string,
	setupState *models.SetupState,
	inputs *structpb.Struct,
	capabilities []string,
) error {
	setupProvider, err := registry.GetSetupProvider(integration.AppName)
	if err != nil {
		return grpcerrors.Internal(err, "failed to get setup provider")
	}

	allCapabilities := allCapabilities(setupProvider)

	//
	// Verify that the requested capabilities are valid.
	//
	if len(capabilities) > 0 {
		for _, capability := range capabilities {
			if !slices.ContainsFunc(allCapabilities, func(c core.Capability) bool { return c.Name == capability }) {
				return grpcerrors.InvalidArgument(nil, fmt.Sprintf("invalid capability: %s", capability))
			}
		}
	}

	logging.ForIntegration(*integration).WithField("source", "setup_step_submit").Info("Integration operation may write secrets")
	capabilityCtx := contexts.NewCapabilityContext(allCapabilities, integration.Capabilities)
	nextStep, err := setupProvider.OnStepSubmit(core.SetupStepContext{
		Logger:          logging.ForIntegration(*integration),
		Step:            core.StepInfo{Name: setupState.CurrentStep.Name, Inputs: getStepInputs(inputs), Capabilities: capabilities},
		BaseURL:         baseURL,
		WebhooksBaseURL: webhooksBaseURL,
		IntegrationID:   integration.ID,
		OrganizationID:  integration.OrganizationID.String(),
		HTTP:            registry.HTTPContextInTransaction(tx),
		Properties:      contexts.NewIntegrationPropertyStorage(integration),
		Secrets:         contexts.NewIntegrationSecretStorage(tx, registry.Encryptor, integration),
		Capabilities:    capabilityCtx,
		Configuration:   integration.Configuration.Data(),
	})

	if err != nil {
		return err
	}

	//
	// If no next step, clear the setup state and return.
	//
	if nextStep == nil {
		now := time.Now()
		integration.UpdatedAt = &now
		integration.Capabilities = capabilityCtx.States()
		integration.SetupState = nil
		return tx.Save(integration).Error
	}

	//
	// Calculate the next setup state
	//
	newState := models.SetupState{
		CurrentStep:   nextStep,
		PreviousSteps: []core.SetupStep{},
	}

	if len(setupState.PreviousSteps) > 0 {
		newState.PreviousSteps = append(newState.PreviousSteps, setupState.PreviousSteps...)
	}

	newState.PreviousSteps = append(newState.PreviousSteps, *setupState.CurrentStep)
	nextSetupState := datatypes.NewJSONType(newState)
	integration.SetupState = &nextSetupState
	integration.Capabilities = capabilityCtx.States()
	return tx.Save(integration).Error
}
