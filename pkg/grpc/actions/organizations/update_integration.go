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
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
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
	restartGitHubAppSetup bool,
	permissionCheckers ...authorization.PermissionChecker,
) (*pb.UpdateIntegrationResponse, error) {
	org, err := resolveOrganizationID(ctx, orgID)
	if err != nil {
		return nil, err
	}

	ID, err := uuid.Parse(integrationID)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "invalid integration ID")
	}

	db := database.DB(ctx)
	if restartGitHubAppSetup {
		if authentication.BrowserAccountID(ctx) == uuid.Nil {
			return nil, grpcerrors.FailedPrecondition(nil, "Restart GitHub App setup in a signed-in browser.")
		}
		if len(permissionCheckers) != 1 || permissionCheckers[0] == nil {
			return nil, grpcerrors.Internal(nil, "Could not verify GitHub App setup permission.")
		}
		// The gateway can cache a previous grant after a role change.
		if err := authorizeLegacyGitHubAppSetup(ctx, permissionCheckers[0], org); err != nil {
			return nil, err
		}
		return restartLegacyGitHubAppSetup(ctx, db, registry, org, ID, baseURL, webhooksBaseURL)
	}

	instance, err := models.FindIntegration(org, ID)
	if err != nil {
		return nil, grpcerrors.NotFound(err, "integration not found")
	}
	if instance.AppName == "github" {
		err = db.Transaction(func(tx *gorm.DB) error {
			fresh, err := models.LockActiveIntegration(tx, org, ID)
			if err != nil {
				return grpcerrors.NotFound(err, "integration not found")
			}
			instance = fresh
			return updateIntegration(ctx, tx, registry, oidcProvider, baseURL, webhooksBaseURL, instance, configuration, name, registry.HTTPContextInTransaction(tx))
		})
	} else {
		err = updateIntegration(ctx, db, registry, oidcProvider, baseURL, webhooksBaseURL, instance, configuration, name, registry.HTTPContext().ForRequest(ctx))
	}
	if err != nil {
		return nil, err
	}
	proto, err := serializeIntegration(ctx, db, registry, instance, nil)
	if err != nil {
		log.Errorf("failed to serialize integration %s: %v", instance.ID, err)
		return nil, grpcerrors.Internal(err, "failed to serialize integration")
	}
	return &pb.UpdateIntegrationResponse{Integration: proto}, nil
}

func restartLegacyGitHubAppSetup(ctx context.Context, db *gorm.DB, registry *registry.Registry, org, id uuid.UUID, baseURL, webhooksBaseURL string) (*pb.UpdateIntegrationResponse, error) {
	var proto *pb.Integration
	err := db.Transaction(func(tx *gorm.DB) error {
		instance, err := models.LockActiveIntegration(tx, org, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return grpcerrors.NotFound(err, "integration not found")
		}
		if err != nil {
			return err
		}
		provider := &github.GitHub{}
		if err := provider.RestartLegacyManifestSetup(tx, instance, core.SyncContext{
			HTTP:             registry.HTTPContextInTransaction(tx),
			BaseURL:          baseURL,
			WebhooksBaseURL:  webhooksBaseURL,
			OrganizationID:   org.String(),
			BrowserAccountID: authentication.BrowserAccountID(ctx),
			Integration:      contexts.NewIntegrationContext(tx, nil, instance, registry.Encryptor, registry, nil),
		}); err != nil {
			return err
		}
		instance.State = models.IntegrationStatePending
		instance.StateDescription = ""
		if err := tx.Save(instance).Error; err != nil {
			return err
		}
		proto, err = serializeIntegration(ctx, tx, registry, instance, nil)
		return err
	})
	if err != nil {
		if _, _, ok := grpcerrors.HandlerStatus(err); ok {
			return nil, err
		}
		return nil, grpcerrors.Internal(err, "Could not restart GitHub App setup.")
	}
	return &pb.UpdateIntegrationResponse{Integration: proto}, nil
}

func updateIntegration(ctx context.Context, db *gorm.DB, registry *registry.Registry, oidcProvider oidc.Provider, baseURL, webhooksBaseURL string, instance *models.Integration, configuration map[string]any, name string, httpCtx core.HTTPContext) error {
	org := instance.OrganizationID

	if !instance.IsLegacy() {
		return grpcerrors.InvalidArgument(nil, fmt.Sprintf("integration %s is not a legacy setup", instance.ID.String()))
	}

	if name != "" && name != instance.InstallationName {
		existing, err := models.FindIntegrationByName(db, org, name)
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
	configuration, err = encryptConfigurationIfNeeded(ctx, registry, integration, configuration, instance.ID, existingConfig)
	if err != nil {
		log.Errorf("failed to encrypt sensitive configuration for integration %s: %v", instance.ID, err)
		return grpcerrors.Internal(err, "failed to encrypt sensitive configuration")
	}

	if instance.AppName == "github" && authentication.BrowserAccountID(ctx) == uuid.Nil {
		if err := invalidateLegacyGitHubManifest(db, instance, configuration); err != nil {
			return grpcerrors.Internal(err, "Could not clear the previous GitHub App setup.")
		}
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
		Context:          ctx,
		Logger:           logging.ForIntegration(*instance),
		HTTP:             httpCtx,
		DialTCP:          network.DialTCP,
		Configuration:    instance.Configuration.Data(),
		BaseURL:          baseURL,
		WebhooksBaseURL:  webhooksBaseURL,
		OrganizationID:   org.String(),
		ActorUserID:      userID,
		BrowserAccountID: authentication.BrowserAccountID(ctx),
		Integration:      integrationCtx,
		OIDC:             oidcProvider,
	})

	if syncErr != nil {
		instance.SetErrorState(fmt.Sprintf("Sync failed: %v", syncErr))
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

func invalidateLegacyGitHubManifest(tx *gorm.DB, instance *models.Integration, configuration map[string]any) error {
	owner, changed := configuration["organization"]
	previousOwner, _ := instance.Configuration.Data()["organization"].(string)
	if !changed || owner == previousOwner || (owner == nil && previousOwner == "") {
		return nil
	}
	var metadata githubcommon.Metadata
	if err := mapstructure.Decode(instance.Metadata.Data(), &metadata); err != nil {
		return err
	}
	if metadata.HostedApp || metadata.GitHubApp.ID != 0 || metadata.InstallationID != "" {
		return nil
	}
	if err := instance.DeleteGitHubAppManifestAttempt(tx); err != nil {
		return err
	}
	instance.BrowserAction = nil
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
