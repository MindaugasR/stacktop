package postgres

import (
	"regexp"
	"strings"
)

var (
	// 'text' with doubled-quote escapes, E'text' with backslash escapes, and
	// $tag$ text $tag$ dollar quoting
	strLit    = regexp.MustCompile(`[eE]?'(?:[^'\\]|\\.|'')*'`)
	dollarTag = regexp.MustCompile(`\$[A-Za-z_]*\$`)
	spaces    = regexp.MustCompile(`\s+`)
)

// redact hides what a statement carries as data: quoted and dollar-quoted
// strings (emails, tokens, password hashes). Numbers stay, they rarely
// identify anyone and make slow queries recognisable.
func redact(sql string) string {
	return strLit.ReplaceAllString(dollarQuoted(sql), "'?'")
}

// dollarQuoted replaces $tag$ ... $tag$ with '?'. (RE2 has no backreferences,
// so the closing tag is looked for by hand.) $1 style parameters are not tags.
func dollarQuoted(s string) string {
	var out strings.Builder
	for {
		loc := dollarTag.FindStringIndex(s)
		if loc == nil {
			out.WriteString(s)
			return out.String()
		}
		tag := s[loc[0]:loc[1]]
		end := strings.Index(s[loc[1]:], tag)
		if end < 0 { // unterminated: leave it alone
			out.WriteString(s)
			return out.String()
		}
		out.WriteString(s[:loc[0]])
		out.WriteString("'?'")
		s = s[loc[1]+end+len(tag):]
	}
}

// oneLine squeezes whitespace and cuts the text to n runes.
func oneLine(s string, n int) string {
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
