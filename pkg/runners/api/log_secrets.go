package api

import (
	"encoding/json"
	"errors"
	"net/url"
	"path"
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
		if path.Clean(file.Path) != WorkspaceMCPConfigPath {
			continue
		}
		var config struct {
			Servers []struct {
				URL     string            `json:"url"`
				Headers map[string]string `json:"headers"`
			} `json:"servers"`
		}
		if json.Unmarshal([]byte(file.Content), &config) != nil {
			return nil, errors.New("invalid runner MCP configuration")
		}
		for _, server := range config.Servers {
			credentials, err := MCPURLCredentials(server.URL)
			if err != nil {
				return nil, err
			}
			values = append(values, credentials...)
			for _, value := range server.Headers {
				if value != "" {
					values = append(values, value)
				}
				if scheme, credential, ok := strings.Cut(value, " "); ok && (strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic")) {
					if credential = strings.TrimSpace(credential); credential != "" {
						values = append(values, credential)
					}
				}
			}
		}
	}
	return values, nil
}

// MCPURLCredentials returns decoded and original values without exposing the URL in errors.
func MCPURLCredentials(rawURL string) ([]string, error) {
	endpoint, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("invalid runner MCP URL")
	}
	var values []string
	if password, ok := endpoint.User.Password(); ok && password != "" {
		_, encoded, _ := strings.Cut(endpoint.User.String(), ":")
		values = append(values, password, encoded)
		// The delivered URL can use noncanonical percent escapes.
		_, authority, _ := strings.Cut(rawURL, "//")
		if end := strings.IndexAny(authority, "/?#"); end >= 0 {
			authority = authority[:end]
		}
		if end := strings.LastIndexByte(authority, '@'); end >= 0 {
			_, original, _ := strings.Cut(authority[:end], ":")
			values = append(values, original)
		}
	}
	// Any query value can carry a credential under a custom name.
	// Escape literal semicolons for ParseQuery without changing the original URL.
	query, err := url.ParseQuery(strings.ReplaceAll(endpoint.RawQuery, ";", "%3B"))
	if err != nil {
		return nil, errors.New("invalid runner MCP URL query")
	}
	for _, entries := range query {
		for _, value := range entries {
			if value != "" {
				values = append(values, value, url.QueryEscape(value))
			}
		}
	}
	for parameter := range strings.SplitSeq(endpoint.RawQuery, "&") {
		if _, encoded, _ := strings.Cut(parameter, "="); encoded != "" {
			values = append(values, encoded)
		}
	}
	return values, nil
}
