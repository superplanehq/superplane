package factories

import (
	"errors"
	"slices"

	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func validatePROpenedRepositoryAccess(tx *gorm.DB, factory *models.Factory, triggers []customAutomationTrigger) error {
	if !slices.ContainsFunc(triggers, func(trigger customAutomationTrigger) bool {
		return trigger.OnlyOrgMembers != nil && *trigger.OnlyOrgMembers
	}) {
		return nil
	}
	return validatePROpenedRepositoryAccessWorkspace(tx, factory)
}

func validatePROpenedRepositoryAccessWorkspace(tx *gorm.DB, factory *models.Factory) error {
	if factory.OnboardingConfigValue().EffectiveVCSProvider() != models.ProviderGitHub {
		return invalidArgument("Only GitHub repositories support this filter.")
	}
	_, err := findFactoryVCSIntegration(tx, factory, models.ProviderGitHub, errFactoryGitHubNotConnected)
	if errors.Is(err, errFactoryGitHubNotConnected) && !errors.Is(err, errFactoryVCSSetupFailed) {
		return nil
	}
	return err
}

func describePROpenedAccessWarning(tx *gorm.DB, canvas *models.Canvas, version *models.CanvasVersion, automation *pb.FactoryCustomAutomation) error {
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
