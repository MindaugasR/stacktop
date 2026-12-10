package core

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ctrlEscape is a control character written as JSON text: \u0000 .. \u001f.
// A binary body (a gzip stream) that an application json-encodes into its log
// is mostly these and a few bytes that are not UTF-8.
var ctrlEscape = regexp.MustCompile(`\\u00[01][0-9a-fA-F]`)

// cleanText makes a log line safe to draw. Binary data in a log (a gzip body
// some application wrote into it) would print as garbage, and control
// characters can move the cursor or recolour the terminal.
//
// Control characters and invalid UTF-8 become U+FFFD. When enough of a line is
// such garbage (or \u00xx control escapes) it is binary: the readable start is
// kept and the rest is replaced by a note.
func cleanText(s string) string {
	clean := true
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f || c >= 0x80 {
			clean = false
			break
		}
	}
	if clean && !strings.Contains(s, `\u00`) {
		return s
	}
	// positions of garbage: bad bytes, control characters, control escapes
	var marks []int
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError || (unicode.IsControl(r) && r != '\t') { // RuneError is a bad byte, or a U+FFFD the application already wrote
			marks = append(marks, i)
		}
		i += n
	}
	for _, loc := range ctrlEscape.FindAllStringIndex(s, -1) {
		marks = append(marks, loc[0])
	}
	if len(marks) >= 4 && len(marks)*16 > len(s) {
		first := marks[0]
		for _, m := range marks {
			first = min(first, m)
		}
		head := strings.TrimRight(clean0(s[:first]), " ")
		note := "\u2039binary data, " + strconv.Itoa(len(s)-first) + " bytes\u203a"
		if head == "" {
			return note
		}
		return head + " " + note
	}
	return clean0(s)
}

// clean0 replaces control characters and invalid UTF-8 by U+FFFD and tabs by a space.
func clean0(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		switch {
		case r == '\t':
			b.WriteByte(' ')
		case (r == utf8.RuneError && n <= 1) || unicode.IsControl(r):
			b.WriteRune(unicode.ReplacementChar)
		default:
			b.WriteRune(r)
		}
		s = s[n:]
	}
	return b.String()
}
