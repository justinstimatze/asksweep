package main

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

// clean makes text filed by someone else safe to print on a terminal: no
// escape sequences, no control characters but the newline, and no invisible
// format characters, which can reorder or hide text.
func clean(s string) string {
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

// cleanLine is clean on one line, every run of spaces and newlines one space.
func cleanLine(s string) string { return strings.Join(strings.Fields(clean(s)), " ") }

// wide holds the characters a terminal draws two columns wide: East Asian
// wide and fullwidth forms, and emoji.
var wide = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x1100, 0x115f, 1}, {0x231a, 0x231b, 1}, {0x23e9, 0x23ec, 1}, {0x23f0, 0x23f3, 3}, {0x25fd, 0x25fe, 1},
		{0x2614, 0x2615, 1}, {0x2648, 0x2653, 1}, {0x267f, 0x2693, 0x14}, {0x26a1, 0x26a1, 1}, {0x26aa, 0x26ab, 1},
		{0x26bd, 0x26be, 1}, {0x26c4, 0x26c5, 1}, {0x26ce, 0x26d4, 6}, {0x26ea, 0x26ea, 1}, {0x26f2, 0x26f3, 1},
		{0x26f5, 0x26fa, 5}, {0x26fd, 0x26fd, 1}, {0x2705, 0x2705, 1}, {0x270a, 0x270b, 1}, {0x2728, 0x2728, 1},
		{0x274c, 0x274e, 2}, {0x2753, 0x2755, 1}, {0x2757, 0x2757, 1}, {0x2795, 0x2797, 1}, {0x27b0, 0x27bf, 0xf},
		{0x2b1b, 0x2b1c, 1}, {0x2b50, 0x2b55, 5}, {0x2e80, 0x303e, 1}, {0x3041, 0x4dbf, 1}, {0x4e00, 0xa4cf, 1},
		{0xa960, 0xa97f, 1}, {0xac00, 0xd7a3, 1}, {0xf900, 0xfaff, 1}, {0xfe30, 0xfe6f, 1}, {0xff00, 0xff60, 1}, {0xffe0, 0xffe6, 1},
	},
	R32: []unicode.Range32{
		{0x16fe0, 0x18dff, 1}, {0x1aff0, 0x1b2ff, 1}, {0x1f004, 0x1f004, 1}, {0x1f0cf, 0x1f0cf, 1}, {0x1f18e, 0x1f18e, 1},
		{0x1f191, 0x1f19a, 1}, {0x1f1e6, 0x1f265, 1}, {0x1f300, 0x1f64f, 1}, {0x1f680, 0x1f6ff, 1}, {0x1f7e0, 0x1f7f0, 1},
		{0x1f900, 0x1f9ff, 1}, {0x1fa70, 0x1faff, 1}, {0x20000, 0x3fffd, 1},
	},
}

func runeWidth(r rune) int {
	switch {
	case r < 0x300:
		return 1
	case unicode.In(r, unicode.Mn, unicode.Me):
		return 0
	case unicode.Is(wide, r):
		return 2
	}
	return 1
}

func width(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

// cut shortens s to w columns, ending it in … when something was left out.
func cut(s string, w int) string {
	if width(s) <= w {
		return s
	}
	n := 0
	for i, r := range s {
		if n += runeWidth(r); n > w-1 {
			if w < 1 {
				return ""
			}
			return s[:i] + "…"
		}
	}
	return s
}

// pad is cut, filled with spaces to exactly w columns.
func pad(s string, w int) string {
	s = cut(s, w)
	return s + strings.Repeat(" ", max(0, w-width(s)))
}

// wrap breaks s into lines of at most w columns, at spaces where it can.
func wrap(s string, w int) []string {
	w = max(w, 2)
	var out []string
	for _, para := range strings.Split(s, "\n") {
		rs := []rune(para)
		for {
			n, i, space := 0, 0, -1
			for ; i < len(rs); i++ {
				if n += runeWidth(rs[i]); n > w {
					break
				}
				if rs[i] == ' ' {
					space = i
				}
			}
			if i == len(rs) {
				out = append(out, string(rs))
				break
			}
			if rs[i] == ' ' { // the word ends exactly at the edge
				space = i
			}
			if space > 0 {
				i = space
			}
			out = append(out, strings.TrimRight(string(rs[:i]), " "))
			for i < len(rs) && rs[i] == ' ' {
				i++
			}
			rs = rs[i:]
		}
	}
	return out
}
