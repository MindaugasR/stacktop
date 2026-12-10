// Package webflow turns what a web server module counts (requests, how they
// ended, how many were for static files, where it passes the rest on) into its
// part of the traffic map. nginx, Apache and Caddy share it, so the map looks
// the same whichever one is in front.
package webflow

import (
	"fmt"
	"path"
	"strings"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Upstream is where a web server passes dynamic requests on to.
type Upstream struct {
	Kind   string // "fastcgi", "proxy", "uwsgi", "scgi", "grpc"
	Target string // "unix:/run/php/php8.2-fpm.sock", "http://127.0.0.1:3000", "backend"
}

// Traffic is what a web server measured over its recent window, per second.
type Traffic struct {
	Node  string // the service ID: "nginx", "apache", "caddy"
	Label string // shown instead of the ID when set
	// Rates in requests per second.
	Total, C2, C3, C4, C5 float64
	Static                float64 // requests for static files (by extension)
	AvgMs                 float64 // average request time, < 0 when the log has none
	Upstreams             []Upstream
}

var staticExt = map[string]bool{
	".css": true, ".js": true, ".mjs": true, ".map": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".svg": true,
	".ico": true, ".webp": true, ".avif": true, ".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".txt": true, ".xml": true, ".pdf": true, ".mp4": true, ".webm": true, ".mp3": true, ".zip": true, ".gz": true,
}

// IsStatic reports whether a request path is for a file a web server serves
// itself. It goes by the extension, which is what nearly every site's rules
// come down to; a query string is ignored.
func IsStatic(p string) bool {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	return staticExt[strings.ToLower(path.Ext(p))]
}

// Service names an upstream: a PHP-FPM pool is "phpfpm" so that it joins the
// box the PHP-FPM module reports; anything else is a box of its own, named by
// where it is.
func Service(u Upstream) (id, label string) {
	t := strings.ToLower(u.Target)
	if u.Kind == "fastcgi" && (strings.Contains(t, "php") || strings.Contains(t, "fpm") || strings.HasSuffix(t, ":9000") || strings.HasSuffix(t, ":9001")) {
		return "phpfpm", "php-fpm"
	}
	label = u.Target
	for _, p := range []string{"http://", "https://", "unix:", "grpc://", "grpcs://"} {
		label = strings.TrimPrefix(label, p)
	}
	label = strings.TrimSuffix(label, "/")
	if label == "" {
		label = u.Kind
	}
	return "upstream:" + u.Kind + ":" + strings.ToLower(u.Target), label
}

// Build is the part of the map a web server reports.
func Build(t Traffic) module.FlowData {
	if t.Total <= 0 {
		// no traffic in the window: the boxes are still there, at zero
		return module.FlowData{Nodes: []module.FlowNode{{ID: "clients", Label: "clients", Rate: 0, Unit: "req/s"}, {ID: t.Node, Label: t.Label, Rate: 0, Unit: "req/s"}},
			Links: []module.FlowLink{{From: "clients", To: t.Node, Rate: 0, Unit: "req/s"}}}
	}
	boom, bad := t.C5/t.Total, t.C4/t.Total
	sev := module.SevNone
	switch {
	case boom >= 0.05:
		sev = module.SevError
	case boom >= 0.01 || bad >= 0.25:
		sev = module.SevWarn
	}
	node := module.FlowNode{ID: t.Node, Label: t.Label, Rate: t.Total, Unit: "req/s", Severity: sev, Outcomes: []module.FlowPart{
		{Label: "2xx", Rate: t.C2, Severity: module.SevOK}, {Label: "3xx", Rate: t.C3},
		{Label: "4xx", Rate: t.C4, Severity: module.SevWarn}, {Label: "5xx", Rate: t.C5, Severity: module.SevError}}}
	if t.AvgMs >= 0 {
		node.Note = fmt.Sprintf("avg %.0f ms", t.AvgMs)
	}
	out := module.FlowData{
		Nodes: []module.FlowNode{{ID: "clients", Label: "clients", Rate: t.Total, Unit: "req/s"}, node},
		Links: []module.FlowLink{{From: "clients", To: t.Node, Rate: t.Total, Unit: "req/s", Severity: sev}},
	}
	static := min(t.Static, t.Total)
	if static > 0 {
		out.Nodes = append(out.Nodes, module.FlowNode{ID: "static", Label: "static files", Rate: static, Unit: "req/s"})
		out.Links = append(out.Links, module.FlowLink{From: t.Node, To: "static", Rate: static, Unit: "req/s"})
	}
	// where the rest goes: with one upstream, all of it; with several the split is
	// not known, so the links are drawn without a number
	seen := map[string]bool{}
	var ups []Upstream
	for _, u := range t.Upstreams {
		if id, _ := Service(u); !seen[id] {
			seen[id] = true
			ups = append(ups, u)
		}
	}
	dynamic := t.Total - static
	for _, u := range ups {
		id, label := Service(u)
		rate := dynamic
		if len(ups) > 1 {
			rate = -1
		}
		if rate > 0 || len(ups) > 1 {
			out.Nodes = append(out.Nodes, module.FlowNode{ID: id, Label: label, Rate: rate, Unit: "req/s"})
			out.Links = append(out.Links, module.FlowLink{From: t.Node, To: id, Rate: rate, Unit: "req/s", Severity: sev})
		}
	}
	return out
}

// Encode and Decode carry upstreams through a module's detection details.
func Encode(us []Upstream) string {
	parts := make([]string, 0, len(us))
	for _, u := range us {
		parts = append(parts, u.Kind+" "+u.Target)
	}
	return strings.Join(parts, "; ")
}

// Decode is the inverse of Encode.
func Decode(s string) []Upstream {
	var out []Upstream
	for _, p := range strings.Split(s, "; ") {
		if kind, target, ok := strings.Cut(strings.TrimSpace(p), " "); ok && target != "" {
			out = append(out, Upstream{Kind: kind, Target: target})
		}
	}
	return out
}

// Dedup drops repeated upstreams, keeping the order.
func Dedup(us []Upstream) []Upstream {
	seen := map[Upstream]bool{}
	var out []Upstream
	for _, u := range us {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// FromURL reads the target of Apache's mod_proxy: "fcgi://127.0.0.1:9000/",
// "unix:/run/php/fpm.sock|fcgi://localhost/", "http://127.0.0.1:8080/". Targets
// that name no single server (a balancer, a variable) are not upstreams.
func FromURL(raw string) (Upstream, bool) {
	raw = strings.TrimSpace(strings.TrimPrefix(raw, "proxy:"))
	if raw == "" || strings.Contains(raw, "%{") || strings.HasPrefix(raw, "balancer:") || raw == "!" {
		return Upstream{}, false
	}
	if sock, rest, ok := strings.Cut(raw, "|"); ok && strings.HasPrefix(sock, "unix:") {
		kind := "proxy"
		if strings.HasPrefix(rest, "fcgi:") {
			kind = "fastcgi"
		}
		return Upstream{Kind: kind, Target: sock}, true
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return Upstream{}, false
	}
	host, _, _ := strings.Cut(rest, "/")
	if host == "" || strings.Contains(host, "$") {
		return Upstream{}, false
	}
	switch scheme {
	case "fcgi":
		return Upstream{Kind: "fastcgi", Target: host}, true
	case "http", "https", "ajp", "ws", "wss", "h2", "h2c":
		return Upstream{Kind: "proxy", Target: scheme + "://" + host}, true
	}
	return Upstream{}, false
}
