package agent

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/bedrock"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

var refinementCredentialName = regexp.MustCompile(`(?i)api[_-]?key|token|secret|password|credential|private[_-]?key`)

func refinementTaskEnvironment(variables []api.EnvironmentVariable) (checkout, agent []api.EnvironmentVariable, err error) {
	const secretNames = "SUPERPLANE_SECRET_ENV_NAMES"
	var secrets []string
	for _, variable := range variables {
		if variable.Name == secretNames && json.Unmarshal([]byte(variable.Value), &secrets) != nil {
			return nil, nil, errors.New("invalid refinement secret names")
		}
	}
	for _, variable := range variables {
		switch variable.Name {
		case "GITHUB_TOKEN", "GH_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "SUPERPLANE_GITHUB_CONTEXT_TOKEN", "BITBUCKET_TOKEN", "BITBUCKET_GIT_USERNAME", "BITBUCKET_EMAIL":
			checkout = append(checkout, variable)
		case "OPENAI_API_KEY", "CODEX_API_KEY", "OPENROUTER_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CUSTOM_LLM_API_KEY", bedrock.KeyEnv, bedrock.RegionEnv, tokenFileEnvironment, api.ClaudeSubscriptionProxyEnvironment, api.CursorSubscriptionProxyEnvironment, api.CodexSubscriptionTokenEnvironment, api.CodexRefreshTokenURLEnvironment:
			agent = append(agent, variable)
		case "GITHUB_SERVER_URL", "GITHUB_API_URL", "GITHUB_GRAPHQL_URL", "GH_HOST":
			checkout = append(checkout, variable)
		default:
			if variable.Name == secretNames || refinementCredentialName.MatchString(variable.Name) || slices.Contains(secrets, variable.Name) {
				continue
			}
			checkout = append(checkout, variable)
			agent = append(agent, variable)
		}
	}
	return checkout, agent, nil
}

const superplaneBaseURLEnvironmentVariable = "SUPERPLANE_BASE_URL"

func useRunnerBaseURL(
	environment []api.EnvironmentVariable,
	baseURL string,
) []api.EnvironmentVariable {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return environment
	}
	for index, variable := range environment {
		if variable.Name != superplaneBaseURLEnvironmentVariable {
			continue
		}
		updated := append([]api.EnvironmentVariable(nil), environment...)
		updated[index].Value = baseURL
		return updated
	}
	return environment
}

func environmentPairs(environment []api.EnvironmentVariable) ([]string, error) {
	if msg := api.ValidateEnvironment(environment); msg != "" {
		return nil, errors.New(msg)
	}
	if len(environment) == 0 {
		return nil, nil
	}
	pairs := make([]string, 0, len(environment))
	for _, variable := range environment {
		pairs = append(pairs, variable.Name+"="+variable.Value)
	}
	return pairs, nil
}

func processEnvironment(environment []api.EnvironmentVariable) ([]string, error) {
	pairs, err := environmentPairs(environment)
	if err != nil {
		return nil, err
	}
	overrides := make(map[string]struct{}, len(environment))
	for _, variable := range environment {
		overrides[variable.Name] = struct{}{}
	}
	out := runtimeEnvironment(overrides)
	return append(out, pairs...), nil
}

// Only inherit runtime settings. Task credentials must come from the task payload.
func runtimeEnvironment(overrides map[string]struct{}) []string {
	names := [...]string{
		"PATH", "HOME", "LANG", "LC_ALL", "LC_CTYPE", "TERM", "TZ", "PLAYWRIGHT_BROWSERS_PATH", "WHISPER_MODEL",
		"NO_PROXY", "no_proxy", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS",
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := overrides[name]; ok {
			continue
		}
		if value, ok := os.LookupEnv(name); ok {
			out = append(out, name+"="+value)
		}
	}
	for _, name := range [...]string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		if _, ok := overrides[name]; ok {
			continue
		}
		if value, ok := os.LookupEnv(name); ok && isProxyEndpoint(value) {
			out = append(out, name+"="+value)
		}
	}
	return out
}

// Daemon proxy credentials must not become visible to tasks.
func isProxyEndpoint(value string) bool {
	if !strings.Contains(value, "://") {
		value = "http://" + value
	}
	endpoint, err := url.Parse(value)
	return err == nil && endpoint.Hostname() != "" && endpoint.User == nil &&
		(endpoint.Path == "" || endpoint.Path == "/") && !endpoint.ForceQuery && endpoint.RawQuery == "" && endpoint.Fragment == ""
}

func refinementEnvironment(environment []api.EnvironmentVariable) ([]string, error) {
	pairs, err := environmentPairs(environment)
	if err != nil {
		return nil, err
	}
	// Use only runtime settings needed to locate tools and validate TLS.
	env := []string{}
	for _, name := range []string{"PATH", "LANG", "LC_ALL", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return append(env, pairs...), nil
}

func withHomeEnv(env []string, home string) []string {
	home = strings.TrimSpace(home)
	if home == "" {
		return env
	}
	if env == nil {
		env = runtimeEnvironment(nil)
	}
	out := make([]string, 0, len(env)+1)
	for _, pair := range env {
		name, _, _ := strings.Cut(pair, "=")
		if name == "HOME" {
			continue
		}
		out = append(out, pair)
	}
	return append(out, "HOME="+home)
}

func dockerExecEnvironmentArgs(environment []api.EnvironmentVariable) ([]string, error) {
	pairs, err := environmentPairs(environment)
	if err != nil {
		return nil, err
	}
	if len(pairs) == 0 {
		return nil, nil
	}
	args := make([]string, 0, len(pairs)*2)
	for _, pair := range pairs {
		args = append(args, "--env", pair)
	}
	return args, nil
}
