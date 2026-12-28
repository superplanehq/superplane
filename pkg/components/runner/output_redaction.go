package runner

import (
	"regexp"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/redaction"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

var credentialName = regexp.MustCompile(`(?i)api[_-]?key|token|secret|password|credential|private[_-]?key`)

type OutputRedactor struct {
	exact       *strings.Replacer
	shortValues []string
}

// NewOutputRedactor uses credentials from the encrypted task payload. A nil
// result means that the caller cannot verify credential coverage.
func NewOutputRedactor(spec api.TaskPayload, secrets ...string) *OutputRedactor {
	credentials, err := spec.PublicationSecrets()
	if err != nil {
		return nil
	}
	credentials = append(credentials, secrets...)
	// Publication also covers short values with credential names and private keys.
	for _, variable := range spec.Environment {
		if variable.Name != api.EnvSecretNames && credentialName.MatchString(variable.Name) {
			credentials = append(credentials, variable.Value)
		}
	}
	var patterns []string
	for _, value := range credentials {
		if value == "" {
			continue
		}
		patterns = append(patterns, value)
		patterns = append(patterns, redaction.URLEscapedForms(value)...)
		if trimmed := strings.TrimSpace(value); trimmed != "" && trimmed != value {
			patterns = append(patterns, trimmed)
			patterns = append(patterns, redaction.URLEscapedForms(trimmed)...)
		}
	}
	slices.SortFunc(patterns, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	var pairs []string
	var shortValues []string
	for _, value := range slices.Compact(patterns) {
		if len(value) <= 8 {
			shortValues = append(shortValues, value)
			continue
		}
		pairs = append(pairs, value, "[REDACTED]")
	}
	return &OutputRedactor{exact: strings.NewReplacer(pairs...), shortValues: shortValues}
}

func (r *OutputRedactor) RedactText(text string) string {
	// Keep short matches inside identifiers and file names intact.
	return r.redact(text, func(b byte) bool {
		return credentialWordByte(b) || b == '_' || b == '-'
	})
}

// ContainsCredential checks structured metadata, where hyphens and underscores
// separate parts of an origin URL or label name.
func (r *OutputRedactor) ContainsCredential(text string) bool {
	return r.redact(text, credentialWordByte) != text
}

func (r *OutputRedactor) redact(text string, wordByte func(byte) bool) string {
	text = r.exact.Replace(text)
	for _, value := range r.shortValues {
		text = redactStandaloneValue(text, value, wordByte)
	}
	return redaction.CredentialForms(text)
}

// Short values still need protection when quoted on their own.
func redactStandaloneValue(text, value string, wordByte func(byte) bool) string {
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
		if (start > 0 && wordByte(text[start-1])) || (end < len(text) && wordByte(text[end])) {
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
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
}
