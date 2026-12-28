package organizations

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/jira"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/oidc"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func UpdateIntegration(
	ctx context.Context,
	registry *registry.Registry,
	oidcProvider oidc.Provider,
	baseURL string,
	webhooksBaseURL string,
	orgID string,
	integrationID string,
	configuration map[string]any,
	name string,
) (*pb.UpdateIntegrationResponse, error) {
	org, err := resolveOrganizationID(ctx, orgID)
	if err != nil {
		return nil, err
	}

	ID, err := uuid.Parse(integrationID)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "invalid integration ID")
	}

	instance, err := models.FindIntegration(org, ID)
	if err != nil {
		return nil, grpcerrors.NotFound(err, "integration not found")
	}
	db := database.DB(ctx)
	if instance.AppName == "linear" {
		writer := linearOAuthWriter(ctx, instance)
		err = db.Transaction(func(tx *gorm.DB) error {
			var err error
			instance, err = models.LockActiveIntegration(tx, org, ID)
			if err != nil {
				return grpcerrors.NotFound(err, "integration not found")
			}
			return updateIntegration(ctx, tx, registry, oidcProvider, baseURL, webhooksBaseURL, instance, configuration, name, writer)
		})
	} else {
		err = updateIntegration(ctx, db, registry, oidcProvider, baseURL, webhooksBaseURL, instance, configuration, name, nil)
	}
	if err != nil {
		return nil, err
	}

	proto, err := serializeIntegration(ctx, registry, instance, nil)
	if err != nil {
		log.Errorf("failed to serialize integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to serialize integration")
	}
	return &pb.UpdateIntegrationResponse{Integration: proto}, nil
}

func updateIntegration(ctx context.Context, db *gorm.DB, registry *registry.Registry, oidcProvider oidc.Provider, baseURL, webhooksBaseURL string, instance *models.Integration, configuration map[string]any, name string, writer *core.BrowserSessionBinding) error {
	if !instance.IsLegacy() {
		return grpcerrors.InvalidArgument(nil, fmt.Sprintf("integration %s is not a legacy setup", instance.ID.String()))
	}
	httpContext := registry.HTTPContext().ForRequest(ctx)
	if instance.AppName == "linear" {
		httpContext = registry.HTTPContextInTransaction(db)
		state, _, binding := instance.LinearOAuthAttempt()
		if writer == nil && (binding.SessionID != "" || instance.LinearOAuthClaim() != "") {
			return grpcerrors.PermissionDenied(nil, "Open integration settings in a browser to update this Linear connection.")
		}
		if writer != nil && (state != "" || instance.LinearOAuthClaim() != "") {
			instance.ClearLinearOAuthAttempt()
		}
	}

	if name != "" && name != instance.InstallationName {
		existing, err := models.FindIntegrationByName(db, instance.OrganizationID, name)
		if err == nil && existing.ID != instance.ID {
			return grpcerrors.AlreadyExists(nil, fmt.Sprintf("an integration with the name %s already exists in this organization", name))
		}

		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return grpcerrors.Internal(err, "failed to verify integration name uniqueness")
		}

		instance.InstallationName = name
	}

	integration, err := registry.GetIntegration(instance.AppName)
	if err != nil {
		return grpcerrors.Internal(err, "integration not found")
	}

	if configuration == nil {
		configuration = map[string]any{}
	}

	existingConfig := instance.Configuration.Data()
	if instance.AppName == "jira" {
		if err := validateJiraOAuthAppUpdate(instance, configuration); err != nil {
			return err
		}
	}
	configuration, err = encryptConfigurationIfNeeded(ctx, encryption.ForDB(db, registry.Encryptor), integration, configuration, instance.ID, existingConfig)
	if err != nil {
		log.Errorf("failed to encrypt sensitive configuration for integration %s: %v", instance.ID, err)
		return grpcerrors.Internal(err, "failed to encrypt sensitive configuration")
	}

	maps.Copy(existingConfig, configuration)
	instance.Configuration = datatypes.NewJSONType(existingConfig)

	integrationCtx := contexts.NewIntegrationContext(
		db,
		nil,
		instance,
		registry.Encryptor,
		registry,
		nil,
	)

	userID, _ := authentication.GetUserIdFromMetadata(ctx)
	logging.ForIntegration(*instance).WithField("source", "integration_update").Info("Integration operation may write secrets")
	previousAction := instance.BrowserAction
	previousDescription := instance.StateDescription
	instance.StateDescription = ""
	network := registry.HTTPContext()
	syncErr := integration.Sync(core.SyncContext{
		Context:            ctx,
		DB:                 db,
		Logger:             logging.ForIntegration(*instance),
		HTTP:               httpContext,
		DialTCP:            network.DialTCP,
		Configuration:      instance.Configuration.Data(),
		BaseURL:            baseURL,
		WebhooksBaseURL:    webhooksBaseURL,
		OrganizationID:     instance.OrganizationID.String(),
		ActorUserID:        userID,
		LinearOAuthSession: writer,
		Integration:        integrationCtx,
		OIDC:               oidcProvider,
	})

	if syncErr != nil {
		instance.State = models.IntegrationStateError
		instance.StateDescription = fmt.Sprintf("Sync failed: %v", syncErr)
	} else if instance.State == models.IntegrationStateError && instance.StateDescription == "" {
		if instance.BrowserAction != nil && instance.BrowserAction != previousAction {
			instance.State = models.IntegrationStatePending
		} else {
			instance.StateDescription = previousDescription
		}
	}

	err = db.Save(instance).Error
	if err != nil {
		log.Errorf("failed to save integration %s: %v", instance.ID, err)
		return grpcerrors.Internal(err, "failed to save integration")
	}
	return nil
}

func validateJiraOAuthAppUpdate(instance *models.Integration, configuration map[string]any) error {
	clientID, changed := configuration["clientId"]
	if !changed {
		return nil
	}
	var metadata jira.Metadata
	if err := mapstructure.Decode(instance.Metadata.Data(), &metadata); err != nil {
		return grpcerrors.Internal(err, "failed to read Jira connection metadata")
	}
	if metadata.CloudID == "" && metadata.WebhookID == nil {
		return nil
	}

	// A webhook belongs to its original OAuth app. A new integration gets
	// its own grant and webhook registration without interrupting this one.
	existingID, _ := instance.Configuration.Data()["clientId"].(string)
	requestedID, valid := clientID.(string)
	if (valid || clientID == nil) && requestedID == existingID {
		return nil
	}
	return grpcerrors.FailedPrecondition(nil, "Connect a new Jira integration to use a different OAuth app. Move your Jira triggers to the new integration.")
}
