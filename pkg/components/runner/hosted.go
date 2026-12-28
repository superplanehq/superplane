package runner

import (
	"fmt"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/llm"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

type AgentCredentials struct {
	Source      string                       `mapstructure:"source"`
	Secret      configuration.SecretKeyRef   `mapstructure:"secret"`
	Integration configuration.IntegrationRef `mapstructure:"integration"`
}

func RejectHostedCredentials(credentials AgentCredentials) error {
	if IsHostedCredentials(credentials.Source) {
		return fmt.Errorf("hosted credentials are not supported; use Run SuperPlane Agent")
	}
	return nil
}

func ValidateAgentCredentials(credentials AgentCredentials, integrationRequired bool) error {
	switch credentials.Source {
	case CredentialsSourceSecret:
		if !credentials.Secret.IsSet() {
			return fmt.Errorf("API key is required")
		}
		return nil
	case CredentialsSourceIntegration:
		if !integrationRequired {
			return fmt.Errorf("invalid credentials source: %s", credentials.Source)
		}
		if !credentials.Integration.IsSet() {
			return fmt.Errorf("integration is required")
		}
		return nil
	case CredentialsSourceHosted:
		return nil
	default:
		return fmt.Errorf("invalid credentials source: %s", credentials.Source)
	}
}

func InjectSecretAPIKey(ctx core.ExecutionContext, environment []TaskEnvironmentVariable, envName string, secret configuration.SecretKeyRef) ([]TaskEnvironmentVariable, error) {
	apiKey, err := ctx.Secrets.GetKey(secret.Secret, secret.Key)
	if err != nil {
		return nil, fmt.Errorf("resolve API key: %w", err)
	}
	environment = append(environment, TaskEnvironmentVariable{Name: envName, Value: string(apiKey)})
	return markSecretEnvironment(environment, envName), nil
}

func InjectIntegrationKeys(ctx core.ExecutionContext, environment []TaskEnvironmentVariable, integration configuration.IntegrationRef) ([]TaskEnvironmentVariable, error) {
	secrets, err := ctx.Secrets.GetIntegrationSecrets(integration.Name)
	if err != nil {
		return nil, fmt.Errorf("resolve integration: %w", err)
	}
	names := make([]string, 0, len(secrets.Values))
	for name, value := range secrets.Values {
		environment = append(environment, TaskEnvironmentVariable{Name: name, Value: string(value)})
		if !api.IsCustomLLMProviderSetting(name) {
			names = append(names, name)
		}
	}
	return markSecretEnvironment(environment, names...), nil
}

func PrepareHostedRun(ctx core.ExecutionContext, provider, model string) (core.HostedLLMAccess, error) {
	if provider != models.UsageProviderOpenRouter {
		return core.HostedLLMAccess{}, fmt.Errorf("hosted provider %s does not support per-run credentials", provider)
	}
	if ctx.HostedLLM == nil {
		return core.HostedLLMAccess{}, fmt.Errorf("hosted credentials are not available")
	}
	if err := ctx.HostedLLM.AssertCreditAvailable(); err != nil {
		return core.HostedLLMAccess{}, err
	}
	if strings.TrimSpace(model) == "" {
		return core.HostedLLMAccess{}, fmt.Errorf("model is required for SuperPlane-hosted credentials")
	}
	if err := ctx.HostedLLM.AssertModelSelectable(provider, "hosted", model); err != nil {
		return core.HostedLLMAccess{}, err
	}
	access, err := ctx.HostedLLM.Resolve(provider)
	if err != nil {
		return core.HostedLLMAccess{}, err
	}
	if !access.AllowsModel(model) {
		return core.HostedLLMAccess{}, fmt.Errorf("model %s is not on the SuperPlane-hosted allowlist", model)
	}
	if err := llm.ValidateBaseURL(access.BaseURL); err != nil {
		return core.HostedLLMAccess{}, err
	}
	return access, nil
}

func InjectHostedAPIKey(environment []TaskEnvironmentVariable, envName, apiKey string, extra ...TaskEnvironmentVariable) []TaskEnvironmentVariable {
	environment = dropEnvironmentNames(environment, envName)
	environment = append(environment, TaskEnvironmentVariable{Name: envName, Value: apiKey})
	return markSecretEnvironment(append(environment, extra...), envName)
}

func InjectHostedCredentials(environment []TaskEnvironmentVariable, apiKeyEnv, apiKey, baseURLEnv, baseURL string) []TaskEnvironmentVariable {
	environment = dropEnvironmentNames(environment, apiKeyEnv, baseURLEnv)
	extra := []TaskEnvironmentVariable{}
	if trimmed := strings.TrimSpace(baseURL); trimmed != "" {
		extra = append(extra, TaskEnvironmentVariable{Name: baseURLEnv, Value: strings.TrimRight(trimmed, "/")})
	}
	return InjectHostedAPIKey(environment, apiKeyEnv, apiKey, extra...)
}

func dropEnvironmentNames(environment []TaskEnvironmentVariable, names ...string) []TaskEnvironmentVariable {
	deny := make(map[string]struct{}, len(names))
	for _, name := range names {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			deny[trimmed] = struct{}{}
		}
	}
	if len(deny) == 0 {
		return environment
	}

	kept := make([]TaskEnvironmentVariable, 0, len(environment))
	for _, variable := range environment {
		if _, drop := deny[variable.Name]; drop {
			continue
		}
		kept = append(kept, variable)
	}
	return kept
}
