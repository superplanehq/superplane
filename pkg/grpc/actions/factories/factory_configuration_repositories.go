package factories

import (
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// Keep the workspace defaults and context repository settings in the plan token.
type factoryConfigurationRepositories struct {
	Workspace     models.FactoryOnboardingConfig
	Additional    []factoryConfigurationContextRepository
	FirstApplyVCS *configurationIntegrationState `json:",omitempty"`
}

type factoryConfigurationContextRepository struct {
	Config  models.FactoryAgentResourceConfig
	Enabled bool
}

func loadFactoryConfigurationRepositories(tx *gorm.DB, target *factoryConfigurationTarget) error {
	resources, err := target.factory.ListContextRepos(tx)
	if err != nil {
		return err
	}
	repositories := &factoryConfigurationRepositories{Workspace: target.factory.OnboardingConfigValue()}
	for _, resource := range resources {
		repositories.Additional = append(repositories.Additional, factoryConfigurationContextRepository{
			Config: resource.Config.Data().NormalizedContextRepo(), Enabled: resource.Enabled,
		})
	}
	target.repositories = repositories
	return nil
}
