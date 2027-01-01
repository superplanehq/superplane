package factories

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/models"
)

func TestValidateFactoryAssistantRejectsAnUnknownModel(t *testing.T) {
	diagnostic := validateFactoryAssistant(&factoryAssistantBlock{Model: "not a model"})
	require.NotNil(t, diagnostic)
	assert.Equal(t, "assistant.model", diagnostic.Field)
	assert.Equal(t, "assistant.model", diagnostic.Path)

	known := models.FormatHostedLLMModelKey(models.UsageProviderAnthropic, "claude-sonnet-4-6")
	assert.Nil(t, validateFactoryAssistant(&factoryAssistantBlock{Agent: "claude", Model: known}))
	assert.Nil(t, validateFactoryAssistant(&factoryAssistantBlock{Agent: "claude"}))
}

func TestCompareFactoryConfigurationShowsAnAssistantOnlyChange(t *testing.T) {
	factory := &models.Factory{Name: "Ship"}
	target := &factoryConfigurationTarget{factory: factory, reads: &factoryAutomationReadInputs{}}
	manifest := &factoryConfigurationManifest{
		Name:      "Ship",
		Assistant: &factoryAssistantBlock{Agent: "claude", Instructions: "Be brief."},
	}

	changes := compareFactoryConfiguration(target, manifest)
	require.Len(t, changes, 1)
	assert.Equal(t, "assistant", changes[0].GetFieldPath())
	assert.Contains(t, changes[0].GetRequestedValue(), "Be brief.")

	fallback := loadFactoryAssistant(factory)
	assert.Nil(t, fallback)
}
