package nginx

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/MindaugasR/stacktop/internal/webflow"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// directive is one nginx config statement, with its block if it has one.
type directive struct {
	name  string
	args  []string
	block []directive
}

type tokKind int

const (
	tokWord tokKind = iota
	tokSemi
	tokOpen
	tokClose
)

type token struct {
	kind tokKind
	text string
}

// tokenize splits nginx config text into words, quoted strings and the
// punctuation ; { }. Comments (# to end of line) are dropped.
func tokenize(src string) ([]token, error) {
	var toks []token
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == ';':
			toks = append(toks, token{kind: tokSemi})
			i++
		case c == '{':
			toks = append(toks, token{kind: tokOpen})
			i++
		case c == '}':
			toks = append(toks, token{kind: tokClose})
			i++
		case c == '"' || c == '\'':
			var b strings.Builder
			j := i + 1
			for ; j < len(src) && src[j] != c; j++ {
				if src[j] == '\\' && j+1 < len(src) {
					// Keep the escape for ordinary characters (log formats contain
					// things like \x22); only unescape the quote and backslash.
					if n := src[j+1]; n == c || n == '\\' {
						b.WriteByte(n)
						j++
						continue
					}
				}
				b.WriteByte(src[j])
			}
			if j >= len(src) {
				return nil, fmt.Errorf("unterminated %c string", c)
			}
			toks = append(toks, token{kind: tokWord, text: b.String()})
			i = j + 1
		default:
			j := i
			for j < len(src) {
				ch := src[j]
				if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == ';' || ch == '{' || ch == '}' {
					// "${name}" is a variable reference, not a block.
					if ch == '{' && j > i && src[j-1] == '$' {
						end := strings.IndexByte(src[j:], '}')
						if end < 0 {
							return nil, fmt.Errorf("unterminated ${ in %q", src[i:j])
						}
						j += end + 1
						continue
					}
					break
				}
				j++
			}
			toks = append(toks, token{kind: tokWord, text: src[i:j]})
			i = j
		}
	}
	return toks, nil
}

// parseDirectives parses tokens into a directive tree.
func parseDirectives(toks []token) ([]directive, error) {
	d, rest, err := parseBlock(toks, 0)
	if err != nil {
		return nil, err
	}
	if len(rest) > 0 {
		return nil, fmt.Errorf("unexpected }")
	}
	return d, nil
}

func parseBlock(toks []token, depth int) ([]directive, []token, error) {
	var out []directive
	for len(toks) > 0 {
		var words []string
		for len(toks) > 0 && toks[0].kind == tokWord {
			words = append(words, toks[0].text)
			toks = toks[1:]
		}
		if len(toks) == 0 {
			if len(words) > 0 {
				return nil, nil, fmt.Errorf("directive %q is not terminated", words[0])
			}
			break
		}
		switch toks[0].kind {
		case tokSemi:
			toks = toks[1:]
			if len(words) > 0 {
				out = append(out, directive{name: words[0], args: words[1:]})
			}
		case tokOpen:
			if len(words) == 0 {
				return nil, nil, fmt.Errorf("block without a name")
			}
			inner, rest, err := parseBlock(toks[1:], depth+1)
			if err != nil {
				return nil, nil, err
			}
			if len(rest) == 0 || rest[0].kind != tokClose {
				return nil, nil, fmt.Errorf("block %q is not closed", words[0])
			}
			out = append(out, directive{name: words[0], args: words[1:], block: inner})
			toks = rest[1:]
		case tokClose:
			if depth == 0 {
				return nil, nil, fmt.Errorf("unexpected }")
			}
			return out, toks, nil
		}
	}
	return out, nil, nil
}

const (
	maxIncludeDepth = 8
	maxConfigFiles  = 200
)

// loader reads the main config and everything it includes.
type loader struct {
	env     module.DetectEnv
	baseDir string // relative include paths resolve against this
	files   []string
	skipped []string // included files that could not be read
}

func (l *loader) load(file string, depth int) ([]directive, error) {
	b, err := l.env.ReadFile(file)
	if err != nil {
		return nil, err
	}
	l.files = append(l.files, file)
	toks, err := tokenize(string(b))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	dirs, err := parseDirectives(toks)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return l.expand(dirs, depth), nil
}

// expand replaces include directives by the directives of the included files.
func (l *loader) expand(dirs []directive, depth int) []directive {
	var out []directive
	for _, d := range dirs {
		if d.name == "include" && len(d.args) == 1 {
			if depth >= maxIncludeDepth || len(l.files) >= maxConfigFiles {
				continue
			}
			pat := d.args[0]
			if !path.IsAbs(pat) {
				pat = path.Join(l.baseDir, pat)
			}
			matches, _ := l.env.Glob(pat)
			sort.Strings(matches)
			for _, m := range matches {
				inc, err := l.load(m, depth+1)
				if err != nil {
					l.skipped = append(l.skipped, m)
					continue
				}
				out = append(out, inc...)
			}
			continue
		}
		if len(d.block) > 0 {
			d.block = l.expand(d.block, depth)
		}
		out = append(out, d)
	}
	return out
}

// accessLog is one access_log directive.
type accessLog struct {
	path   string
	format string
	depth  int // 0 = main, 1 = http, 2 = server, 3 = location
}

type errorLog struct {
	path  string
	depth int
}

type logFormatDef struct {
	template string
	escape   string // "default", "json", "none"
}

// nginxConfig is what stacktop needs from nginx.conf.
type nginxConfig struct {
	access    []accessLog
	errors    []errorLog
	formats   map[string]logFormatDef
	upstreams []webflow.Upstream // where requests are passed on to, deduplicated
}

// passDirectives are the directives that hand a request to another service.
var passDirectives = map[string]string{"fastcgi_pass": "fastcgi", "proxy_pass": "proxy", "uwsgi_pass": "uwsgi", "scgi_pass": "scgi", "grpc_pass": "grpc"}

func extract(dirs []directive) nginxConfig {
	c := nginxConfig{formats: map[string]logFormatDef{}}
	groups := map[string]string{} // upstream block name -> its first server
	var walk func(ds []directive, depth int)
	walk = func(ds []directive, depth int) {
		for _, d := range ds {
			switch d.name {
			case "log_format":
				if len(d.args) < 2 {
					break
				}
				def := logFormatDef{escape: "default"}
				rest := d.args[1:]
				if strings.HasPrefix(rest[0], "escape=") {
					def.escape = strings.TrimPrefix(rest[0], "escape=")
					rest = rest[1:]
				}
				def.template = strings.Join(rest, "")
				c.formats[d.args[0]] = def
			case "access_log":
				if len(d.args) == 0 || d.args[0] == "off" || strings.HasPrefix(d.args[0], "syslog:") {
					break
				}
				a := accessLog{path: d.args[0], format: "combined", depth: depth}
				if len(d.args) > 1 && !strings.Contains(d.args[1], "=") {
					a.format = d.args[1]
				}
				c.access = append(c.access, a)
			case "upstream":
				if len(d.args) == 1 {
					for _, b := range d.block {
						if b.name == "server" && len(b.args) > 0 {
							groups[d.args[0]] = b.args[0]
							break
						}
					}
				}
			case "fastcgi_pass", "proxy_pass", "uwsgi_pass", "scgi_pass", "grpc_pass":
				if len(d.args) == 1 && !strings.Contains(d.args[0], "$") { // a variable target cannot be known
					c.upstreams = append(c.upstreams, webflow.Upstream{Kind: passDirectives[d.name], Target: d.args[0]})
				}
			case "error_log":
				if len(d.args) == 0 || d.args[0] == "stderr" || strings.HasPrefix(d.args[0], "syslog:") || strings.HasPrefix(d.args[0], "memory:") {
					break
				}
				c.errors = append(c.errors, errorLog{path: d.args[0], depth: depth})
			}
			if len(d.block) > 0 {
				walk(d.block, depth+1)
			}
		}
	}
	walk(dirs, 0)
	seen := map[webflow.Upstream]bool{}
	var ups []webflow.Upstream
	for _, u := range c.upstreams {
		u.Target = resolveGroup(u.Target, groups)
		if !seen[u] {
			seen[u] = true
			ups = append(ups, u)
		}
	}
	c.upstreams = ups
	return c
}

// resolveGroup turns "http://backend" or "backend" into the address of the
// first server of the upstream block of that name, which is what the map shows.
func resolveGroup(target string, groups map[string]string) string {
	host := target
	scheme := ""
	if i := strings.Index(host, "://"); i >= 0 {
		scheme, host = host[:i+3], host[i+3:]
	}
	host = strings.TrimSuffix(host, "/")
	if first, ok := groups[host]; ok {
		return scheme + first
	}
	return target
}

// encodeUpstreams / decodeUpstreams carry the upstreams through Detection.Details.
func encodeUpstreams(us []webflow.Upstream) string {
	parts := make([]string, 0, len(us))
	for _, u := range us {
		parts = append(parts, u.Kind+" "+u.Target)
	}
	return strings.Join(parts, "; ")
}

func decodeUpstreams(s string) []webflow.Upstream {
	var out []webflow.Upstream
	for _, p := range strings.Split(s, "; ") {
		if kind, target, ok := strings.Cut(strings.TrimSpace(p), " "); ok && target != "" {
			out = append(out, webflow.Upstream{Kind: kind, Target: target})
		}
	}
	return out
}

// pickAccess chooses the access log to follow: the least nested one, first in
// file order (usually the http-level default, else the first server).
func (c nginxConfig) pickAccess() (accessLog, bool) {
	best, found := accessLog{}, false
	for _, a := range c.access {
		if !found || a.depth < best.depth {
			best, found = a, true
		}
	}
	return best, found
}

func (c nginxConfig) pickError() (string, bool) {
	best, found := errorLog{}, false
	for _, e := range c.errors {
		if !found || e.depth < best.depth {
			best, found = e, true
		}
	}
	return best.path, found
}
