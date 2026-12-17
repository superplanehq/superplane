package contexts

import (
	"fmt"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
)

type IntegrationSetupContext struct {
	Integration *models.Integration
}

func NewIntegrationSetupContext(integration *models.Integration) *IntegrationSetupContext {
	return &IntegrationSetupContext{
		Integration: integration,
	}
}

func (c *IntegrationSetupContext) SetStep(step core.SetupStep) error {
	if c.Integration.SetupState != nil {
		return fmt.Errorf("setup state already set")
	}

	c.Integration.SetSetupStep(&step, nil)
	return nil
}
