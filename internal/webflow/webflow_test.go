package webflow

import (
	"testing"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func TestIsStatic(t *testing.T) {
	for p, want := range map[string]bool{"/app.js": true, "/img/Logo.PNG?v=3": true, "/fonts/a.woff2": true, "/": false, "/api/users": false,
		"/index.php": false, "/data.json": false, "/download.pdf#page=2": true, "": false} {
		if got := IsStatic(p); got != want {
			t.Errorf("IsStatic(%q) = %v", p, got)
		}
	}
}

func TestServiceNamesUpstreams(t *testing.T) {
	for _, tc := range []struct {
		u         Upstream
		id, label string
	}{
		{Upstream{"fastcgi", "unix:/run/php/php8.2-fpm.sock"}, "phpfpm", "php-fpm"},
		{Upstream{"fastcgi", "127.0.0.1:9000"}, "phpfpm", "php-fpm"},
		{Upstream{"proxy", "http://127.0.0.1:3000"}, "upstream:proxy:http://127.0.0.1:3000", "127.0.0.1:3000"},
		{Upstream{"uwsgi", "unix:/run/app.sock"}, "upstream:uwsgi:unix:/run/app.sock", "/run/app.sock"},
	} {
		if id, label := Service(tc.u); id != tc.id || label != tc.label {
			t.Errorf("%+v -> %q %q", tc.u, id, label)
		}
	}
}

func nodes(d module.FlowData) map[string]module.FlowNode {
	m := map[string]module.FlowNode{}
	for _, n := range d.Nodes {
		m[n.ID] = n
	}
	return m
}

func TestBuildSplitsStaticFromDynamic(t *testing.T) {
	d := Build(Traffic{Node: "nginx", Total: 100, C2: 90, C3: 4, C4: 5, C5: 1, Static: 30, AvgMs: 42, Upstreams: []Upstream{{"fastcgi", "unix:/run/php/php-fpm.sock"}}})
	n := nodes(d)
	if n["nginx"].Note != "avg 42 ms" || n["static"].Rate != 30 || n["phpfpm"].Rate != 70 || n["clients"].Rate != 100 {
		t.Errorf("%+v", n)
	}
	var toPHP module.FlowLink
	for _, l := range d.Links {
		if l.To == "phpfpm" {
			toPHP = l
		}
	}
	if toPHP.From != "nginx" || toPHP.Rate != 70 {
		t.Errorf("link: %+v", toPHP)
	}
	if n["nginx"].Severity != module.SevWarn { // 1% of requests failed
		t.Errorf("severity = %v", n["nginx"].Severity)
	}
}

func TestBuildWithSeveralUpstreamsDoesNotInventASplit(t *testing.T) {
	d := Build(Traffic{Node: "nginx", Total: 100, C2: 100, AvgMs: -1, Upstreams: []Upstream{{"fastcgi", "unix:/run/php/php-fpm.sock"}, {"proxy", "http://127.0.0.1:3000"}, {"fastcgi", "unix:/run/php/php-fpm.sock"}}})
	got := 0
	for _, l := range d.Links {
		if l.From == "nginx" {
			got++
			if l.Rate >= 0 {
				t.Errorf("the split between upstreams is unknown, the link must be unmeasured: %+v", l)
			}
		}
	}
	if got != 2 {
		t.Errorf("links from nginx = %d (the same upstream twice is one)", got)
	}
	if nodes(d)["nginx"].Note != "" {
		t.Errorf("no request time in the log, no note")
	}
}

func TestBuildErrorsColorTheServer(t *testing.T) {
	if d := Build(Traffic{Node: "caddy", Total: 100, C2: 90, C5: 10, AvgMs: -1}); nodes(d)["caddy"].Severity != module.SevError || d.Links[0].Severity != module.SevError {
		t.Errorf("10%% 5xx should be an error: %+v", d)
	}
	if d := Build(Traffic{Node: "caddy", Total: 100, C2: 100, AvgMs: -1}); nodes(d)["caddy"].Severity != module.SevNone {
		t.Errorf("a healthy server is neutral")
	}
}

func TestBuildWithNoTrafficStillShowsTheServer(t *testing.T) {
	d := Build(Traffic{Node: "apache", AvgMs: -1})
	if n := nodes(d); n["apache"].Rate != 0 || n["clients"].Rate != 0 || len(d.Links) != 1 {
		t.Errorf("%+v", d)
	}
}
