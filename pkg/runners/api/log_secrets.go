package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	EnvSecretNames         = "SUPERPLANE_SECRET_ENV_NAMES"
	WorkspaceMCPConfigPath = "workspace_mcp.json"
	AttachmentManifestPath = "attachments/manifest.json"
	customLLMBaseURL       = "CUSTOM_LLM_BASE_URL"
	customLLMAPIType       = "CUSTOM_LLM_API_TYPE"
)

// Match the credential names covered by the agent activity redactor.
var credentialEnvName = regexp.MustCompile(`(?i)api[_-]?key|token|secret|password|credential`)

// IsCustomLLMProviderSetting identifies configuration that the agent needs
// during refinement and that can still be sensitive in logs.
func IsCustomLLMProviderSetting(name string) bool {
	return name == customLLMBaseURL || name == customLLMAPIType
}

// LogSecrets includes settings that runners mask in logs for privacy.
func (p TaskPayload) LogSecrets() ([]string, error) {
	values, err := p.PublicationSecrets()
	if err != nil {
		return nil, err
	}
	for _, variable := range p.Environment {
		if variable.Name == customLLMAPIType && variable.Value != "" && !slices.Contains(values, variable.Value) {
			values = append(values, variable.Value)
		}
	}
	return values, nil
}

// PublicationSecrets selects credentials and sensitive URLs from the runner payload.
func (p TaskPayload) PublicationSecrets() ([]string, error) {
	names := map[string]bool{
		"BITBUCKET_TOKEN":                      true,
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
	var bitbucketEmail, bitbucketToken string
	for _, variable := range p.Environment {
		switch variable.Name {
		case "BITBUCKET_EMAIL":
			bitbucketEmail = variable.Value
		case "BITBUCKET_TOKEN":
			bitbucketToken = variable.Value
		case customLLMBaseURL:
			rawURL := strings.TrimSpace(variable.Value)
			endpoint, err := url.Parse(rawURL)
			if err != nil {
				return nil, errors.New("invalid custom provider URL")
			}
			queryCredentials, err := urlQueryCredentials(endpoint.RawQuery)
			if err != nil {
				return nil, errors.New("invalid custom provider URL query")
			}
			values = append(values, urlUserInfoCredentials(rawURL, endpoint.User)...)
			values = append(values, queryCredentials...)
		}
		// A provider base URL can contain credentials. Its API type is only
		// masked for logs, unless the payload explicitly marks it as a secret.
		if variable.Name != EnvSecretNames && variable.Value != "" &&
			(names[variable.Name] || variable.Name == customLLMBaseURL || (len(variable.Value) >= 8 && credentialEnvName.MatchString(variable.Name))) {
			values = append(values, variable.Value)
		}
	}
	if bitbucketEmail != "" && bitbucketToken != "" {
		// The checkout script encodes the email and API token together for Basic auth.
		values = append(values, base64.StdEncoding.EncodeToString([]byte(bitbucketEmail+":"+bitbucketToken)))
	}
	for _, file := range p.Files {
		switch path.Clean(file.Path) {
		case AttachmentManifestPath:
			credentials, err := attachmentDownloadURLs(file.Content)
			if err != nil {
				return nil, err
			}
			values = append(values, credentials...)
		case WorkspaceMCPConfigPath:
			credentials, err := mcpCredentials(file.Content)
			if err != nil {
				return nil, err
			}
			values = append(values, credentials...)
		}
	}
	return values, nil
}

func attachmentDownloadURLs(content string) ([]string, error) {
	var manifest struct {
		Files []struct {
			URL  string `json:"url"`
			Kind string `json:"kind"`
		} `json:"files"`
	}
	if json.Unmarshal([]byte(content), &manifest) != nil {
		return nil, errors.New("invalid runner attachment manifest")
	}
	var values []string
	for _, file := range manifest.Files {
		if url := strings.TrimSpace(file.URL); url != "" && strings.TrimSpace(file.Kind) != "hosted_video" {
			values = append(values, url)
		}
	}
	return values, nil
}

func mcpCredentials(content string) ([]string, error) {
	var config struct {
		Servers []struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"servers"`
	}
	if json.Unmarshal([]byte(content), &config) != nil {
		return nil, errors.New("invalid runner MCP configuration")
	}
	var values []string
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
	return values, nil
}

// MCPURLCredentials returns decoded and original values without exposing the URL in errors.
func MCPURLCredentials(rawURL string) ([]string, error) {
	endpoint, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("invalid runner MCP URL")
	}
	queryCredentials, err := urlQueryCredentials(endpoint.RawQuery)
	if err != nil {
		return nil, errors.New("invalid runner MCP URL query")
	}
	return append(urlUserInfoCredentials(rawURL, endpoint.User), queryCredentials...), nil
}

func urlQueryCredentials(rawQuery string) ([]string, error) {
	// Any query value can carry a credential under a custom name.
	// Escape literal semicolons for ParseQuery without changing the original URL.
	query, err := url.ParseQuery(strings.ReplaceAll(rawQuery, ";", "%3B"))
	if err != nil {
		return nil, err
	}
	var values []string
	for _, entries := range query {
		for _, value := range entries {
			if value != "" {
				values = append(values, value, url.QueryEscape(value))
			}
		}
	}
	for parameter := range strings.SplitSeq(rawQuery, "&") {
		if _, encoded, _ := strings.Cut(parameter, "="); encoded != "" {
			values = append(values, encoded)
		}
	}
	return values, nil
}

func urlUserInfoCredentials(rawURL string, user *url.Userinfo) []string {
	if user == nil {
		return nil
	}
	username, password, _ := strings.Cut(user.String(), ":")
	decodedPassword, _ := user.Password()
	values := []string{user.Username(), decodedPassword, username, password}
	// The delivered URL can use noncanonical percent escapes.
	_, authority, _ := strings.Cut(rawURL, "//")
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	}
	if end := strings.LastIndexByte(authority, '@'); end >= 0 {
		username, password, _ := strings.Cut(authority[:end], ":")
		values = append(values, username, password)
	}
	return slices.DeleteFunc(values, func(value string) bool { return value == "" })
}
