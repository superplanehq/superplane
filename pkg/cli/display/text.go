package display

import (
	"strings"
	"unicode"
)

// TerminalText keeps control characters and line separators out of terminal output.
func TerminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Cf) {
			return ' '
		}
		return r
	}, text)
}
