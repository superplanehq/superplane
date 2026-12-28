package redaction

import (
	"net/url"
	"regexp"
)

// URLEscapedForms returns the standard query and path encodings of a credential.
func URLEscapedForms(value string) []string {
	return []string{url.QueryEscape(value), url.PathEscape(value)}
}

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

func CredentialForms(text string) string {
	for _, form := range credentialForms {
		text = form.pattern.ReplaceAllString(text, form.replacement)
	}
	return text
}

func ObjectStrings(object map[string]any, redact func(string) string) map[string]any {
	clean := make(map[string]any, len(object))
	for key, value := range object {
		// Omit secret keys so two redacted keys cannot overwrite one another.
		if redact(key) == key {
			clean[key] = jsonStrings(value, redact)
		}
	}
	return clean
}

func jsonStrings(value any, redact func(string) string) any {
	switch value := value.(type) {
	case string:
		return redact(value)
	case []string:
		clean := make([]string, len(value))
		for i, item := range value {
			clean[i] = redact(item)
		}
		return clean
	case []any:
		clean := make([]any, len(value))
		for i, item := range value {
			clean[i] = jsonStrings(item, redact)
		}
		return clean
	case map[string]any:
		return ObjectStrings(value, redact)
	}
	return value
}
