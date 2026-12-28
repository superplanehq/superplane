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
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/gitlab"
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

	if !instance.IsLegacy() {
		return nil, grpcerrors.InvalidArgument(nil, fmt.Sprintf("integration %s is not a legacy setup", instance.ID.String()))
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
	previousAuthType, _ := existingConfig["authType"].(string)
	if instance.AppName == "jira" {
		if err := validateJiraOAuthAppUpdate(instance, configuration); err != nil {
			return nil, err
		}
	}
	configuration, err = encryptConfigurationIfNeeded(ctx, registry, integration, configuration, instance.ID, existingConfig)
	if err != nil {
		log.Errorf("failed to encrypt sensitive configuration for integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to encrypt sensitive configuration")
	}

	maps.Copy(existingConfig, configuration)
	instance.Configuration = datatypes.NewJSONType(existingConfig)

	integrationCtx := contexts.NewIntegrationContext(
		database.Conn(),
		nil,
		instance,
		registry.Encryptor,
		registry,
		nil,
	)
	var syncContext core.IntegrationContext = integrationCtx
	var gitLabSync *contexts.GitLabSyncContext
	if instance.AppName == "gitlab" {
		gitLabSync, err = contexts.NewGitLabSyncContext(integrationCtx)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, grpcerrors.Conflict(err, "The GitLab connection changed. Reload it and try again.")
		}
		if err != nil {
			return nil, grpcerrors.Internal(err, "failed to load GitLab credentials")
		}
		syncContext = gitLabSync
		if previousAuthType != gitlab.AuthTypeAppOAuth && existingConfig["authType"] == gitlab.AuthTypeAppOAuth {
			if err := resetGitLabOAuthConnection(instance, gitLabSync); err != nil {
				return nil, grpcerrors.Internal(err, "failed to reset GitLab credentials")
			}
		}
	}

	userID, _ := authentication.GetUserIdFromMetadata(ctx)
	logging.ForIntegration(*instance).WithField("source", "integration_update").Info("Integration operation may write secrets")
	previousAction := instance.BrowserAction
	previousDescription := instance.StateDescription
	instance.StateDescription = ""
	network := registry.HTTPContext()
	syncErr := integration.Sync(core.SyncContext{
		Context:         ctx,
		Logger:          logging.ForIntegration(*instance),
		HTTP:            network.ForRequest(ctx),
		DialTCP:         network.DialTCP,
		Configuration:   instance.Configuration.Data(),
		BaseURL:         baseURL,
		WebhooksBaseURL: webhooksBaseURL,
		OrganizationID:  orgID,
		ActorUserID:     userID,
		Integration:     syncContext,
		OIDC:            oidcProvider,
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

	if gitLabSync != nil {
		err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
			saved, err := gitLabSync.Persist(tx)
			if err == nil && !saved {
				return gorm.ErrRecordNotFound
			}
			return err
		})
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, grpcerrors.Conflict(err, "The GitLab connection changed. Reload it and try again.")
		}
	} else {
		err = database.Conn().Save(instance).Error
	}
	if err != nil {
		log.Errorf("failed to save integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to save integration")
	}

	proto, err := serializeIntegration(registry, instance, []models.CanvasNodeReference{})
	if err != nil {
		log.Errorf("failed to serialize integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to serialize integration")
	}
	AddGitLabOAuthSetupAction(proto, baseURL)

	return &pb.UpdateIntegrationResponse{
		Integration: proto,
	}, nil
}

func resetGitLabOAuthConnection(instance *models.Integration, integration core.IntegrationContext) error {
	secrets, err := integration.GetSecrets()
	if err != nil {
		return err
	}
	for _, secret := range secrets {
		if secret.Name == gitlab.OAuthAccessToken || secret.Name == gitlab.OAuthRefreshToken {
			if err := integration.SetSecret(secret.Name, []byte("")); err != nil {
				return err
			}
		}
	}
	instance.State = models.IntegrationStatePending
	integration.SetMetadata(map[string]any{})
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
