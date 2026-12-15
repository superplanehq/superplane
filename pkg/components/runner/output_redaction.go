package runner

import (
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/runners/api"
)

var credentialName = regexp.MustCompile(`(?i)api[_-]?key|token|secret|password|credential|private[_-]?key`)

var credentialForms = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`(?i)(\bBearer[ \t]+)[A-Za-z0-9._~+/=-]+`), `${1}[REDACTED]`},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`), `[REDACTED]`},
	{regexp.MustCompile(`\b(?:(?:sk-|rk-|gh[pousr]_|github_pat_|xox[baprs]-|glpat-|npm_)[A-Za-z0-9_-]{8,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{35})\b`), `[REDACTED]`},
	{regexp.MustCompile(`(?i)([?&](?:access[_-]?token|api[_-]?key|token|key|secret|password|(?:x-goog-|x-amz-)?signature|sig|credential)=)[^&#\s)]+`), `${1}[REDACTED]`},
	{regexp.MustCompile(`(?i)(https?://)[^/@\s]+:[^/@\s]+@`), `${1}[REDACTED]@`},
}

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

// RedactCredentialForms protects automation text whose source task is no
// longer available. Exact-value redaction occurs before that task completes.
func RedactCredentialForms(text string) string {
	for _, form := range credentialForms {
		text = form.pattern.ReplaceAllString(text, form.replacement)
	}
	return text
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
		return RedactCredentialForms(text)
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
