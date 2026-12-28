package runner

import (
	"iter"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/redaction"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

var credentialName = regexp.MustCompile(`(?i)api[_-]?key|token|secret|password|credential|private[_-]?key`)
var outputURL = regexp.MustCompile("(?i)https?://[^\\s<>\"`]+")

const redactedCredential = "[REDACTED]"

type OutputRedactor struct {
	exact       *strings.Replacer
	shortValues []string
	urlValues   []string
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
		patterns = appendCredentialForms(patterns, value)
		if trimmed := strings.TrimSpace(value); trimmed != "" && trimmed != value {
			patterns = appendCredentialForms(patterns, trimmed)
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
	patterns = slices.Compact(patterns)
	for _, value := range patterns {
		if len(value) <= 8 {
			shortValues = append(shortValues, value)
			continue
		}
		pairs = append(pairs, value, redactedCredential)
	}
	return &OutputRedactor{exact: strings.NewReplacer(pairs...), shortValues: shortValues, urlValues: patterns}
}

func appendCredentialForms(patterns []string, value string) []string {
	patterns = append(patterns, value)
	patterns = append(patterns, redaction.URLEscapedForms(value)...)
	return redaction.AppendJSONEscapedForms(patterns, value)
}

func (r *OutputRedactor) RedactText(text string) string {
	if len(r.urlValues) > 0 {
		text = outputURL.ReplaceAllStringFunc(text, r.redactURL)
	}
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

func (r *OutputRedactor) redactURL(raw string) string {
	decoded, offsets := decodeOutputURL(raw)
	var coverage []int
	mark := func(start, end int) {
		if coverage == nil {
			coverage = make([]int, len(raw)+1)
		}
		coverage[start]++
		coverage[end]--
	}
	for _, value := range r.urlValues {
		for start := range credentialMatches(raw, value, credentialWordByte) {
			mark(start, start+len(value))
		}
		if decoded != raw {
			for start := range credentialMatches(decoded, value, credentialWordByte) {
				mark(offsets[start], offsets[start+len(value)])
			}
		}
	}
	if coverage == nil {
		return raw
	}
	// Replace matched ranges in the original URL, leaving all other bytes intact.
	var result strings.Builder
	depth := 0
	for i := range len(raw) {
		previous := depth
		depth += coverage[i]
		if depth == 0 {
			result.WriteByte(raw[i])
		} else if previous == 0 {
			result.WriteString(redactedCredential)
		}
	}
	return result.String()
}

// Decode one byte at a time so each match can be mapped back to its original
// span. Only a literal question mark starts a query, where '+' means space.
func decodeOutputURL(raw string) (string, []int) {
	if !strings.ContainsAny(raw, "%+") {
		return raw, nil
	}
	var decoded strings.Builder
	offsets := make([]int, 0, len(raw)+1)
	inQuery, inFragment := false, false
	for i := 0; i < len(raw); i++ {
		offsets = append(offsets, i)
		b := raw[i]
		switch {
		case b == '%' && i+2 < len(raw):
			if value, err := url.PathUnescape(raw[i : i+3]); err == nil {
				decoded.WriteString(value)
				i += 2
				continue
			}
		case b == '#':
			inQuery, inFragment = false, true
		case b == '?' && !inFragment:
			inQuery = true
		case b == '+' && inQuery:
			b = ' '
		}
		decoded.WriteByte(b)
	}
	return decoded.String(), append(offsets, len(raw))
}

// Short values still need protection when quoted on their own.
func redactStandaloneValue(text, value string, wordByte func(byte) bool) string {
	var result strings.Builder
	written := 0
	for start := range credentialMatches(text, value, wordByte) {
		result.WriteString(text[written:start])
		result.WriteString(redactedCredential)
		written = start + len(value)
	}
	if written == 0 {
		return text
	}
	result.WriteString(text[written:])
	return result.String()
}

func credentialMatches(text, value string, wordByte func(byte) bool) iter.Seq[int] {
	return func(yield func(int) bool) {
		for offset := 0; offset < len(text); {
			match := strings.Index(text[offset:], value)
			if match < 0 {
				return
			}
			start := offset + match
			end := start + len(value)
			offset = end
			if len(value) <= 8 && ((start > 0 && wordByte(text[start-1])) || (end < len(text) && wordByte(text[end]))) {
				continue
			}
			if !yield(start) {
				return
			}
		}
	}
}

func credentialWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
}
