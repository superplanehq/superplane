package redaction

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"
)

// AppendJSONEscapedForms adds alternate JSON string encodings without quotes.
func AppendJSONEscapedForms(patterns []string, value string) []string {
	encoded, _ := json.Marshal(value)
	htmlEscaped := string(encoded[1 : len(encoded)-1])
	if htmlEscaped != value {
		patterns = append(patterns, htmlEscaped)
	}
	var jsonText strings.Builder
	encoder := json.NewEncoder(&jsonText)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	quoted := jsonText.String()
	escaped := quoted[1 : len(quoted)-2]
	if escaped != value && escaped != htmlEscaped {
		patterns = append(patterns, escaped)
	}
	// Python's default JSON encoder also escapes non-ASCII characters.
	if ascii := asciiJSONText(escaped); ascii != escaped {
		patterns = append(patterns, ascii)
	}
	return patterns
}

func asciiJSONText(escaped string) string {
	first := strings.IndexFunc(escaped, func(r rune) bool { return r >= 0x7f })
	if first == -1 {
		return escaped
	}
	var ascii strings.Builder
	ascii.WriteString(escaped[:first])
	for _, r := range escaped[first:] {
		switch {
		case r < 0x7f:
			ascii.WriteByte(byte(r))
		case r <= 0xffff:
			fmt.Fprintf(&ascii, `\u%04x`, r)
		default:
			high, low := utf16.EncodeRune(r)
			fmt.Fprintf(&ascii, `\u%04x\u%04x`, high, low)
		}
	}
	return ascii.String()
}
