package caddy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

type adminClient struct {
	base string
	hc   *http.Client
}

func newAdminClient(base string) *adminClient {
	return &adminClient{base: strings.TrimRight(base, "/"), hc: &http.Client{Timeout: 5 * time.Second}}
}

func (c *adminClient) get(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s%s: HTTP %d", c.base, path, resp.StatusCode)
	}
	return body, nil
}

type upstream struct {
	Address     string `json:"address"`
	NumRequests int    `json:"num_requests"`
	Fails       int    `json:"fails"`
}

func (c *adminClient) upstreams(ctx context.Context) ([]upstream, error) {
	b, err := c.get(ctx, "/reverse_proxy/upstreams")
	if err != nil {
		return nil, err
	}
	var u []upstream
	if err := json.Unmarshal(b, &u); err != nil {
		return nil, err
	}
	sort.Slice(u, func(i, j int) bool { return u[i].Address < u[j].Address })
	return u, nil
}

// site is one server/host pair from the running config.
type site struct {
	Server   string
	Listen   string
	Host     string
	Path     string
	Handlers []string
}

// sites flattens /config/apps/http/servers into one row per host.
func (c *adminClient) sites(ctx context.Context) ([]site, error) {
	b, err := c.get(ctx, "/config/apps/http/servers")
	if err != nil {
		return nil, err
	}
	return parseSites(b)
}

func parseSites(b []byte) ([]site, error) {
	var servers map[string]struct {
		Listen []string         `json:"listen"`
		Routes []map[string]any `json:"routes"`
	}
	if err := json.Unmarshal(b, &servers); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(servers))
	for n := range servers {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []site
	for _, n := range names {
		s := servers[n]
		listen := strings.Join(s.Listen, ",")
		found := false
		for _, r := range s.Routes {
			hosts, paths := matchHosts(r), matchValues(r, "path")
			hs := handlers(r, nil)
			if len(hosts) == 0 {
				hosts = []string{"*"}
			}
			for _, h := range hosts {
				out = append(out, site{Server: n, Listen: listen, Host: h, Path: strings.Join(paths, " "), Handlers: dedupe(hs)})
				found = true
			}
		}
		if !found {
			out = append(out, site{Server: n, Listen: listen, Host: "-"})
		}
	}
	return out, nil
}

func matchHosts(route map[string]any) []string { return matchValues(route, "host") }

// matchValues lists the values of one matcher kind ("host", "path") of a route.
func matchValues(route map[string]any, kind string) []string {
	var out []string
	ms, _ := route["match"].([]any)
	for _, m := range ms {
		mm, _ := m.(map[string]any)
		hs, _ := mm[kind].([]any)
		for _, h := range hs {
			if s, ok := h.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// handlers collects handler names, descending into subroutes.
func handlers(v any, acc []string) []string {
	switch t := v.(type) {
	case map[string]any:
		if h, ok := t["handler"].(string); ok && h != "subroute" {
			acc = append(acc, h)
		}
		for k, c := range t {
			if k == "handle" || k == "routes" {
				acc = handlers(c, acc)
			}
		}
	case []any:
		for _, c := range t {
			acc = handlers(c, acc)
		}
	}
	return acc
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}
