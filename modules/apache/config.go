package apache

import (
	"path"
	"strings"

	"github.com/MindaugasR/stacktop/internal/webflow"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// confInfo is what stacktop learns from reading (never running) Apache's config.
type confInfo struct {
	serverRoot string
	formats    map[string]string // nickname -> template
	access     []customLog
	errorLogs  []string
	status     bool // a `SetHandler server-status` was seen
	statusPath string
	listen     []string
	upstreams  []webflow.Upstream // where requests are passed on to (mod_proxy, mod_proxy_fcgi)
}

type customLog struct{ path, format string }

var configCandidates = []string{
	"/etc/apache2/apache2.conf", "/etc/httpd/conf/httpd.conf", "/usr/local/apache2/conf/httpd.conf",
	"/usr/local/etc/apache24/httpd.conf", "/etc/apache2/httpd.conf",
}

// fields splits a directive line into words, honouring double and single quotes.
func fields(line string) []string {
	var out []string
	var b strings.Builder
	var quote byte
	have := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == '\\' && i+1 < len(line) && (line[i+1] == quote || line[i+1] == '\\') {
				i++
				b.WriteByte(line[i])
			} else if c == quote {
				quote = 0
			} else {
				b.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote, have = c, true
		case c == ' ' || c == '\t':
			if have || b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
				have = false
			}
		case c == '#' && !have && b.Len() == 0:
			return out // comment
		default:
			b.WriteByte(c)
		}
	}
	if have || b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// loadConf reads the main config and what it includes (depth-limited).
func loadConf(env module.DetectEnv, file string) (*confInfo, error) {
	c := &confInfo{formats: map[string]string{}, statusPath: ""}
	seen := map[string]bool{}
	var read func(p string, depth int) error
	read = func(p string, depth int) error {
		if depth > 8 || seen[p] {
			return nil
		}
		seen[p] = true
		data, err := env.ReadFile(p)
		if err != nil {
			return err
		}
		// Join continuation lines.
		text := strings.ReplaceAll(string(data), "\\\n", " ")
		var location string
		for _, raw := range strings.Split(text, "\n") {
			f := fields(strings.TrimSpace(raw))
			if len(f) == 0 {
				continue
			}
			switch strings.ToLower(f[0]) {
			case "serverroot":
				if len(f) > 1 {
					c.serverRoot = f[1]
				}
			case "logformat":
				if len(f) >= 3 {
					c.formats[f[2]] = f[1]
				}
			case "customlog":
				if len(f) >= 3 {
					c.access = append(c.access, customLog{path: f[1], format: f[2]})
				}
			case "errorlog":
				if len(f) > 1 {
					c.errorLogs = append(c.errorLogs, f[1])
				}
			case "listen":
				if len(f) > 1 {
					c.listen = append(c.listen, f[1])
				}
			case "<location":
				if len(f) > 1 {
					location = strings.Trim(strings.TrimSuffix(f[1], ">"), `"`)
				}
			case "</location>":
				location = ""
			case "proxypass", "proxypassmatch":
				// ProxyPass [path] url [options]; "!" excludes a path from proxying
				for _, a := range f[1:] {
					if u, ok := webflow.FromURL(a); ok {
						c.upstreams = append(c.upstreams, u)
						break
					}
				}
			case "sethandler":
				if len(f) > 1 && strings.HasPrefix(f[1], "proxy:") {
					if u, ok := webflow.FromURL(f[1]); ok {
						c.upstreams = append(c.upstreams, u)
					}
				}
				if len(f) > 1 && f[1] == "server-status" {
					c.status = true
					if location != "" && c.statusPath == "" {
						c.statusPath = location
					}
				}
			case "include", "includeoptional":
				if len(f) < 2 {
					continue
				}
				pat := f[1]
				if !path.IsAbs(pat) {
					root := c.serverRoot
					if root == "" {
						root = path.Dir(file)
					}
					pat = path.Join(root, pat)
				}
				matches, _ := env.Glob(pat)
				for _, m := range matches {
					_ = read(m, depth+1) // an unreadable include must not hide the rest
				}
			}
		}
		return nil
	}
	if err := read(file, 0); err != nil {
		return nil, err
	}
	return c, nil
}

// expand resolves ${APACHE_LOG_DIR} style references and ServerRoot-relative paths.
func (c *confInfo) expand(env module.DetectEnv, p string) string {
	if strings.HasPrefix(p, "|") || strings.HasPrefix(p, "syslog") {
		return "" // piped or syslog logs cannot be followed
	}
	if strings.Contains(p, "${") {
		for {
			i := strings.Index(p, "${")
			if i < 0 {
				break
			}
			j := strings.IndexByte(p[i:], '}')
			if j < 0 {
				return ""
			}
			name := p[i+2 : i+j]
			v := env.Getenv(name)
			if v == "" && name == "APACHE_LOG_DIR" {
				v = "/var/log/apache2"
			}
			if v == "" {
				return ""
			}
			p = p[:i] + v + p[i+j+1:]
		}
	}
	if !path.IsAbs(p) {
		root := c.serverRoot
		if root == "" {
			return ""
		}
		p = path.Join(root, p)
	}
	return p
}
