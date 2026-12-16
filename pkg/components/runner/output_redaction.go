package runner

import (
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/redaction"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

var credentialName = regexp.MustCompile(`(?i)api[_-]?key|token|secret|password|credential|private[_-]?key`)

// NewOutputRedactor uses credentials from the encrypted task payload. A nil
// result means that the caller cannot verify credential coverage.
func NewOutputRedactor(spec api.TaskPayload, secrets ...string) func(string) string {
	for _, file := range spec.Files {
		if path.Clean(file.Path) != WorkspaceMCPConfigPath {
			continue
		}
		var config struct {
			Servers []struct {
				URL     string
				Headers map[string]string
			}
		}
		if json.Unmarshal([]byte(file.Content), &config) != nil {
			return nil
		}
		for _, server := range config.Servers {
			endpoint, err := url.Parse(server.URL)
			if err != nil {
				return nil
			}
			if endpoint.User != nil {
				password, _ := endpoint.User.Password()
				secrets = append(secrets, password)
			}
			// Any query value can carry a credential under a custom name.
			query, err := url.ParseQuery(endpoint.RawQuery)
			if err != nil {
				return nil
			}
			for _, values := range query {
				secrets = append(secrets, values...)
			}
			for parameter := range strings.SplitSeq(endpoint.RawQuery, "&") {
				_, encodedValue, _ := strings.Cut(parameter, "=")
				secrets = append(secrets, encodedValue)
			}
			for _, value := range server.Headers {
				secrets = append(secrets, value)
				if scheme, credential, ok := strings.Cut(value, " "); ok && (strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic")) {
					secrets = append(secrets, strings.TrimSpace(credential))
				}
			}
		}
	}
	var selected []string
	for _, variable := range spec.Environment {
		if variable.Name == EnvSecretNames && json.Unmarshal([]byte(variable.Value), &selected) != nil {
			return nil
		}
	}
	for _, variable := range spec.Environment {
		if variable.Name != EnvSecretNames && (credentialName.MatchString(variable.Name) || slices.Contains(selected, variable.Name)) {
			secrets = append(secrets, variable.Value, strings.TrimSpace(variable.Value))
		}
	}
	return newCredentialRedactor(secrets)
}

func newCredentialRedactor(secrets []string) func(string) string {
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	var shortValues []string
	for _, value := range secrets {
		if value == "" {
			continue
		}
		if len(value) <= 8 {
			shortValues = append(shortValues, value)
			continue
		}
		pairs = append(pairs, value, "[REDACTED]")
	}
	exact := strings.NewReplacer(pairs...)
	return func(text string) string {
		text = exact.Replace(text)
		for _, value := range shortValues {
			text = redactStandaloneValue(text, value)
		}
		return redaction.CredentialForms(text)
	}
}

// Short values still need protection when quoted on their own. Do not replace
// a matching substring inside an identifier or a file reference.
func redactStandaloneValue(text, value string) string {
	var result strings.Builder
	written := 0
	for offset := 0; offset < len(text); {
		match := strings.Index(text[offset:], value)
		if match < 0 {
			break
		}
		start := offset + match
		end := start + len(value)
		offset = end
		if (start > 0 && credentialWordByte(text[start-1])) || (end < len(text) && credentialWordByte(text[end])) {
			continue
		}
		result.WriteString(text[written:start])
		result.WriteString("[REDACTED]")
		written = end
	}
	if written == 0 {
		return text
	}
	result.WriteString(text[written:])
	return result.String()
}

func credentialWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '-' || b >= 0x80
}
