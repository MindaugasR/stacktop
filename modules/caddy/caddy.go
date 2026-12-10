// Package caddy watches a Caddy server through its admin API (running config,
// reverse proxy upstreams, Prometheus metrics) and its JSON access and runtime
// logs. It never changes the configuration.
package caddy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/internal/webflow"
	"github.com/MindaugasR/stacktop/internal/weblog"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	defaultInterval = 2 * time.Second
	minInterval     = 500 * time.Millisecond
	defaultAdmin    = "http://127.0.0.1:2019"

	idStats     = "caddy.stats"
	idSites     = "caddy.sites"
	idUpstreams = "caddy.upstreams"
	idRate      = "caddy.rate"
	idInflight  = "caddy.inflight"
	idLatency   = "caddy.latency"
	idMemory    = "caddy.memory"
	idCPU       = "caddy.cpu"
	idGoroutine = "caddy.goroutines"
	idAccess    = "caddy.access"
	idErrors    = "caddy.errors"

	// HintLogs explains how to give stacktop a log file; Caddy logs to stderr by default.
	HintLogs = "Caddy logs to stderr by default; add `log { output file /var/log/caddy/access.log }` (JSON) to read access logs"
	// HintMetrics is shown when the HTTP metrics are not on.
	HintMetrics = "add `metrics` to the global `servers` options for request metrics"
)

var adminWidgets = []string{idStats, idSites, idUpstreams, idRate, idInflight, idLatency, idMemory, idCPU, idGoroutine}

// Module implements module.Module.
type Module struct {
	tickEvery time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New returns the caddy module.
func New() *Module { return &Module{tickEvery: time.Second} }

// Name implements module.Module.
func (*Module) Name() string { return "caddy" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"default", "prod", "dev", "tv"}
	w := func(id, title string, t module.WidgetType, desc string, in []string) module.WidgetSpec {
		return module.WidgetSpec{ID: id, Title: title, Type: t, Description: desc, DefaultIn: in}
	}
	return []module.WidgetSpec{
		w(idStats, "caddy", module.Stat, "Servers, sites, upstreams, requests/s, memory and CPU from the admin API", def),
		w(idSites, "sites", module.Table, "Hosts the running config serves and what handles them", []string{"dev"}),
		w(idUpstreams, "upstreams", module.Table, "Reverse proxy upstreams: in-flight requests and failures", []string{"dev"}),
		w(idRate, "requests/s", module.Sparkline, "Requests per second over time (needs the `metrics` option)", def),
		w(idInflight, "in flight", module.Sparkline, "Requests being handled right now (needs `metrics`)", nil),
		w(idLatency, "latency", module.Sparkline, "Average request duration over time (needs `metrics`)", nil),
		w(idMemory, "caddy memory", module.Sparkline, "Resident memory of Caddy over time", nil),
		w(idCPU, "caddy cpu", module.Sparkline, "CPU used by Caddy over time (100% = one core)", nil),
		w(idGoroutine, "goroutines", module.Sparkline, "Go goroutines over time", nil),
		w("caddy.requests", "log requests", module.Table, "Latest requests from the JSON access log", def),
		w("caddy.traffic", "log requests/s", module.Sparkline, "Requests per second from the access log", nil),
		w("caddy.bandwidth", "log bandwidth", module.Sparkline, "Bytes sent per second from the access log", nil),
		w("caddy.status", "status", module.Stat, "Status classes and timing over the last minute (access log)", def),
		w("caddy.codes", "status codes", module.Table, "Exact status codes of the last 5 minutes", nil),
		w("caddy.slowest", "slowest", module.Table, "Slowest requests of the last 5 minutes", []string{"dev"}),
		w("caddy.top", "top paths", module.Table, "Busiest paths of the last 5 minutes", nil),
		w("caddy.clients", "top clients", module.Table, "Busiest client addresses of the last 5 minutes", nil),
		w("caddy.flow", "caddy traffic", module.Flow, "This server's part of the traffic map: requests in, how they ended, static files (access log)", nil),
		w(idAccess, "access log", module.LogStream, "The JSON access log, one readable line per request", nil),
		w(idErrors, "errors", module.LogStream, "Caddy runtime log (everything that is not an access record)", def),
	}
}

var caddyfiles = []string{"/etc/caddy/Caddyfile", "/usr/local/etc/caddy/Caddyfile"}

// Detect implements module.Module.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	running := slices.Contains(env.Processes(), "caddy")
	var file string
	for _, p := range caddyfiles {
		if _, err := env.Stat(p); err == nil {
			file = p
			break
		}
	}
	if !running && file == "" {
		return module.Detection{}
	}
	d := module.Detection{Found: true, Details: map[string]string{}}
	switch {
	case running && file != "":
		d.Confidence = 1
	case running:
		d.Confidence = 0.9
	default:
		d.Confidence = 0.7
	}
	var hints []string
	admin, logPath := defaultAdmin, ""
	if file != "" {
		d.Details["config"] = file
		if b, err := env.ReadFile(file); err == nil {
			info := scanCaddyfile(string(b))
			if info.adminOff {
				hints = append(hints, "the admin API is off (`admin off`); stacktop can only read logs")
			} else if info.admin != "" {
				admin = info.admin
			}
			logPath = info.logFile
			if ups := webflow.Dedup(info.upstream); len(ups) > 0 {
				d.Details["upstreams"] = webflow.Encode(ups)
			}
		}
	}
	if logPath == "" {
		for _, p := range []string{"/var/log/caddy/access.log", "/var/log/caddy/caddy.log"} {
			if _, err := env.Stat(p); err == nil {
				logPath = p
				break
			}
		}
	}
	if logPath == "" {
		hints = append(hints, HintLogs)
	}
	d.Details["admin"] = admin
	d.Details["access_log"] = logPath
	d.Details["error_log"] = logPath
	d.Hint = strings.Join(hints, "; ")
	if d.Hint != "" {
		d.Details["hint"] = d.Hint
	}
	return d
}

type caddyfileInfo struct {
	admin    string
	adminOff bool
	logFile  string
	upstream []webflow.Upstream
}

// caddyTarget writes an upstream address the way the map names it: a unix
// socket as "unix:/path", a bare host:port as it is.
func caddyTarget(a string) string {
	if p, ok := strings.CutPrefix(a, "unix/"); ok {
		return "unix:" + p
	}
	return strings.TrimSuffix(a, "/")
}

// scanCaddyfile looks for `admin <addr>` and `output file <path>`.
func scanCaddyfile(text string) caddyfileInfo {
	var c caddyfileInfo
	for _, raw := range strings.Split(text, "\n") {
		f := strings.Fields(strings.TrimSpace(raw))
		switch {
		case len(f) >= 2 && f[0] == "admin":
			if f[1] == "off" {
				c.adminOff = true
			} else if !strings.HasPrefix(f[1], "unix/") && f[1] != "{" {
				a := f[1]
				if !strings.Contains(a, "://") {
					a = "http://" + a
				}
				c.admin = a
			}
		case len(f) >= 2 && f[0] == "php_fastcgi":
			// php_fastcgi [matcher] <address...>: the first word that is not a matcher
			for _, a := range f[1:] {
				if a == "{" || strings.HasPrefix(a, "/") && !strings.HasPrefix(a, "//") || strings.HasPrefix(a, "@") || a == "*" {
					continue
				}
				c.upstream = append(c.upstream, webflow.Upstream{Kind: "fastcgi", Target: caddyTarget(a)})
				break
			}
		case len(f) >= 2 && f[0] == "reverse_proxy":
			for _, a := range f[1:] {
				if a == "{" {
					break
				}
				if strings.HasPrefix(a, "@") || a == "*" || strings.HasPrefix(a, "/") && !strings.HasPrefix(a, "//") || strings.Contains(a, "{") {
					continue
				}
				c.upstream = append(c.upstream, webflow.Upstream{Kind: "proxy", Target: caddyTarget(a)})
			}
		case len(f) >= 3 && f[0] == "output" && f[1] == "file" && c.logFile == "":
			c.logFile = strings.Trim(f[2], `"`)
		}
	}
	return c
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("caddy: already started")
	}
	cfg := rt.Config
	str := func(key, def string) string {
		if v := cfg.String(key, def); v != "auto" && v != "" {
			return v
		}
		return def
	}
	wantAdmin := slices.ContainsFunc(rt.Widgets, func(id string) bool { return slices.Contains(adminWidgets, id) })
	wantParsed := weblog.WantsAny("caddy", rt.Widgets)
	wantRaw := slices.Contains(rt.Widgets, idAccess)
	wantError := slices.Contains(rt.Widgets, idErrors)

	ctx, cancel := context.WithCancel(ctx)
	var problems []string
	started := 0
	tail := func(key string) (<-chan module.Line, bool) {
		p := str(key, str("access_log", ""))
		if p == "" {
			problems = append(problems, "no log file set (modules.caddy."+key+"); "+HintLogs)
			return nil, false
		}
		ch, err := rt.Services.Tail(ctx, p, module.TailOptions{})
		if err != nil {
			problems = append(problems, services.DescribeFileError(p, err))
			return nil, false
		}
		started++
		return ch, true
	}

	if wantParsed {
		if ch, ok := tail("access_log"); ok {
			agg := weblog.New(weblog.Options{
				Prefix: "caddy", Widgets: rt.Widgets, Parse: parseAccess, Runtime: rt,
				SetupHint: "the log must be Caddy's JSON format (`format json`, the default for files)",
				Upstreams: webflow.Decode(rt.Config.String("upstreams", "")),
			})
			m.wg.Add(1)
			go func() { defer m.wg.Done(); agg.Run(ctx, ch, m.tickEvery) }()
		}
	}
	if wantRaw {
		if ch, ok := tail("access_log"); ok {
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				for l := range ch {
					if e, ok := parseAccess(l.Text); ok && e.Status != 0 {
						rt.Emit.Emit(idAccess, accessLine(l.Text, l.Time))
					}
				}
			}()
		}
	}
	if wantError {
		if ch, ok := tail("error_log"); ok {
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				for l := range ch {
					if ll, skip := parseRuntimeLine(l.Text, l.Time); !skip {
						rt.Emit.Emit(idErrors, ll)
					}
				}
			}()
		}
	}
	if wantAdmin {
		started++
		every := max(cfg.Duration("interval", defaultInterval), minInterval)
		p := &poller{rt: rt, c: newAdminClient(str("admin", defaultAdmin)), show: map[string]bool{}}
		for _, id := range rt.Widgets {
			p.show[id] = true
		}
		m.wg.Add(1)
		go func() { defer m.wg.Done(); p.run(ctx, every) }()
	}
	if started == 0 {
		cancel()
		msg := "nothing to watch"
		if len(problems) > 0 {
			msg = problems[0]
		}
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: msg})
		return nil
	}
	m.cancel = cancel
	switch hint := cfg.String("hint", ""); {
	case len(problems) > 0:
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: problems[0]})
	case hint != "":
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: hint})
	default:
		rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "watching caddy"})
	}
	return nil
}

// Stop implements module.Module.
func (m *Module) Stop() error {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
	return nil
}

// ---- admin API poller ----

type poller struct {
	rt   module.Runtime
	c    *adminClient
	show map[string]bool

	prev    metrics
	prevAt  time.Time
	hasPrev bool
	failing bool
}

func (p *poller) want(ids ...string) bool {
	for _, id := range ids {
		if p.show[id] {
			return true
		}
	}
	return false
}

func (p *poller) emit(id string, d module.WidgetData) {
	if p.show[id] {
		p.rt.Emit.Emit(id, d)
	}
}

func (p *poller) run(ctx context.Context, every time.Duration) {
	p.tick(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.tick(ctx)
		}
	}
}

func (p *poller) tick(ctx context.Context) {
	now := p.rt.Services.Clock().Now()
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	var met metrics
	haveMet := false
	if p.want(idStats, idRate, idInflight, idLatency, idMemory, idCPU, idGoroutine) {
		b, err := p.c.get(ctx, "/metrics")
		note(err)
		if err == nil {
			met, haveMet = summarize(parseMetrics(string(b))), true
		}
	}
	var sites []site
	if p.want(idStats, idSites) {
		s, err := p.c.sites(ctx)
		note(err)
		sites = s
	}
	var ups []upstream
	if p.want(idStats, idUpstreams) {
		u, err := p.c.upstreams(ctx)
		note(err)
		ups = u
	}
	if firstErr != nil {
		if ctx.Err() == nil && !p.failing {
			p.failing = true
			p.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(p.c.base, firstErr)})
		}
		if len(sites) == 0 && len(ups) == 0 && !haveMet {
			return
		}
	} else if p.failing {
		p.failing = false
		p.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
	}

	var rps, lat, cpu float64
	haveRate := false
	if haveMet && p.hasPrev {
		dt := now.Sub(p.prevAt).Seconds()
		if dt > 0 && met.Requests >= p.prev.Requests {
			rps = (met.Requests - p.prev.Requests) / dt
			if n := met.Requests - p.prev.Requests; n > 0 {
				lat = (met.DurSum - p.prev.DurSum) / n * 1000
			}
			haveRate = met.HasHTTP
		}
		if met.CPUSeconds >= p.prev.CPUSeconds {
			cpu = (met.CPUSeconds - p.prev.CPUSeconds) / dt * 100
			if p.show[idCPU] {
				p.emit(idCPU, module.SparklineData{Label: fmt.Sprintf("%.1f%%", cpu), Point: cpu, Unit: "%"})
			}
		}
	}
	if haveMet {
		p.prev, p.prevAt, p.hasPrev = met, now, true
		if haveRate {
			p.emit(idRate, module.SparklineData{Label: fmt.Sprintf("%.1f req/s", rps), Point: rps, Unit: "req/s"})
			p.emit(idLatency, module.SparklineData{Label: fmt.Sprintf("%.1f ms", lat), Point: lat, Unit: "ms"})
		}
		if met.HasHTTP {
			p.emit(idInflight, module.SparklineData{Label: fmt.Sprintf("%.0f in flight", met.InFlight), Point: met.InFlight, Unit: "req"})
		}
		if met.HasProcess {
			p.emit(idMemory, module.SparklineData{Label: module.FormatBytes(met.RSS), Point: met.RSS, Unit: "B"})
		}
		p.emit(idGoroutine, module.SparklineData{Label: fmt.Sprintf("%.0f", met.Goroutines), Point: met.Goroutines, Unit: ""})
	}
	if p.show[idSites] {
		p.emit(idSites, sitesTable(sites))
	}
	if p.show[idUpstreams] {
		p.emit(idUpstreams, upstreamsTable(ups))
	}
	if p.show[idStats] {
		p.emit(idStats, statsData(sites, ups, met, haveMet, rps, haveRate))
	}
}

func describe(base string, err error) string {
	s := err.Error()
	if strings.Contains(s, "connection refused") || strings.Contains(s, "no such host") || strings.Contains(s, "timeout") {
		return fmt.Sprintf("admin API not reachable at %s; is Caddy running with the admin endpoint on? (modules.caddy.admin)", base)
	}
	return s
}

func statsData(sites []site, ups []upstream, m metrics, haveMet bool, rps float64, haveRate bool) module.StatData {
	var items []module.KV
	add := func(k, v string) { items = append(items, module.KV{Key: k, Value: v}) }
	servers, hosts := map[string]bool{}, map[string]bool{}
	for _, s := range sites {
		servers[s.Server] = true
		if s.Host != "*" && s.Host != "-" {
			hosts[s.Host] = true
		}
	}
	add("servers", strconv.Itoa(len(servers)))
	add("sites", strconv.Itoa(len(hosts)))
	if len(ups) > 0 {
		failing := 0
		for _, u := range ups {
			if u.Fails > 0 {
				failing++
			}
		}
		kv := module.KV{Key: "upstreams", Value: fmt.Sprintf("%d (%d failing)", len(ups), failing)}
		if failing > 0 {
			kv.Severity = module.SevWarn
		}
		items = append(items, kv)
	}
	if haveRate {
		add("requests/s", strconv.FormatFloat(rps, 'f', 1, 64))
		add("in flight", strconv.FormatFloat(m.InFlight, 'f', 0, 64))
		add("requests", strconv.FormatFloat(m.Requests, 'f', 0, 64))
	} else if haveMet && !m.HasHTTP {
		add("http metrics", "off")
	}
	if m.HasProcess {
		add("memory", module.FormatBytes(m.RSS))
		add("goroutines", strconv.FormatFloat(m.Goroutines, 'f', 0, 64))
		if m.OpenFDs > 0 {
			add("open fds", strconv.FormatFloat(m.OpenFDs, 'f', 0, 64))
		}
	}
	return module.StatData{Items: items}
}

func sitesTable(sites []site) module.TableData {
	t := module.TableData{Columns: []module.Column{{Title: "HOST"}, {Title: "PATH"}, {Title: "SERVER"}, {Title: "LISTEN"}, {Title: "HANDLERS"}}}
	for _, s := range sites {
		t.Rows = append(t.Rows, []module.Cell{{Text: s.Host}, {Text: s.Path}, {Text: s.Server}, {Text: s.Listen}, {Text: strings.Join(s.Handlers, ", ")}})
	}
	return t
}

func upstreamsTable(ups []upstream) module.TableData {
	t := module.TableData{Columns: []module.Column{{Title: "UPSTREAM"}, {Title: "IN FLIGHT", Align: module.AlignRight}, {Title: "FAILS", Align: module.AlignRight}}}
	for _, u := range ups {
		sev := module.SevNone
		if u.Fails > 0 {
			sev = module.SevWarn
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: u.Address}, {Text: strconv.Itoa(u.NumRequests)}, {Text: strconv.Itoa(u.Fails), Severity: sev}})
	}
	return t
}
