package agent

import (
	"errors"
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
	if len(pairs) == 0 {
		return nil, nil
	}
	overrides := make(map[string]struct{}, len(environment))
	for _, variable := range environment {
		overrides[variable.Name] = struct{}{}
	}
	out := make([]string, 0, len(os.Environ())+len(pairs))
	for _, pair := range os.Environ() {
		name, _, _ := strings.Cut(pair, "=")
		if _, ok := overrides[name]; ok {
			continue
		}
		out = append(out, pair)
	}
	return append(out, pairs...), nil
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
		env = append([]string{}, os.Environ()...)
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
