package core

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// cleanText makes a log line safe to draw. Binary bytes (a gzip body some
// application wrote into its log) would otherwise print as garbage, and
// control characters can move the cursor or recolour the terminal.
// Invalid UTF-8 and control characters become U+FFFD; a line where an eighth or
// more is such bytes is replaced by a short note.
func cleanText(s string) string {
	clean := true
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f || c >= 0x80 {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	bad, total := 0, 0
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		total++
		switch {
		case r == utf8.RuneError && n <= 1, unicode.IsControl(r) && r != '\t', r == 0x1b:
			bad++
			b.WriteRune(unicode.ReplacementChar)
		case r == '\t':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
		s = s[n:]
	}
	if total >= 8 && bad >= 3 && bad*8 > total { // an eighth of the line is garbage: it is binary, not text
		return "\u2039binary data, " + strconv.Itoa(total) + " bytes\u203a"
	}
	return b.String()
}
