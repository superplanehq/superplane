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
	userID, _ := authentication.GetUserIdFromMetadata(ctx)
	syncCtx := core.SyncContext{
		Context:         ctx,
		BaseURL:         baseURL,
		WebhooksBaseURL: webhooksBaseURL,
		OrganizationID:  org.String(),
		ActorUserID:     userID,
		OIDC:            oidcProvider,
		Logger:          logging.ForIntegration(*instance),
	}
	if instance.AppName == "linear" {
		syncCtx.LinearOAuthSession = linearOAuthWriter(ctx, instance)
		instance, err = updateLinearIntegration(db, registry, instance, configuration, name, syncCtx)
	} else {
		_, err = updateIntegration(db, registry, instance, configuration, name, syncCtx)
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

func updateLinearIntegration(db *gorm.DB, registry *registry.Registry, instance *models.Integration, configuration map[string]any, name string, ctx core.SyncContext) (*models.Integration, error) {
	var snapshot *models.Integration
	err := db.Transaction(func(tx *gorm.DB) error {
		current, err := models.LockActiveIntegration(tx, instance.OrganizationID, instance.ID)
		if err != nil {
			return grpcerrors.NotFound(err, "integration not found")
		}
		instance = current
		snapshot, err = updateIntegration(tx, registry, instance, configuration, name, ctx)
		return err
	})
	if err != nil || snapshot == nil {
		return instance, err
	}
	instance, err = contexts.FinishLinearSync(db, registry, registry.Encryptor, snapshot, ctx, nil)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to save integration sync result")
	}
	return instance, nil
}

func updateIntegration(db *gorm.DB, registry *registry.Registry, instance *models.Integration, configuration map[string]any, name string, syncCtx core.SyncContext) (*models.Integration, error) {
	if !instance.IsLegacy() {
		return nil, grpcerrors.InvalidArgument(nil, fmt.Sprintf("integration %s is not a legacy setup", instance.ID.String()))
	}
	syncCtx.HTTP = registry.HTTPContext().ForRequest(syncCtx.Context)
	if instance.AppName == "linear" {
		syncCtx.HTTP = registry.HTTPContextInTransaction(db)
		state, _, binding := instance.LinearOAuthAttempt()
		writer := syncCtx.LinearOAuthSession
		if writer == nil && (binding.SessionID != "" || instance.LinearOAuthClaim() != "") {
			return nil, grpcerrors.PermissionDenied(nil, "Open integration settings in a browser to update this Linear connection.")
		}
		if writer != nil && (state != "" || instance.LinearOAuthClaim() != "") {
			instance.ClearLinearOAuthAttempt()
		}
	}

	if name != "" && name != instance.InstallationName {
		existing, err := models.FindIntegrationByName(db, instance.OrganizationID, name)
		if err == nil && existing.ID != instance.ID {
			return nil, grpcerrors.AlreadyExists(nil, fmt.Sprintf("an integration with the name %s already exists in this organization", name))
		}

		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, grpcerrors.Internal(err, "failed to verify integration name uniqueness")
		}

		instance.InstallationName = name
	}

	integration, err := registry.GetIntegration(instance.AppName)
	if err != nil {
		return nil, grpcerrors.Internal(err, "integration not found")
	}

	if configuration == nil {
		configuration = map[string]any{}
	}

	existingConfig := instance.Configuration.Data()
	if instance.AppName == "jira" {
		if err := validateJiraOAuthAppUpdate(instance, configuration); err != nil {
			return nil, err
		}
	}
	configuration, err = encryptConfigurationIfNeeded(syncCtx.Context, encryption.ForDB(db, registry.Encryptor), integration, configuration, instance.ID, existingConfig)
	if err != nil {
		log.Errorf("failed to encrypt sensitive configuration for integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to encrypt sensitive configuration")
	}

	maps.Copy(existingConfig, configuration)
	instance.Configuration = datatypes.NewJSONType(existingConfig)

	syncCtx.DB = db
	syncCtx.Integration = contexts.NewIntegrationContext(db, nil, instance, registry.Encryptor, registry, nil)
	syncCtx.Configuration = existingConfig
	syncCtx.DialTCP = registry.HTTPContext().DialTCP
	syncCtx.Logger.WithField("source", "integration_update").Info("Integration operation may write secrets")

	previousAction := instance.BrowserAction
	previousDescription := instance.StateDescription
	instance.StateDescription = ""
	var connected bool
	if instance.AppName == "linear" {
		connected, err = contexts.PrepareLinearSync(integration, instance, syncCtx)
		if err != nil {
			return nil, grpcerrors.Internal(err, "failed to prepare integration sync")
		}
	} else {
		if syncErr := integration.Sync(syncCtx); syncErr != nil {
			instance.State = models.IntegrationStateError
			instance.StateDescription = fmt.Sprintf("Sync failed: %v", syncErr)
		}
	}
	if instance.State == models.IntegrationStateError && instance.StateDescription == "" {
		if instance.BrowserAction != nil && instance.BrowserAction != previousAction {
			instance.State = models.IntegrationStatePending
		} else {
			instance.StateDescription = previousDescription
		}
	}

	err = db.Save(instance).Error
	if err != nil {
		log.Errorf("failed to save integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to save integration")
	}
	if connected {
		snapshot, err := models.FindIntegrationInTransaction(db, instance.OrganizationID, instance.ID)
		if err != nil {
			return nil, grpcerrors.Internal(err, "failed to load integration sync version")
		}
		return snapshot, nil
	}
	return nil, nil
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
