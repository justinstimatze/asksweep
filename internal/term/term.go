// Package term makes text that others wrote safe to print on a terminal.
package term

import (
	"regexp"
	"strings"
	"unicode"
)

// escRe matches terminal escape sequences, in their 7-bit and 8-bit forms:
// CSI (colours, cursor moves), the string sequences (OSC titles and links,
// DCS, SOS, PM, APC) with their contents, and the short ones. A string
// sequence with no end loses only its opening, so it cannot hide the text
// after it.
var escRe = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]?` +
	`|(?:\x1b[\]PX^_]|[\x{90}\x{98}\x{9d}\x{9e}\x{9f}])(?:[^\x07\x1b\x{9c}]*(?:\x07|\x1b\\|\x{9c}))?` +
	`|\x1b[ -/]*[0-~]?`)

// Clean makes text filed by someone else safe to print on a terminal: no
// escape sequences, no control characters but the newline, and no invisible
// format characters, which can reorder or hide text.
func Clean(s string) string {
	s = escRe.ReplaceAllString(strings.ReplaceAll(s, "\r\n", "\n"), "")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t' || r == '\r':
			return ' '
		case r == 0x2028 || r == 0x2029:
			return '\n'
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r >= 0xfe00 && r <= 0xfe0f:
			return -1
		}
		return r
	}, s)
}
