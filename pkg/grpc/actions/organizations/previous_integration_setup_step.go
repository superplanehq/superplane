package organizations

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"google.golang.org/grpc/codes"
)

func PreviousIntegrationSetupStep(ctx context.Context, registry *registry.Registry, orgID, id string) (*pb.PreviousIntegrationSetupStepResponse, error) {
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

	//
	// Find setup provider and revert integration to the previous step
	//
	setupProvider, err := registry.GetSetupProvider(integration.AppName)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to get setup provider")
	}

	logrus.WithField("integration_id", integration.ID).WithField("source", "setup_step_revert").Info("Integration operation may write secrets")
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if integration.AppName == "github" {
			fresh, err := models.LockActiveIntegration(tx, org, integrationID)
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
		if integration.SetupState == nil || integration.SetupState.Data().CurrentStep == nil {
			return grpcerrors.InvalidArgument(nil, "current step is not set, cannot revert")
		}
		setupState := integration.SetupState.Data()
		if len(setupState.PreviousSteps) == 0 {
			return grpcerrors.InvalidArgument(nil, "no previous steps, cannot revert")
		}
		if integration.AppName == "github" && setupState.CurrentStep.Name == github.SetupStepCreateApp {
			if err := integration.DeleteGitHubAppManifestAttempt(tx); err != nil {
				return err
			}
		}

		stepToRevert := setupState.PreviousSteps[len(setupState.PreviousSteps)-1]
		capabilityCtx := contexts.NewCapabilityContext(registry.AllCapabilities(integration.AppName), integration.Capabilities)
		ctx := core.SetupStepContext{
			Step:           core.StepInfo{Name: stepToRevert.Name},
			IntegrationID:  integration.ID,
			OrganizationID: orgID,
			HTTP:           registry.HTTPContextInTransaction(tx),
			Properties:     contexts.NewIntegrationPropertyStorage(integration),
			Secrets:        contexts.NewIntegrationSecretStorage(tx, registry.Encryptor, integration),
			Capabilities:   capabilityCtx,
			Configuration:  integration.Configuration.Data(),
		}

		err = setupProvider.OnStepRevert(ctx)
		if err != nil {
			return err
		}

		//
		// Current step becomes the step we just reverted to,
		// and previous steps are all previous steps before it.
		//
		newState := models.SetupState{}
		newState.CurrentStep = &stepToRevert
		newState.PreviousSteps = setupState.PreviousSteps[:len(setupState.PreviousSteps)-1]
		newStateWrapper := datatypes.NewJSONType(newState)
		integration.SetupState = &newStateWrapper
		integration.Capabilities = capabilityCtx.States()
		return tx.Save(integration).Error
	})

	if err != nil {
		if grpcerrors.Code(err) == codes.InvalidArgument || grpcerrors.Code(err) == codes.NotFound {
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

	return &pb.PreviousIntegrationSetupStepResponse{
		Integration: proto,
	}, nil
}
