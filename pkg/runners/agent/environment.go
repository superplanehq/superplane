package agent

import (
	"errors"
	"net/url"
	"os"
	"strings"

	"github.com/superplanehq/superplane/pkg/runners/api"
)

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
