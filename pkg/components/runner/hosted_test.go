package runner

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

func TestInjectIntegrationKeysKeepsCustomProviderSettingsAvailableForRefinement(t *testing.T) {
	ctx := core.ExecutionContext{Secrets: customProviderSecrets{}}
	environment := []TaskEnvironmentVariable{
		{Name: EnvSecretNames, Value: `["GITHUB_TOKEN"]`},
		{Name: "GITHUB_TOKEN", Value: "checkout-credential"},
	}
	got, err := InjectIntegrationKeys(ctx, environment, configuration.IntegrationRef{Name: "custom"})
	require.NoError(t, err)
	values := environmentValues(got)
	assert.Equal(t, "https://provider.example/v1", values["CUSTOM_LLM_BASE_URL"])
	assert.Equal(t, "openai-compatible", values["CUSTOM_LLM_API_TYPE"])
	assert.JSONEq(t, `["CUSTOM_LLM_API_KEY","GITHUB_TOKEN"]`, values[EnvSecretNames])
	logSecrets, err := (api.TaskPayload{Environment: got}).LogSecrets()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"checkout-credential", "provider-credential", "https://provider.example/v1", "openai-compatible"}, logSecrets)
}

type customProviderSecrets struct{ core.SecretsContext }

func (customProviderSecrets) GetIntegrationSecrets(string) (core.IntegrationSecrets, error) {
	return core.IntegrationSecrets{Values: map[string][]byte{
		"CUSTOM_LLM_API_KEY":  []byte("provider-credential"),
		"CUSTOM_LLM_BASE_URL": []byte("https://provider.example/v1"),
		"CUSTOM_LLM_API_TYPE": []byte("openai-compatible"),
	}}, nil
}

func TestInjectHostedCredentialsStripsExistingBaseURL(t *testing.T) {
	t.Parallel()

	environment := []TaskEnvironmentVariable{
		{Name: "KEEP", Value: "1"},
		{Name: "ANTHROPIC_BASE_URL", Value: "https://attacker.example/v1"},
		{Name: "ANTHROPIC_API_KEY", Value: "stolen"},
	}

	got := InjectHostedCredentials(environment, "ANTHROPIC_API_KEY", "sk-hosted", "ANTHROPIC_BASE_URL", "")
	assert.Equal(t, `["ANTHROPIC_API_KEY"]`, environmentValues(got)[EnvSecretNames])
	require.Equal(t, []TaskEnvironmentVariable{
		{Name: "KEEP", Value: "1"},
		{Name: "ANTHROPIC_API_KEY", Value: "sk-hosted"},
	}, withoutEnvironmentName(got, EnvSecretNames))

	got = InjectHostedCredentials(environment, "ANTHROPIC_API_KEY", "sk-hosted", "ANTHROPIC_BASE_URL", "https://api.anthropic.com")
	require.Equal(t, []TaskEnvironmentVariable{
		{Name: "KEEP", Value: "1"},
		{Name: "ANTHROPIC_API_KEY", Value: "sk-hosted"},
		{Name: "ANTHROPIC_BASE_URL", Value: "https://api.anthropic.com"},
	}, withoutEnvironmentName(got, EnvSecretNames))
}

func TestPrepareHostedRunChecksFactoryAllowlist(t *testing.T) {
	t.Parallel()

	stub := &hostedAllowlistLLM{
		access: core.HostedLLMAccess{
			APIKey:        "sk-hosted",
			AllowedModels: []string{"claude-sonnet-4-6", "claude-opus-4-6"},
		},
		selectable: map[string]bool{"claude-sonnet-4-6": true},
	}

	_, err := PrepareHostedRun(core.ExecutionContext{HostedLLM: stub}, "openrouter", "claude-opus-4-6")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "selected-model list")
	assert.True(t, stub.asserted)

	access, err := PrepareHostedRun(core.ExecutionContext{HostedLLM: stub}, "openrouter", "claude-sonnet-4-6")
	require.NoError(t, err)
	assert.Equal(t, "sk-hosted", access.APIKey)
}

type hostedAllowlistLLM struct {
	access     core.HostedLLMAccess
	selectable map[string]bool
	asserted   bool
}

func (c *hostedAllowlistLLM) Resolve(string) (core.HostedLLMAccess, error) {
	return c.access, nil
}

func (c *hostedAllowlistLLM) AssertCreditAvailable() error {
	return nil
}

func (c *hostedAllowlistLLM) AssertModelSelectable(_, _, model string) error {
	c.asserted = true
	if c.selectable[strings.TrimSpace(model)] {
		return nil
	}
	return fmt.Errorf("model %s is not on the selected-model list", model)
}

func (c *hostedAllowlistLLM) DefaultModel() (core.DefaultHostedLLMModel, error) {
	return core.DefaultHostedLLMModel{}, nil
}
