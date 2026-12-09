package services

import (
	"regexp"
	"strings"
)

// Masker redacts secrets before text reaches the screen (SPEC §11).
type Masker struct {
	rules []maskRule
}

type maskRule struct {
	re   *regexp.Regexp
	repl string
}

// NewMasker builds a masker with the built-in rules.
func NewMasker() *Masker {
	r := func(pat, repl string) maskRule { return maskRule{regexp.MustCompile(pat), repl} }
	return &Masker{rules: []maskRule{
		// user:password@host in URLs
		r(`([A-Za-z][A-Za-z0-9+.-]*://[^\s:/@]+):[^\s@/]+@`, `${1}:***@`),
		// sensitive headers: everything to the end of the line / quoted value
		r(`(?i)\b(authorization|proxy-authorization|cookie|set-cookie|x-api-key)(["']?\s*[:=]\s*["']?)[^"'\r\n]*`, `${1}${2}***`),
		// bearer/basic tokens outside of headers
		r(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`, `${1} ***`),
		// JWT
		r(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`, `***jwt***`),
		// Stripe-style keys
		r(`\b[sr]k_(?:live_|test_)?[A-Za-z0-9]{16,}`, `***key***`),
		// AWS access key ids
		r(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`, `***aws***`),
		// password=..., token=..., api_key: ... (also query params)
		r(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?token|client[_-]?secret)(["']?\s*[=:]\s*["']?)[^\s&"',;]+`, `${1}${2}***`),
	}}
}

// Mask returns s with secrets replaced by ***.
func (m *Masker) Mask(s string) string {
	if s == "" {
		return s
	}
	for _, r := range m.rules {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return s
}

// MaskSQLLiterals replaces string and numeric literals in SQL text with ?.
// Used by the mysql module when mysql.mask_literals is on.
func MaskSQLLiterals(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '\'' || c == '"':
			j := i + 1
			for j < len(sql) {
				if sql[j] == '\\' {
					j += 2
					continue
				}
				if sql[j] == c {
					break
				}
				j++
			}
			b.WriteByte('?')
			i = min(j+1, len(sql))
		case c >= '0' && c <= '9' && (i == 0 || !isIdent(sql[i-1])):
			j := i
			for j < len(sql) && (sql[j] >= '0' && sql[j] <= '9' || sql[j] == '.') {
				j++
			}
			b.WriteByte('?')
			i = j
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

func isIdent(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
