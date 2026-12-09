package mysql

import (
	"regexp"
	"strings"
)

var (
	// quoted string literals, with backslash and doubled-quote escapes
	strLit = regexp.MustCompile(`'(?:[^'\\]|\\.|'')*'|"(?:[^"\\]|\\.|"")*"`)
	hexLit = regexp.MustCompile(`\b0x[0-9a-fA-F]{8,}\b`)
	spaces = regexp.MustCompile(`\s+`)
)

// redact hides what a statement carries as data: quoted strings (emails,
// tokens, password hashes) and long hex blobs. Numbers stay, they rarely
// identify anyone and make slow queries recognisable.
func redact(sql string) string {
	sql = strLit.ReplaceAllString(sql, "'?'")
	return hexLit.ReplaceAllString(sql, "0x?")
}

// oneLine squeezes whitespace and cuts the text to n runes.
func oneLine(s string, n int) string {
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// logSQLMax is how much of a statement a log line keeps. Log panels wrap long
// lines when zoomed, so this is generous; the server itself cuts statements it
// records in performance_schema at performance_schema_max_sql_text_length (1024).
const logSQLMax = 2000
