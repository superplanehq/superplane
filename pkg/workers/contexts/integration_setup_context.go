package contexts

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/datatypes"
)

type IntegrationSetupContext struct {
	Integration *models.Integration
}

func NewIntegrationSetupContext(integration *models.Integration) *IntegrationSetupContext {
	return &IntegrationSetupContext{
		Integration: integration,
	}
}

func (c *IntegrationSetupContext) ReplaceStep(step core.SetupStep) {
	setupState := datatypes.NewJSONType(models.SetupState{
		CurrentStep:   &step,
		PreviousSteps: []core.SetupStep{},
	})

	c.Integration.SetupState = &setupState
}
