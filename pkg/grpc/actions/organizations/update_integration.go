package organizations

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/openrouter"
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
	auth authorization.Authorization,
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

	if !instance.IsLegacy() {
		return nil, grpcerrors.InvalidArgument(nil, fmt.Sprintf("integration %s is not a legacy setup", instance.ID.String()))
	}
	if instance.AppName == openrouter.Name && authentication.IsSupportSessionFromMetadata(ctx) {
		return nil, grpcerrors.PermissionDenied(nil, "Support sessions cannot update OpenRouter")
	}

	if name != "" && name != instance.InstallationName {
		existing, err := models.FindIntegrationByName(database.Conn(), org, name)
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
	configuration, err = encryptConfigurationIfNeeded(ctx, registry, integration, configuration, instance.ID, existingConfig)
	if err != nil {
		log.Errorf("failed to encrypt sensitive configuration for integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to encrypt sensitive configuration")
	}

	maps.Copy(existingConfig, configuration)
	instance.Configuration = datatypes.NewJSONType(existingConfig)

	userID, _ := authentication.GetUserIdFromMetadata(ctx)
	logging.ForIntegration(*instance).WithField("source", "integration_update").Info("Integration operation may write secrets")
	previousAction := instance.BrowserAction
	previousDescription := instance.StateDescription
	instance.StateDescription = ""
	network := registry.HTTPContext()
	syncCtx := core.SyncContext{
		Context:         ctx,
		Logger:          logging.ForIntegration(*instance),
		HTTP:            network.ForRequest(ctx),
		DialTCP:         network.DialTCP,
		Configuration:   instance.Configuration.Data(),
		BaseURL:         baseURL,
		WebhooksBaseURL: webhooksBaseURL,
		OrganizationID:  orgID,
		ActorUserID:     userID,
		OIDC:            oidcProvider,
	}

	applySyncResult := func(syncErr error) {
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
	}

	db := database.DB(ctx)
	syncCtx.Integration = contexts.NewIntegrationContext(db, nil, instance, registry.Encryptor, registry, nil)
	syncOpenRouter := func() error {
		hasKey, syncErr := openrouter.SyncConnection(syncCtx)
		if hasKey || syncErr != nil {
			applySyncResult(syncErr)
			return saveOpenRouterUpdate(db, instance)
		}
		actor, err := openRouterRestartActor(db, auth, instance, syncCtx.ActorUserID)
		if err != nil {
			return err
		}
		if actor == "" {
			applySyncResult(nil)
			return saveOpenRouterUpdate(db, instance)
		}
		return db.Transaction(func(tx *gorm.DB) error {
			// A callback also locks the integration before it changes secrets.
			if err := instance.LockInTransaction(tx); err != nil {
				return err
			}
			syncCtx.ActorUserID = actor
			syncCtx.Integration = contexts.NewIntegrationContext(tx, nil, instance, registry.Encryptor, registry, nil)
			if err := openrouter.StartConsent(syncCtx); err != nil {
				return err
			}
			applySyncResult(nil)
			return saveOpenRouterUpdate(tx, instance)
		})
	}

	if instance.AppName == openrouter.Name {
		err = syncOpenRouter()
	} else {
		applySyncResult(integration.Sync(syncCtx))
		err = db.Save(instance).Error
	}
	if err != nil {
		if _, _, ok := grpcerrors.HandlerStatus(err); ok {
			return nil, err
		}
		log.Errorf("failed to save integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to save integration")
	}

	proto, err := serializeIntegration(registry, instance, []models.CanvasNodeReference{})
	if err != nil {
		log.Errorf("failed to serialize integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to serialize integration")
	}

	return &pb.UpdateIntegrationResponse{
		Integration: proto,
	}, nil
}

func saveOpenRouterUpdate(db *gorm.DB, instance *models.Integration) error {
	updated, err := instance.SaveSyncIfCurrent(db)
	if err == nil && !updated {
		return grpcerrors.Conflict(nil, "The integration changed. Try again.")
	}
	return err
}

func openRouterRestartActor(db *gorm.DB, auth authorization.Authorization, instance *models.Integration, userID string) (string, error) {
	actor, err := openRouterSyncActor(db, instance.OrganizationID, userID)
	if err != nil || actor == "" {
		return "", err
	}
	consent, err := openrouter.ReadConsent(instance.Metadata.Data())
	if err != nil {
		return "", err
	}
	if !consent.Pending() {
		return actor, nil
	}
	if consent.StartedBy == actor {
		return "", nil
	}
	initiator, err := openRouterSyncActor(db, instance.OrganizationID, consent.StartedBy)
	if err != nil {
		return "", err
	}
	if initiator == "" {
		return actor, nil
	}
	allowed, err := auth.CheckOrganizationPermission(db.Statement.Context, initiator, instance.OrganizationID.String(), "integrations", "update")
	if err != nil || allowed {
		return "", err
	}
	return actor, nil
}
