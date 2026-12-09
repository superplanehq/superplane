package factories

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

func validatePROpenedMembership(tx *gorm.DB, factory *models.Factory, triggers []customAutomationTrigger) error {
	if !slices.ContainsFunc(triggers, func(trigger customAutomationTrigger) bool {
		return trigger.OnlyOrgMembers != nil && *trigger.OnlyOrgMembers
	}) {
		return nil
	}
	return validatePROpenedMembershipWorkspace(tx, factory)
}

func validatePROpenedMembershipWorkspace(tx *gorm.DB, factory *models.Factory) error {
	if factory.OnboardingConfigValue().EffectiveVCSProvider() != models.ProviderGitHub {
		return invalidArgument("Only GitHub organization repositories support this filter.")
	}
	integration, err := findFactoryVCSIntegration(tx, factory, models.ProviderGitHub, errFactoryGitHubNotConnected)
	if errors.Is(err, errFactoryGitHubNotConnected) && !errors.Is(err, errFactoryVCSSetupFailed) {
		return nil
	}
	if err != nil {
		return err
	}
	personalOwner, err := knownPersonalGitHubOwner(tx, integration)
	if err != nil || personalOwner == "" {
		return err
	}
	repositories, err := factory.WorkspaceRepositories(tx)
	if err != nil || len(repositories) == 0 {
		return err
	}
	for _, repository := range repositories {
		owner, _, _ := strings.Cut(repository, "/")
		if !strings.EqualFold(owner, personalOwner) {
			return nil // Mixed or unknown owners are checked on each delivery.
		}
	}
	return invalidArgument(fmt.Sprintf("Personal GitHub repositories do not support this filter: %s. Use a GitHub organization repository or turn off the filter.", strings.Join(repositories, ", ")))
}

func knownPersonalGitHubOwner(tx *gorm.DB, integration *models.Integration) (string, error) {
	properties := contexts.NewIntegrationPropertyStorage(integration)
	if ownerType, _ := properties.GetString(common.PropertyOwnerType); ownerType == common.OwnerTypeUser {
		owner, _ := properties.GetString(common.PropertyOwner)
		return owner, nil
	}
	if integration.Metadata.Data()["hostedApp"] != true {
		return "", nil
	}
	binding, err := models.FindVCSProviderIntegrationBinding(tx, integration.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	installation, err := models.FindVCSProviderInstallation(tx, binding.Provider, binding.InstallationID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if installation.AccountType == "User" {
		return installation.AccountLogin, nil
	}
	return "", nil
}

func describePROpenedMembershipWarning(tx *gorm.DB, canvas *models.Canvas, version *models.CanvasVersion, automation *pb.FactoryCustomAutomation) error {
	for _, trigger := range automation.GetSettings().GetTriggers() {
		if !trigger.GetOnlyOrgMembers() {
			continue
		}
		for _, node := range version.Nodes {
			template, _ := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
			if node.Type != models.NodeTypeTrigger || template["startMode"] != models.FactoryCustomAutomationPROpenedMode {
				continue
			}
			runtime, err := models.FindCanvasNode(tx, canvas.ID, node.ID)
			if err != nil {
				return err
			}
			trigger.OrgMembershipWarning, _ = runtime.Metadata.Data()[models.PROpenedMembershipWarningKey].(string)
			return nil
		}
	}
	return nil
}
