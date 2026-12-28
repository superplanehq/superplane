package organizations

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/mitchellh/mapstructure"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

var (
	legacyGitHubAppSecretNames = []string{common.GitHubAppPEM, common.GitHubAppWebhookSecret, common.GitHubAppClientSecret}
	wizardGitHubAppSecretNames = []string{common.SecretAppPEM, common.SecretAppWebhookSecret, common.SecretAppClientSecret}
)

func hasPendingGitHubAppCreationPrompt(instance *models.Integration) bool {
	if instance.AppName != models.ProviderGitHub || instance.State != models.IntegrationStatePending || hostedGitHubIntegration(instance) {
		return false
	}
	if instance.IsLegacy() {
		return instance.BrowserAction != nil && instance.BrowserAction.Data().Method == "POST"
	}
	if instance.SetupState == nil {
		return false
	}
	step := instance.SetupState.Data().CurrentStep
	return step != nil && step.Name == github.SetupStepCreateApp
}

// savedGitHubAppInstallURL recovers the install link for a pending creation prompt.
func savedGitHubAppInstallURL(instance *models.Integration) string {
	host := common.HostFromModel(instance)
	if instance.IsLegacy() {
		var metadata common.Metadata
		if err := mapstructure.Decode(instance.Metadata.Data(), &metadata); err != nil {
			return ""
		}
		if metadata.InstallationID != "" || metadata.GitHubApp.ID <= 0 || strings.TrimSpace(metadata.GitHubApp.Slug) == "" || strings.TrimSpace(metadata.State) == "" {
			return ""
		}
		return host.InstallAppURLForOwner(metadata.Owner, metadata.GitHubApp.Slug, metadata.State)
	}
	properties := contexts.NewIntegrationPropertyStorage(instance)
	rawID, _ := properties.GetString(common.PropertyAppID)
	id, _ := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	slug, _ := properties.GetString(common.PropertyAppSlug)
	state, _ := properties.GetString(common.PropertyAppState)
	installationID, _ := properties.GetString(common.PropertyAppInstallationID)
	if id <= 0 || strings.TrimSpace(slug) == "" || strings.TrimSpace(state) == "" || installationID != "" {
		return ""
	}
	owner, _ := properties.GetString(common.PropertyOwner)
	return host.InstallAppURLForOwner(owner, slug, state)
}

func replaceSavedGitHubAppCreationPrompt(reg *registry.Registry, instance *models.Integration, status *pb.Integration_Status, secrets []models.IntegrationSecret) {
	if !hasPendingGitHubAppCreationPrompt(instance) {
		return
	}
	installURL := savedGitHubAppInstallURL(instance)
	if installURL == "" && !hasAnyGitHubAppSecret(secrets) {
		return
	}
	if installURL == "" || !hasSavedGitHubAppCredentials(reg, instance, secrets) {
		status.State = models.IntegrationStateError
		status.StateDescription = "GitHub App credentials are incomplete. Remove this integration. Set up a new GitHub integration."
		status.BrowserAction = nil
		if !instance.IsLegacy() {
			status.SetupState = &pb.Integration_SetupState{CurrentStep: serializeStep(core.SetupStep{
				Type:         core.SetupStepTypeRedirectPrompt,
				Name:         github.SetupStepInstallApp,
				Label:        "GitHub App setup is incomplete",
				Instructions: status.StateDescription,
			})}
		}
		return
	}
	step := github.AppInstallStep(installURL)
	if instance.IsLegacy() {
		status.BrowserAction = &pb.BrowserAction{Description: step.Label, Url: installURL, Method: "GET"}
		return
	}
	status.SetupState = &pb.Integration_SetupState{CurrentStep: serializeStep(*step)}
}

func hasAnyGitHubAppSecret(secrets []models.IntegrationSecret) bool {
	return slices.ContainsFunc(secrets, func(secret models.IntegrationSecret) bool {
		return slices.Contains(legacyGitHubAppSecretNames, secret.Name) || slices.Contains(wizardGitHubAppSecretNames, secret.Name)
	})
}

func hasSavedGitHubAppCredentials(reg *registry.Registry, instance *models.Integration, secrets []models.IntegrationSecret) bool {
	required := wizardGitHubAppSecretNames
	if instance.IsLegacy() {
		required = legacyGitHubAppSecretNames
	}
	encryptor := encryption.ForDB(database.Conn(), reg.Encryptor)
	for _, name := range required {
		index := slices.IndexFunc(secrets, func(secret models.IntegrationSecret) bool { return secret.Name == name })
		if index < 0 {
			return false
		}
		value, err := encryptor.Decrypt(context.Background(), secrets[index].Value, []byte(instance.ID.String()))
		if err != nil || strings.TrimSpace(string(value)) == "" {
			return false
		}
	}
	return true
}

func appendHostedGitHubInstallationURL(instance *models.Integration, proto *pb.Integration) {
	if !hostedGitHubIntegration(instance) {
		return
	}
	for _, property := range proto.Status.Properties {
		if property.Name == common.PropertyAppInstallationURL && strings.TrimSpace(property.Value) != "" {
			return
		}
	}

	installationURL, err := common.HostedInstallationSettingsURL(database.Conn(), instance.ID)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Errorf("failed to load GitHub App installation URL for integration %s: %v", instance.ID, err)
		}
		return
	}
	if installationURL == "" {
		return
	}

	proto.Status.Properties = append(proto.Status.Properties, &pb.Integration_Property{
		Name:        common.PropertyAppInstallationURL,
		Label:       "GitHub App Installation URL",
		Description: "Open this GitHub App installation in GitHub.",
		Type:        string(core.IntegrationPropertyTypeString),
		Value:       installationURL,
		Editable:    false,
	})
}

func hostedGitHubIntegration(instance *models.Integration) bool {
	if instance == nil || instance.AppName != models.ProviderGitHub {
		return false
	}
	metadata := instance.Metadata.Data()
	hosted, _ := metadata["hostedApp"].(bool)
	return hosted
}
