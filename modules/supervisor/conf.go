package supervisor

import (
	"strings"
)

// conf is what stacktop takes from supervisord.conf.
type conf struct {
	socket   string // [unix_http_server] file
	inet     string // [inet_http_server] port
	user     string
	pass     string
	logfile  string // [supervisord] logfile
	includes []string
}

var confCandidates = []string{
	"/etc/supervisor/supervisord.conf", "/etc/supervisord.conf", "/usr/local/etc/supervisord.conf",
	"/etc/supervisord/supervisord.conf",
}

// parseConf reads the sections stacktop cares about from an INI file.
// The credentials come from whichever HTTP server section defines them.
func parseConf(text string, c *conf) {
	section := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if line[0] == '[' && strings.HasSuffix(line, "]") {
			section = strings.ToLower(line[1 : len(line)-1])
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if i := strings.Index(v, " ;"); i >= 0 { // trailing comment
			v = strings.TrimSpace(v[:i])
		}
		switch section {
		case "unix_http_server":
			switch k {
			case "file":
				c.socket = v
			case "username":
				c.user = v
			case "password":
				c.pass = v
			}
		case "inet_http_server":
			switch k {
			case "port":
				c.inet = v
			case "username":
				if c.user == "" {
					c.user = v
				}
			case "password":
				if c.pass == "" {
					c.pass = v
				}
			}
		case "supervisord":
			if k == "logfile" {
				c.logfile = v
			}
		case "include":
			if k == "files" {
				c.includes = append(c.includes, strings.Fields(v)...)
			}
		}
	}
}

// target is the connection string for the RPC client.
func (c conf) target() string {
	switch {
	case c.socket != "":
		return "unix://" + c.socket
	case c.inet != "":
		if strings.HasPrefix(c.inet, "*:") {
			return "127.0.0.1:" + strings.TrimPrefix(c.inet, "*:")
		}
		return c.inet
	}
	return ""
}
