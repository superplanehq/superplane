package organizations

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"google.golang.org/grpc/codes"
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

	integration, err := models.FindIntegration(org, integrationID)
	if err != nil {
		logrus.WithError(err).Error("failed to find integration")

		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, grpcerrors.NotFound(err, "integration not found")
		}

		return nil, grpcerrors.Internal(err, "failed to find integration")
	}
	if integration.AppName != "github" {
		step, err := currentIntegrationStep(integration)
		if err != nil {
			return nil, err
		}
		if step.Type == core.SetupStepTypeDone {
			integration.SetupState = nil
			integration.State = models.IntegrationStateReady
			if err := database.Conn().Save(integration).Error; err != nil {
				return nil, grpcerrors.Internal(err, "failed to clear integration setup state")
			}
			proto, err := serializeIntegration(registry, integration, []models.CanvasNodeReference{})
			if err != nil {
				return nil, grpcerrors.Internal(err, "failed to serialize integration")
			}
			return &pb.NextIntegrationSetupStepResponse{Integration: proto}, nil
		}
	}

	return submitStep(ctx, registry, integration, baseURL, webhooksBaseURL, inputs, capabilities)
}

func currentIntegrationStep(integration *models.Integration) (*core.SetupStep, error) {
	if integration.SetupState == nil || integration.SetupState.Data().CurrentStep == nil {
		return nil, grpcerrors.InvalidArgument(nil, "current step is not set, cannot submit")
	}
	return integration.SetupState.Data().CurrentStep, nil
}

func getStepInputs(inputs *structpb.Struct) map[string]any {
	if inputs == nil {
		return map[string]any{}
	}

	return inputs.AsMap()
}

func submitStep(
	ctx context.Context,
	registry *registry.Registry,
	integration *models.Integration,
	baseURL,
	webhooksBaseURL string,
	inputs *structpb.Struct,
	capabilities []string,
) (*pb.NextIntegrationSetupStepResponse, error) {
	setupProvider, err := registry.GetSetupProvider(integration.AppName)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to get setup provider")
	}

	allCapabilities := allCapabilities(setupProvider)

	//
	// Verify that the requested capabilities are valid.
	//
	if len(capabilities) > 0 {
		for _, capability := range capabilities {
			if !slices.ContainsFunc(allCapabilities, func(c core.Capability) bool { return c.Name == capability }) {
				return nil, grpcerrors.InvalidArgument(nil, fmt.Sprintf("invalid capability: %s", capability))
			}
		}
	}

	logging.ForIntegration(*integration).WithField("source", "setup_step_submit").Info("Integration operation may write secrets")
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if integration.AppName == "github" {
			fresh, err := models.LockActiveIntegration(tx, integration.OrganizationID, integration.ID)
			if err != nil {
				return grpcerrors.NotFound(err, "integration not found")
			}
			integration = fresh
			resumed, err := github.ResumeManifestInstallation(integration, contexts.NewIntegrationContext(tx, nil, integration, registry.Encryptor, registry, nil))
			if err != nil {
				return err
			}
			if resumed {
				return tx.Save(integration).Error
			}
		}
		step, err := currentIntegrationStep(integration)
		if err != nil {
			return err
		}
		setupState := integration.SetupState.Data()
		if step.Type == core.SetupStepTypeDone {
			integration.SetupState = nil
			integration.State = models.IntegrationStateReady
			return tx.Save(integration).Error
		}

		capabilityCtx := contexts.NewCapabilityContext(allCapabilities, integration.Capabilities)
		nextStep, err := setupProvider.OnStepSubmit(core.SetupStepContext{
			Logger:           logging.ForIntegration(*integration),
			Step:             core.StepInfo{Name: setupState.CurrentStep.Name, Inputs: getStepInputs(inputs), Capabilities: capabilities},
			BaseURL:          baseURL,
			WebhooksBaseURL:  webhooksBaseURL,
			IntegrationID:    integration.ID,
			BrowserAccountID: authentication.BrowserAccountID(ctx),
			OrganizationID:   integration.OrganizationID.String(),
			HTTP:             registry.HTTPContextInTransaction(tx),
			Properties:       contexts.NewIntegrationPropertyStorage(integration),
			Secrets:          contexts.NewIntegrationSecretStorage(tx, registry.Encryptor, integration),
			Capabilities:     capabilityCtx,
			Configuration:    integration.Configuration.Data(),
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
	})

	if err != nil {
		if isGitHubEnterpriseClientError(err) || grpcerrors.Code(err) == codes.InvalidArgument || grpcerrors.Code(err) == codes.NotFound {
			return nil, err
		}
		logrus.WithError(err).Error("failed to submit integration setup step")
		return nil, grpcerrors.Internal(err, "failed to submit integration setup step")
	}

	proto, err := serializeIntegration(registry, integration, []models.CanvasNodeReference{})
	if err != nil {
		logrus.WithError(err).Error("failed to serialize integration")
		return nil, err
	}

	return &pb.NextIntegrationSetupStepResponse{
		Integration: proto,
	}, nil
}
