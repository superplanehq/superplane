package organizations

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"google.golang.org/grpc/codes"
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
	expectedRevision string,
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
	if expectedRevision == "" {
		return nil, grpcerrors.FailedPreconditionWithReason(
			"A setup step revision is required. Reload the app or upgrade your API client.",
			"SETUP_STEP_REVISION_REQUIRED",
		)
	}

	db := database.DB(ctx)
	snapshot, err := models.FindIntegrationInTransaction(db, org, integrationID)
	if err != nil {
		logrus.WithError(err).Error("failed to find integration")

		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, grpcerrors.NotFound(err, "integration not found")
		}

		return nil, grpcerrors.Internal(err, "failed to find integration")
	}

	revision := snapshot.SetupStepRevision()
	if revision != expectedRevision {
		return nil, setupStepChanged()
	}

	// Provider validation can make HTTP requests. Stage its changes before taking locks.
	integration := *snapshot
	integration.Properties = slices.Clone(snapshot.Properties)
	secrets := &setupStepSecrets{reader: contexts.NewIntegrationSecretStorage(db, registry.Encryptor, snapshot)}
	if err := submitStep(db, registry, &integration, secrets, baseURL, webhooksBaseURL, inputs, capabilities); err != nil {
		return nil, setupSubmitError(err)
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		// Keep the same lock order as Back: integration first, then secrets.
		current, err := models.FindIntegrationInTransaction(tx.Clauses(clause.Locking{Strength: "UPDATE"}), org, integrationID)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !reflect.DeepEqual(current, snapshot)) {
			return setupStepChanged()
		}
		if err != nil {
			return grpcerrors.Internal(err, "failed to find integration")
		}
		if len(secrets.creates) > 0 {
			storage := contexts.NewIntegrationSecretStorage(tx, registry.Encryptor, &integration)
			if err := storage.CreateMany(secrets.creates); err != nil {
				return err
			}
		}
		return tx.Save(&integration).Error
	})
	if err != nil {
		return nil, setupSubmitError(err)
	}

	proto, err := serializeIntegration(registry, &integration, []models.CanvasNodeReference{})
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to serialize integration")
	}

	return &pb.NextIntegrationSetupStepResponse{
		Integration: proto,
	}, nil
}

func setupStepChanged() error {
	return grpcerrors.FailedPreconditionWithReason("The integration setup step changed. Reload and try again.", "SETUP_STEP_CHANGED")
}

func setupSubmitError(err error) error {
	if _, _, ok := grpcerrors.HandlerStatus(err); ok || grpcerrors.Code(err) == codes.FailedPrecondition || isGitHubEnterpriseClientError(err) {
		return err
	}
	logrus.WithError(err).Error("failed to submit integration setup step")
	return grpcerrors.Internal(err, "failed to submit integration setup step")
}

func getStepInputs(inputs *structpb.Struct) map[string]any {
	if inputs == nil {
		return map[string]any{}
	}

	return inputs.AsMap()
}

func submitStep(
	db *gorm.DB,
	registry *registry.Registry,
	integration *models.Integration,
	secrets core.IntegrationSecretStorage,
	baseURL,
	webhooksBaseURL string,
	inputs *structpb.Struct,
	capabilities []string,
) error {
	setupState := integration.SetupState.Data()
	if setupState.CurrentStep.Type == core.SetupStepTypeDone {
		integration.SetupState = nil
		integration.State = models.IntegrationStateReady
		return nil
	}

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
		HTTP:            registry.HTTPContextInTransaction(db),
		Properties:      contexts.NewIntegrationPropertyStorage(integration),
		Secrets:         secrets,
		Capabilities:    capabilityCtx,
		Configuration:   integration.Configuration.Data(),
	})

	if err != nil {
		return err
	}

	integration.Capabilities = capabilityCtx.States()
	if nextStep == nil {
		integration.SetupState = nil
		return nil
	}

	integration.SetSetupStep(nextStep, append(slices.Clone(setupState.PreviousSteps), *setupState.CurrentStep))
	return nil
}
