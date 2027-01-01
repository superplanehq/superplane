package organizations

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	"github.com/superplanehq/superplane/pkg/integrations/sentry"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/oidc"
	configpb "github.com/superplanehq/superplane/pkg/protos/configuration"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func CreateIntegration(
	ctx context.Context,
	registry *registry.Registry,
	oidcProvider oidc.Provider,
	baseURL string,
	webhooksBaseURL string,
	orgID string,
	integrationName, name string,
	appConfig *structpb.Struct,
	permissionCheckers ...authorization.PermissionChecker,
) (*pb.CreateIntegrationResponse, error) {
	integration, err := registry.GetIntegration(integrationName)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(nil, fmt.Sprintf("integration %s not found", integrationName))
	}

	org, err := resolveOrganizationID(ctx, orgID)
	if err != nil {
		return nil, err
	}
	orgID = org.String()

	if integrationName == models.CustomLLMAppName {
		if err := ensureBYOKAccess(database.DB(ctx), org, models.UsageProviderCustom, "failed to read model access"); err != nil {
			return nil, err
		}
	}

	//
	// Check if an integration with this name already exists in the organization
	//
	_, err = models.FindIntegrationByName(database.Conn(), org, name)
	if err == nil {
		return nil, grpcerrors.AlreadyExists(nil, fmt.Sprintf("an integration with the name %s already exists in this organization", name))
	}

	//
	// We must encrypt the sensitive configuration fields before storing
	//
	integrationID := uuid.New()
	integrationLogger := logging.ForIntegration(models.Integration{
		ID:      integrationID,
		AppName: integrationName,
	})

	configMap := configurationMap(appConfig)
	if github.PreferHostedInstall(orgID, integrationName, configMap) {
		return nil, grpcerrors.FailedPrecondition(nil, "select a repository to connect the public GitHub App")
	}

	//
	// If the integration and organization support the new flow, use it.
	// Public GitHub App install skips the wizard and uses Sync instead.
	// privateApp opts out of hosted install. The wizard still needs
	// new_integration_setup_flow.
	//
	if usesSetupWizard(registry, org, integrationName, configMap) {
		var configuration map[string]any
		if integrationName == "github" {
			var err error
			configuration, err = github.WizardCreateConfiguration(org, configMap, registry.HTTPContext().ForRequest(ctx))
			if err != nil {
				if isGitHubEnterpriseClientError(err) {
					return nil, err
				}
				return nil, grpcerrors.InvalidArgument(err, err.Error())
			}
		}
		newIntegration, err := models.CreateIntegration(integrationID, org, integrationName, name, configuration)
		if err != nil {
			integrationLogger.WithError(err).Error("failed to create integration")
			return nil, grpcerrors.Internal(err, "failed to create integration")
		}

		setupProvider, err := registry.GetSetupProvider(integrationName)
		if err != nil {
			return nil, grpcerrors.Internal(err, "failed to get setup provider")
		}

		return setupIntegration(ctx, registry, setupProvider, newIntegration)
	}

	//
	// Otherwise, use the old flow.
	//
	if integrationName == "github" && authentication.BrowserAccountID(ctx) != uuid.Nil {
		if len(permissionCheckers) != 1 || permissionCheckers[0] == nil {
			return nil, grpcerrors.Internal(nil, "Could not verify GitHub App setup permission.")
		}
		if err := authorizeLegacyGitHubAppSetup(ctx, permissionCheckers[0], org); err != nil {
			return nil, err
		}
	}
	configuration, err := encryptConfigurationIfNeeded(ctx, registry, integration, configMap, integrationID, nil)
	if err != nil {
		integrationLogger.WithError(err).Error("failed to encrypt sensitive configuration")
		return nil, grpcerrors.Internal(err, "failed to encrypt sensitive configuration")
	}

	newIntegration := models.NewIntegration(integrationID, org, integrationName, name, configuration)
	if !requiresVerifiedAPIKey(integrationName) {
		newIntegration, err = models.CreateIntegration(integrationID, org, integrationName, name, configuration)
		if err != nil {
			integrationLogger.WithError(err).Error("failed to create integration")
			return nil, grpcerrors.Internal(err, "failed to create integration")
		}
	}

	userID, _ := authentication.GetUserIdFromMetadata(ctx)
	return syncIntegration(ctx, registry, baseURL, webhooksBaseURL, oidcProvider, orgID, newIntegration, integration, userID)
}

func authorizeLegacyGitHubAppSetup(ctx context.Context, auth authorization.PermissionChecker, orgID uuid.UUID) error {
	const denied = "You need permission to update integrations to set up a GitHub App."
	member, err := models.FindActiveHumanUserByAccountAndOrganization(database.DB(ctx), orgID, authentication.BrowserAccountID(ctx))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return grpcerrors.PermissionDenied(nil, denied)
	}
	if err != nil {
		return grpcerrors.Internal(err, "Could not verify GitHub App setup permission.")
	}
	allowed, err := auth.CheckOrganizationPermission(ctx, member.ID.String(), orgID.String(), "integrations", "update")
	if err != nil {
		return grpcerrors.Internal(err, "Could not verify GitHub App setup permission.")
	}
	if !allowed {
		return grpcerrors.PermissionDenied(nil, denied)
	}
	return nil
}

// These providers verify credentials without writing setup state or secrets.
func requiresVerifiedAPIKey(integrationName string) bool {
	return integrationName == "claude" || integrationName == "openai"
}

func usesSetupWizard(reg *registry.Registry, orgID uuid.UUID, integrationName string, config map[string]any) bool {
	if sentry.PreferHostedInstall(integrationName, config) {
		return false
	}
	if integrationName == "github" && github.HostRequiresPrivateApp(config) {
		return true
	}
	return reg.UseNewSetupFlow(orgID, integrationName)
}

func isGitHubEnterpriseClientError(err error) bool {
	code := grpcerrors.Code(err)
	return code == codes.PermissionDenied || code == codes.FailedPrecondition
}

func allCapabilities(setupProvider core.IntegrationSetupProvider) []core.Capability {
	capabilities := []core.Capability{}
	for _, group := range setupProvider.CapabilityGroups() {
		capabilities = append(capabilities, group.Capabilities...)
	}
	return capabilities
}

func setupIntegration(ctx context.Context, registry *registry.Registry, setupProvider core.IntegrationSetupProvider, newIntegration *models.Integration) (*pb.CreateIntegrationResponse, error) {
	logrus.Infof("setting up integration %s", newIntegration.ID)

	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		capabilityCtx := contexts.NewCapabilityContext(allCapabilities(setupProvider), newIntegration.Capabilities)
		logging.ForIntegration(*newIntegration).WithField("source", "integration_create_first_step").Info("Integration operation may write secrets")
		firstStep := setupProvider.FirstStep(core.SetupStepContext{
			IntegrationID:  newIntegration.ID,
			OrganizationID: newIntegration.OrganizationID.String(),
			HTTP:           registry.HTTPContextInTransaction(tx),
			Properties:     contexts.NewIntegrationPropertyStorage(newIntegration),
			Capabilities:   capabilityCtx,
			Secrets:        contexts.NewIntegrationSecretStorage(tx, registry.Encryptor, newIntegration),
			Configuration:  newIntegration.Configuration.Data(),
		})

		setupState := datatypes.NewJSONType(models.SetupState{
			CurrentStep:   &firstStep,
			PreviousSteps: []core.SetupStep{},
		})

		newIntegration.SetupState = &setupState
		newIntegration.Capabilities = capabilityCtx.States()
		return tx.Save(newIntegration).Error
	})

	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to setup integration next setup step")
	}

	proto, err := serializeIntegration(ctx, database.DB(ctx), registry, newIntegration, nil)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to serialize integration")
	}

	return &pb.CreateIntegrationResponse{Integration: proto}, nil
}

func syncIntegration(
	ctx context.Context,
	registry *registry.Registry,
	baseURL string,
	webhooksBaseURL string,
	oidcProvider oidc.Provider,
	orgID string,
	newIntegration *models.Integration,
	integrationImpl core.Integration,
	actorUserID string,
) (*pb.CreateIntegrationResponse, error) {
	logrus.Infof("syncing integration %s", newIntegration.ID)

	sentry.EnableHostedInstallBind(registry.Encryptor)

	db := database.DB(ctx)
	syncAndSave := func(db *gorm.DB, httpCtx core.HTTPContext) error {
		integrationCtx := contexts.NewIntegrationContext(
			db,
			nil,
			newIntegration,
			registry.Encryptor,
			registry,
			nil,
		)

		logging.ForIntegration(*newIntegration).WithField("source", "integration_create_sync").Info("Integration operation may write secrets")
		network := registry.HTTPContext()
		syncErr := integrationImpl.Sync(core.SyncContext{
			Context:          ctx,
			Logger:           logging.ForIntegration(*newIntegration),
			HTTP:             httpCtx,
			DialTCP:          network.DialTCP,
			Integration:      integrationCtx,
			Configuration:    newIntegration.Configuration.Data(),
			BaseURL:          baseURL,
			WebhooksBaseURL:  webhooksBaseURL,
			OrganizationID:   orgID,
			ActorUserID:      actorUserID,
			BrowserAccountID: authentication.BrowserAccountID(ctx),
			OIDC:             oidcProvider,
		})
		if syncErr != nil && requiresVerifiedAPIKey(newIntegration.AppName) {
			return grpcerrors.InvalidArgument(syncErr, "Unable to verify the API key. Check the key and try again.")
		}
		if newIntegration.AppName != "github" {
			if err := db.Save(newIntegration).Error; err != nil {
				return grpcerrors.Internal(err, "failed to save integration after sync")
			}
			if syncErr == nil {
				return nil
			}
		}

		if syncErr != nil {
			newIntegration.SetErrorState(syncErr.Error())
		}
		if err := db.Save(newIntegration).Error; err != nil {
			return grpcerrors.Internal(err, "failed to save integration after sync")
		}
		return nil
	}

	var err error
	if newIntegration.AppName == "github" {
		err = db.Transaction(func(tx *gorm.DB) error {
			fresh, err := models.LockActiveIntegration(tx, newIntegration.OrganizationID, newIntegration.ID)
			if err != nil {
				return grpcerrors.Internal(err, "failed to lock integration for setup")
			}
			newIntegration = fresh
			return syncAndSave(tx, registry.HTTPContextInTransaction(tx))
		})
	} else {
		err = syncAndSave(db, registry.HTTPContext().ForRequest(ctx))
	}
	if err != nil {
		return nil, err
	}

	proto, err := serializeIntegration(ctx, db, registry, newIntegration, nil)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to serialize integration")
	}

	return &pb.CreateIntegrationResponse{
		Integration: proto,
	}, nil
}

func serializeIntegration(ctx context.Context, db *gorm.DB, registry *registry.Registry, instance *models.Integration, nodeRefs []models.CanvasNodeReference) (*pb.Integration, error) {
	integration, err := registry.GetIntegration(instance.AppName)
	if err != nil {
		return nil, err
	}

	//
	// We do not return sensitive values when serializing integrations.
	//
	config, err := structpb.NewStruct(sanitizeConfigurationIfNeeded(integration, instance.Configuration.Data()))
	if err != nil {
		return nil, err
	}

	metadataMap := instance.Metadata.Data()
	if metadataMap == nil {
		metadataMap = map[string]any{}
	}

	metadata, err := structpb.NewStruct(metadataMap)
	if err != nil {
		return nil, err
	}

	proto := &pb.Integration{
		Metadata: &pb.Integration_Metadata{
			Id:              instance.ID.String(),
			Name:            instance.InstallationName,
			IntegrationName: instance.AppName,
		},
		Spec: &pb.Integration_Spec{
			Configuration: config,
		},
		Status: &pb.Integration_Status{
			State:            instance.State,
			StateDescription: instance.StateDescription,
			Metadata:         metadata,
			UsedIn:           []*pb.Integration_NodeRef{},
			Capabilities:     serializeCapabilities(registry, instance),
			LegacySetup:      instance.IsLegacy(),
		},
	}

	if err := serializeBrowserAction(ctx, db, registry, instance, proto.Status); err != nil {
		return nil, err
	}

	for _, nodeRef := range nodeRefs {
		proto.Status.UsedIn = append(proto.Status.UsedIn, &pb.Integration_NodeRef{
			CanvasId:   nodeRef.CanvasID.String(),
			CanvasName: nodeRef.CanvasName,
			NodeId:     nodeRef.NodeID,
			NodeName:   nodeRef.NodeName,
			Component:  nodeRef.ComponentName(),
		})
	}

	if instance.SetupState != nil {
		state := instance.SetupState.Data()
		proto.Status.SetupState = &pb.Integration_SetupState{
			PreviousSteps: []*pb.Integration_SetupStepDefinition{},
		}

		if state.CurrentStep != nil {
			proto.Status.SetupState.CurrentStep = serializeStep(*state.CurrentStep)
		}

		for _, step := range state.PreviousSteps {
			proto.Status.SetupState.PreviousSteps = append(proto.Status.SetupState.PreviousSteps, serializeStep(step))
		}
	}

	for _, property := range instance.Properties {
		proto.Status.Properties = append(proto.Status.Properties, &pb.Integration_Property{
			Name:        property.Name,
			Label:       property.Label,
			Description: property.Description,
			Type:        string(property.Type),
			Value:       integrationParameterValueToString(property.Value),
			Editable:    property.Editable,
		})
	}

	secrets, err := models.ListIntegrationSecretsInTransaction(db, instance.ID)
	if err != nil {
		return nil, err
	}
	for _, secret := range secrets {
		proto.Status.Secrets = append(proto.Status.Secrets, &pb.Integration_Secret{
			Name:        secret.Name,
			Label:       secret.Label,
			Description: secret.Description,
			Editable:    secret.Editable,
		})
	}

	appendHostedGitHubInstallationURL(instance, proto)

	return proto, nil
}

func serializeBrowserAction(ctx context.Context, db *gorm.DB, registry *registry.Registry, instance *models.Integration, status *pb.Integration_Status) error {
	if instance.BrowserAction != nil {
		action := instance.BrowserAction.Data()
		status.BrowserAction = &pb.BrowserAction{
			OpenInNewTab: action.OpenInNewTab,
			Description:  action.Description,
			Url:          action.URL,
			Method:       action.Method,
			FormFields:   action.FormFields,
		}
	}
	if instance.AppName != "github" || !instance.IsLegacy() {
		return nil
	}

	config, creationPending := github.PendingLegacyManifestConfiguration(instance, contexts.NewIntegrationContext(db, nil, instance, registry.Encryptor, registry, nil))
	action := status.BrowserAction
	if !creationPending && action.GetMethod() != http.MethodPost {
		return nil
	}

	// Older creation forms also stored their state in metadata. Installation uses its own state.
	delete(status.Metadata.Fields, "state")
	status.BrowserAction = nil
	if !creationPending {
		return nil
	}
	if err := restoreLiveGitHubManifestAction(ctx, db, instance.ID, action, status); err != nil {
		return err
	}
	if status.BrowserAction == nil {
		httpCtx := registry.HTTPContextInTransaction(db)
		status.GithubAppSetupRestartNeeded = github.CheckLegacyManifestEligibility(httpCtx, instance.OrganizationID.String(), config) == nil
	}
	return nil
}

func restoreLiveGitHubManifestAction(ctx context.Context, db *gorm.DB, integrationID uuid.UUID, action *pb.BrowserAction, status *pb.Integration_Status) error {
	accountID := authentication.BrowserAccountID(ctx)
	if accountID == uuid.Nil || action.GetMethod() != http.MethodPost || action.GetUrl() == "" || action.FormFields["manifest"] == "" {
		return nil
	}

	attempt, err := models.FindGitHubAppManifestAttempt(db, integrationID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if attempt.AccountID == accountID && attempt.ExpiresAt.After(time.Now()) &&
		attempt.CreationState != "" && action.FormFields["state"] == attempt.CreationState {
		action.ExpiresAt = timestamppb.New(attempt.ExpiresAt)
		status.BrowserAction = action
	}
	return nil
}

func integrationParameterValueToString(value any) string {
	if value == nil {
		return ""
	}
	if s, ok := value.(string); ok {
		return s
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(encoded)
}

func serializeStep(step core.SetupStep) *pb.Integration_SetupStepDefinition {
	def := &pb.Integration_SetupStepDefinition{
		Type:         serializeStepType(step.Type),
		Name:         step.Name,
		Label:        step.Label,
		Instructions: step.Instructions,
		Inputs:       []*configpb.Field{},
	}

	for _, input := range step.Inputs {
		def.Inputs = append(def.Inputs, actions.ConfigurationFieldToProto(input))
	}

	if step.RedirectPrompt != nil {
		def.RedirectPrompt = &pb.Integration_SetupStepDefinition_RedirectPrompt{
			Url:        step.RedirectPrompt.URL,
			Method:     step.RedirectPrompt.Method,
			FormFields: step.RedirectPrompt.FormData,
		}
	}

	if len(step.Capabilities) > 0 {
		def.Capabilities = step.Capabilities
	}

	return def
}

func serializeStepType(stepType core.SetupStepType) pb.Integration_SetupStepDefinition_Type {
	switch stepType {
	case core.SetupStepTypeInputs:
		return pb.Integration_SetupStepDefinition_INPUTS
	case core.SetupStepTypeRedirectPrompt:
		return pb.Integration_SetupStepDefinition_REDIRECT_PROMPT
	case core.SetupStepTypeCapabilitySelection:
		return pb.Integration_SetupStepDefinition_CAPABILITY_SELECTION
	case core.SetupStepTypeDone:
		return pb.Integration_SetupStepDefinition_DONE
	default:
		return pb.Integration_SetupStepDefinition_UNKNOWN
	}
}

func serializeCapabilities(registry *registry.Registry, integration *models.Integration) []*pb.Integration_CapabilityState {
	setupProvider, err := registry.GetSetupProvider(integration.AppName)

	//
	// If this is a legacy integration, all components are enabled.
	//
	if err != nil {
		impl, err := registry.GetIntegration(integration.AppName)
		if err != nil {
			return []*pb.Integration_CapabilityState{}
		}

		return serializeLegacyCapabilities(impl)
	}

	//
	// Otherwise, we use the capability states in the database.
	//
	capabilities := []core.Capability{}
	for _, group := range setupProvider.CapabilityGroups() {
		capabilities = append(capabilities, group.Capabilities...)
	}
	protos := []*pb.Integration_CapabilityState{}
	for _, capability := range integration.Capabilities {
		protos = append(protos, &pb.Integration_CapabilityState{
			Name:  capability.Name,
			State: CapabilityStateToProto(capability.State),
		})
	}

	return protos
}

func serializeLegacyCapabilities(integration core.Integration) []*pb.Integration_CapabilityState {
	protos := []*pb.Integration_CapabilityState{}

	for _, action := range integration.Actions() {
		protos = append(protos, &pb.Integration_CapabilityState{
			Name:  action.Name(),
			State: pb.Integration_CapabilityState_STATE_ENABLED,
		})
	}

	for _, trigger := range integration.Triggers() {
		protos = append(protos, &pb.Integration_CapabilityState{
			Name:  trigger.Name(),
			State: pb.Integration_CapabilityState_STATE_ENABLED,
		})
	}

	return protos
}

func ProtoToCapabilityState(s pb.Integration_CapabilityState_State) core.IntegrationCapabilityState {
	switch s {
	case pb.Integration_CapabilityState_STATE_ENABLED:
		return core.IntegrationCapabilityStateEnabled
	case pb.Integration_CapabilityState_STATE_DISABLED:
		return core.IntegrationCapabilityStateDisabled
	case pb.Integration_CapabilityState_STATE_REQUESTED:
		return core.IntegrationCapabilityStateRequested
	case pb.Integration_CapabilityState_STATE_AVAILABLE:
		return core.IntegrationCapabilityStateAvailable
	}
	return core.IntegrationCapabilityStateUnavailable
}

func CapabilityStateToProto(t core.IntegrationCapabilityState) pb.Integration_CapabilityState_State {
	switch t {
	case core.IntegrationCapabilityStateEnabled:
		return pb.Integration_CapabilityState_STATE_ENABLED
	case core.IntegrationCapabilityStateDisabled:
		return pb.Integration_CapabilityState_STATE_DISABLED
	case core.IntegrationCapabilityStateRequested:
		return pb.Integration_CapabilityState_STATE_REQUESTED
	case core.IntegrationCapabilityStateAvailable:
		return pb.Integration_CapabilityState_STATE_AVAILABLE
	}
	return pb.Integration_CapabilityState_STATE_UNAVAILABLE
}

func isClearedSensitiveValue(value any) bool {
	if value == nil {
		return true
	}

	s, ok := value.(string)
	return ok && s == ""
}

func encryptConfigurationIfNeeded(ctx context.Context, registry *registry.Registry, integration core.Integration, config map[string]any, installationID uuid.UUID, existingConfig map[string]any) (map[string]any, error) {
	result := maps.Clone(config)

	for _, field := range integration.Configuration() {
		if !field.Sensitive {
			continue
		}

		value, exists := config[field.Name]
		if !exists {
			continue
		}

		if isClearedSensitiveValue(value) {
			delete(result, field.Name)
			delete(existingConfig, field.Name)
			continue
		}

		s, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("sensitive field %s must be a string", field.Name)
		}

		//
		// If the value is not <redacted>, encrypt it, since it's new.
		//
		if s != "<redacted>" {
			encrypted, err := registry.Encryptor.Encrypt(ctx, []byte(s), []byte(installationID.String()))
			if err != nil {
				return nil, fmt.Errorf("failed to encrypt field %s: %v", field.Name, err)
			}

			result[field.Name] = base64.StdEncoding.EncodeToString(encrypted)
			continue
		}

		//
		// If <redacted> is used, just preserve the existing value.
		//
		if existingConfig == nil {
			continue
		}

		v, exists := existingConfig[field.Name]
		if exists {
			result[field.Name] = v
		}
	}

	return result, nil
}

func sanitizeConfigurationIfNeeded(integration core.Integration, config map[string]any) map[string]any {
	sanitized := maps.Clone(config)

	for _, field := range integration.Configuration() {
		if !field.Sensitive {
			continue
		}

		_, exists := config[field.Name]
		if !exists {
			continue
		}

		sanitized[field.Name] = "<redacted>"
	}

	return sanitized
}

func configurationMap(appConfig *structpb.Struct) map[string]any {
	if appConfig == nil {
		return map[string]any{}
	}
	return appConfig.AsMap()
}
