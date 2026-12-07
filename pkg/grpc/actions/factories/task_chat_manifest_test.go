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
