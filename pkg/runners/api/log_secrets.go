package api

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

const (
	EnvSecretNames         = "SUPERPLANE_SECRET_ENV_NAMES"
	WorkspaceMCPConfigPath = "workspace_mcp.json"
)

// Match the credential names covered by the agent activity redactor.
var credentialEnvName = regexp.MustCompile(`(?i)api[_-]?key|token|secret|password|credential`)

// LogSecrets selects resolved credentials by their server-assigned environment names.
func (p TaskPayload) LogSecrets() ([]string, error) {
	names := map[string]bool{
		"SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN":  true,
		"SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN": true,
		"SUPERPLANE_RUNNER_TOKEN":              true,
		"SUPERPLANE_RUN_TOKEN":                 true,
		"SUPERPLANE_ARTIFACT_TOKEN":            true,
	}
	for _, variable := range p.Environment {
		if variable.Name != EnvSecretNames {
			continue
		}
		var marked []string
		if json.Unmarshal([]byte(variable.Value), &marked) != nil {
			return nil, errors.New("invalid runner secret environment metadata")
		}
		for _, name := range marked {
			names[name] = true
		}
	}
	var values []string
	for _, variable := range p.Environment {
		if variable.Name != EnvSecretNames && variable.Value != "" &&
			(names[variable.Name] || (len(variable.Value) >= 8 && credentialEnvName.MatchString(variable.Name))) {
			values = append(values, variable.Value)
		}
	}
	for _, file := range p.Files {
		if file.Path != WorkspaceMCPConfigPath {
			continue
		}
		var config struct {
			Servers []struct {
				Headers map[string]string `json:"headers"`
			} `json:"servers"`
		}
		if json.Unmarshal([]byte(file.Content), &config) != nil {
			return nil, errors.New("invalid runner MCP configuration")
		}
		for _, server := range config.Servers {
			for _, value := range server.Headers {
				if value != "" {
					values = append(values, value)
				}
				if token, ok := strings.CutPrefix(value, "Bearer "); ok && token != "" {
					values = append(values, token)
				}
			}
		}
	}
	return values, nil
}
