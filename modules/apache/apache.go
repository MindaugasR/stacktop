// Package apache watches an Apache httpd server: the mod_status page
// (workers, requests/s, traffic, scoreboard) and the access and error logs.
// It finds log paths and formats by reading the config, never by running httpd.
package apache

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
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
	defaultStatus   = "http://127.0.0.1/server-status?auto"

	idStats      = "apache.stats"
	idWorkers    = "apache.workers"
	idBusy       = "apache.busy"
	idRate       = "apache.rate"
	idThroughput = "apache.throughput"
	idCPU        = "apache.cpu"
	idScoreboard = "apache.scoreboard"
	idAccess     = "apache.access"
	idErrors     = "apache.errors"

	// HintStatus explains how to turn mod_status on.
	HintStatus = "enable mod_status (a2enmod status) and allow 127.0.0.1 on a <Location \"/server-status\"> with SetHandler server-status"
	// HintDuration is shown when the LogFormat has no timing information.
	HintDuration = "add %D to LogFormat for request durations"
)

var statusWidgets = []string{idStats, idWorkers, idBusy, idRate, idThroughput, idCPU, idScoreboard}

// Module implements module.Module.
type Module struct {
	tickEvery time.Duration // 1s; tests shorten it

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New returns the apache module.
func New() *Module { return &Module{tickEvery: time.Second} }

// Name implements module.Module.
func (*Module) Name() string { return "apache" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"default", "prod", "dev", "tv"}
	w := func(id, title string, t module.WidgetType, desc string, in []string) module.WidgetSpec {
		return module.WidgetSpec{ID: id, Title: title, Type: t, Description: desc, DefaultIn: in}
	}
	return []module.WidgetSpec{
		w(idStats, "apache", module.Stat, "Version, uptime, workers, requests/s and traffic from mod_status", def),
		w(idWorkers, "workers", module.Gauge, "Busy workers out of all worker slots", def),
		w(idBusy, "busy workers", module.Sparkline, "Busy workers over time", nil),
		w(idRate, "requests/s", module.Sparkline, "Requests per second over time (mod_status)", def),
		w(idThroughput, "traffic", module.Sparkline, "Bytes sent per second over time (mod_status)", nil),
		w(idCPU, "apache cpu", module.Sparkline, "CPU used by Apache over time (mod_status CPULoad)", nil),
		w(idScoreboard, "scoreboard", module.Table, "Workers per state: waiting, sending, reading, keepalive, ...", []string{"dev"}),
		w("apache.requests", "requests", module.Table, "Latest requests from the access log", def),
		w("apache.traffic", "log requests/s", module.Sparkline, "Requests per second from the access log", nil),
		w("apache.bandwidth", "log bandwidth", module.Sparkline, "Bytes sent per second from the access log", nil),
		w("apache.status", "status", module.Stat, "Status classes and timing over the last minute (access log)", def),
		w("apache.codes", "status codes", module.Table, "Exact status codes of the last 5 minutes", nil),
		w("apache.slowest", "slowest", module.Table, "Slowest requests of the last 5 minutes (needs %D in LogFormat)", []string{"dev"}),
		w("apache.top", "top paths", module.Table, "Busiest paths of the last 5 minutes", nil),
		w("apache.clients", "top clients", module.Table, "Busiest client addresses of the last 5 minutes", nil),
		w("apache.flow", "apache traffic", module.Flow, "This server's part of the traffic map: requests in, how they ended, static files (access log)", nil),
		w(idAccess, "access log", module.LogStream, "The access log, line by line", nil),
		w(idErrors, "errors", module.LogStream, "Apache error log", def),
	}
}

// Detect implements module.Module.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	running := slices.Contains(env.Processes(), "apache2") || slices.Contains(env.Processes(), "httpd")
	var confPath string
	for _, p := range configCandidates {
		if _, err := env.Stat(p); err == nil {
			confPath = p
			break
		}
	}
	if !running && confPath == "" {
		return module.Detection{}
	}
	d := module.Detection{Found: true, Details: map[string]string{}}
	switch {
	case running && confPath != "":
		d.Confidence = 1
	case running:
		d.Confidence = 0.9
	default:
		d.Confidence = 0.7
	}

	var hints []string
	access, errLog := "", ""
	tmpl := combinedTemplate
	statusURL := defaultStatus
	statusOn := false
	if confPath != "" {
		d.Details["config"] = confPath
		conf, err := loadConf(env, confPath)
		if err != nil {
			hints = append(hints, fmt.Sprintf("cannot read %s (%v); assuming default log paths", confPath, err))
		} else {
			statusOn = conf.status
			if ups := webflow.Dedup(conf.upstreams); len(ups) > 0 {
				d.Details["upstreams"] = webflow.Encode(ups)
			}
			for _, cl := range conf.access {
				if p := conf.expand(env, cl.path); p != "" {
					access = p
					if t, ok := conf.formats[cl.format]; ok {
						tmpl = t
					} else if cl.format == "common" {
						tmpl = commonTemplate
					} else if cl.format != "combined" {
						tmpl = cl.format // an inline format string
					}
					break
				}
			}
			for _, e := range conf.errorLogs {
				if p := conf.expand(env, e); p != "" {
					errLog = p
					break
				}
			}
			if conf.statusPath != "" {
				statusURL = "http://127.0.0.1" + conf.statusPath + "?auto"
			}
			if len(conf.listen) > 0 {
				if port := listenPort(conf.listen[0]); port != "" && port != "80" {
					statusURL = strings.Replace(statusURL, "127.0.0.1", "127.0.0.1:"+port, 1)
				}
			}
		}
	}
	if access == "" {
		access = firstExisting(env, "/var/log/apache2/access.log", "/var/log/httpd/access_log", "/var/log/apache2/access_log", "/usr/local/apache2/logs/access_log")
	}
	if errLog == "" {
		errLog = firstExisting(env, "/var/log/apache2/error.log", "/var/log/httpd/error_log", "/var/log/apache2/error_log", "/usr/local/apache2/logs/error_log")
	}
	if access == "" {
		hints = append(hints, "access log not found; set modules.apache.access_log")
	}
	d.Details["access_log"] = access
	d.Details["error_log"] = errLog
	d.Details["log_format"] = tmpl
	d.Details["status_url"] = statusURL
	if f, err := compileFormat(tmpl); err != nil {
		hints = append(hints, "LogFormat could not be parsed: "+err.Error())
	} else if !f.HasDuration {
		hints = append(hints, HintDuration)
	}
	if running && !statusOn && confPath != "" {
		hints = append(hints, HintStatus)
	}
	d.Hint = strings.Join(hints, "; ")
	if d.Hint != "" {
		d.Details["hint"] = d.Hint
	}
	return d
}

func listenPort(l string) string {
	if i := strings.LastIndexByte(l, ':'); i >= 0 {
		return l[i+1:]
	}
	return l
}

func firstExisting(env module.DetectEnv, paths ...string) string {
	for _, p := range paths {
		if _, err := env.Stat(p); err == nil {
			return p
		}
	}
	if len(paths) > 0 {
		return paths[0]
	}
	return ""
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("apache: already started")
	}
	cfg := rt.Config
	str := func(key, def string) string {
		if v := cfg.String(key, def); v != "auto" && v != "" {
			return v
		}
		return def
	}
	wantStatus := slices.ContainsFunc(rt.Widgets, func(id string) bool { return slices.Contains(statusWidgets, id) })
	wantParsed := weblog.WantsAny("apache", rt.Widgets)
	wantAccess := wantParsed || slices.Contains(rt.Widgets, idAccess)
	wantError := slices.Contains(rt.Widgets, idErrors)

	var format *logFormat
	if wantAccess {
		f, err := compileFormat(str("log_format", combinedTemplate))
		if err != nil {
			return err
		}
		format = f
	}

	ctx, cancel := context.WithCancel(ctx)
	var problems []string
	started := 0

	if wantAccess {
		p := str("access_log", "/var/log/apache2/access.log")
		// Tail fans the same file out to every caller.
		raw, err := rt.Services.Tail(ctx, p, module.TailOptions{})
		if err != nil {
			problems = append(problems, services.DescribeFileError(p, err))
		} else {
			started++
			if wantParsed {
				agg := weblog.New(weblog.Options{
					Prefix: "apache", Widgets: rt.Widgets, Parse: format.Parse, Runtime: rt,
					SetupHint: "set modules.apache.log_format to your LogFormat string",
					Upstreams: webflow.Decode(rt.Config.String("upstreams", "")),
				})
				m.wg.Add(1)
				go func() {
					defer m.wg.Done()
					agg.Run(ctx, raw, m.tickEvery)
				}()
			}
			if slices.Contains(rt.Widgets, idAccess) {
				if lines, err := rt.Services.Tail(ctx, p, module.TailOptions{}); err == nil {
					m.followAccess(rt, format, lines)
				}
			}
		}
	}
	if wantError {
		p := str("error_log", "/var/log/apache2/error.log")
		ch, err := rt.Services.Tail(ctx, p, module.TailOptions{})
		if err != nil {
			problems = append(problems, services.DescribeFileError(p, err))
		} else {
			started++
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				for line := range ch {
					rt.Emit.Emit(idErrors, parseErrorLine(line.Text, line.Time))
				}
			}()
		}
	}
	if wantStatus {
		c, err := newStatusClient(cfg, str("status_url", defaultStatus))
		if err != nil {
			cancel()
			return err
		}
		started++
		every := max(cfg.Duration("interval", defaultInterval), minInterval)
		poll := &poller{rt: rt, c: c, show: map[string]bool{}}
		for _, id := range rt.Widgets {
			poll.show[id] = true
		}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			poll.run(ctx, every)
		}()
	}
	if started == 0 && len(problems) > 0 {
		cancel()
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "cannot read " + problems[0]})
		return nil // a Warn with a hint, not a failure (SPEC §11)
	}
	m.cancel = cancel
	switch hint := cfg.String("hint", ""); {
	case len(problems) > 0:
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "cannot read " + problems[0]})
	case hint != "":
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: hint})
	default:
		rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "watching apache"})
	}
	return nil
}

// followAccess emits the raw access log as a log stream.
func (m *Module) followAccess(rt module.Runtime, f *logFormat, ch <-chan module.Line) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		for l := range ch {
			ll := module.LogLine{Time: l.Time, Source: "apache.access", Text: l.Text}
			if e, ok := f.Parse(l.Text); ok {
				switch {
				case e.Status >= 500:
					ll.Level = module.LevelError
				case e.Status >= 400:
					ll.Level = module.LevelWarn
				default:
					ll.Level = module.LevelInfo
				}
			}
			rt.Emit.Emit(idAccess, ll)
		}
	}()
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

// ---- mod_status ----

type statusClient struct {
	url, user, pass string
	hc              *http.Client
}

func newStatusClient(cfg module.Config, url string) (*statusClient, error) {
	c := &statusClient{url: url, user: cfg.String("username", ""), pass: cfg.String("password", "")}
	if f := cfg.String("password_file", ""); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("apache: password_file: %w", err)
		}
		c.pass = strings.TrimRight(string(b), "\r\n")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: cfg.Bool("insecure_skip_verify", false)}} //nolint:gosec // opt-in for self-signed local certs
	c.hc = &http.Client{Timeout: 5 * time.Second, Transport: tr}
	return c, nil
}

type statusError struct {
	code int
	msg  string
}

func (e *statusError) Error() string { return e.msg }

func (c *statusClient) fetch(ctx context.Context) (status, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return status{}, err
	}
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return status{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusForbidden:
			return status{}, &statusError{resp.StatusCode, c.url + ": 403 forbidden; allow this host in the <Location> of server-status (Require local) or set username/password"}
		case http.StatusUnauthorized:
			return status{}, &statusError{resp.StatusCode, c.url + ": 401; set modules.apache.username and password"}
		case http.StatusNotFound:
			return status{}, &statusError{resp.StatusCode, c.url + ": 404; " + HintStatus}
		}
		return status{}, &statusError{resp.StatusCode, fmt.Sprintf("%s: HTTP %d", c.url, resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return status{}, err
	}
	s, ok := parseStatus(string(body))
	if !ok {
		return status{}, &statusError{msg: c.url + ": not a mod_status page (add ?auto to the URL)"}
	}
	return s, nil
}

type poller struct {
	rt   module.Runtime
	c    *statusClient
	show map[string]bool

	prev    status
	prevAt  time.Time
	hasPrev bool
	failing bool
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
	s, err := p.c.fetch(ctx)
	if err != nil {
		if ctx.Err() == nil && !p.failing {
			p.failing = true
			p.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: err.Error()})
		}
		return
	}
	if p.failing {
		p.failing = false
		p.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
	}
	now := p.rt.Services.Clock().Now()
	p.publish(s, now)
}

func (p *poller) publish(s status, now time.Time) {
	var rps, bps float64
	haveRate := false
	if p.hasPrev {
		dt := now.Sub(p.prevAt).Seconds()
		if dt > 0 && s.TotalAccesses >= p.prev.TotalAccesses && s.Uptime >= p.prev.Uptime {
			rps = (s.TotalAccesses - p.prev.TotalAccesses) / dt
			bps = (s.TotalKBytes - p.prev.TotalKBytes) * 1024 / dt
			haveRate = true
		}
	}
	p.prev, p.prevAt, p.hasPrev = s, now, true

	total := s.Busy + s.Idle
	if len(s.Scoreboard) > 0 {
		total = len(s.Scoreboard)
	}
	p.emit(idStats, p.stats(s, rps, bps, haveRate, total))
	if s.HasWorkers && total > 0 {
		sev := module.SevNone
		switch pct := float64(s.Busy) / float64(total); {
		case pct >= 0.9:
			sev = module.SevError
		case pct >= 0.7:
			sev = module.SevWarn
		}
		p.emit(idWorkers, module.GaugeData{Label: fmt.Sprintf("%d / %d busy", s.Busy, total), Value: float64(s.Busy), Max: float64(total), Severity: sev})
		p.emit(idBusy, module.SparklineData{Label: fmt.Sprintf("%d busy", s.Busy), Point: float64(s.Busy), Unit: "workers"})
	}
	if haveRate {
		p.emit(idRate, module.SparklineData{Label: fmt.Sprintf("%.1f req/s", rps), Point: rps, Unit: "req/s"})
		p.emit(idThroughput, module.SparklineData{Label: module.FormatBytes(bps) + "/s", Point: bps, Unit: "B/s"})
	}
	p.emit(idCPU, module.SparklineData{Label: fmt.Sprintf("%.1f%%", s.CPULoad), Point: s.CPULoad, Unit: "%"})
	if s.Scoreboard != "" {
		p.emit(idScoreboard, scoreboardTable(s.Scoreboard))
	}
}

func (p *poller) stats(s status, rps, bps float64, haveRate bool, total int) module.StatData {
	var items []module.KV
	add := func(k, v string) { items = append(items, module.KV{Key: k, Value: v}) }
	if s.Version != "" {
		add("version", s.Version)
	}
	if s.MPM != "" {
		add("mpm", s.MPM)
	}
	if s.Uptime > 0 {
		add("uptime", (time.Duration(s.Uptime) * time.Second).String())
	}
	if s.HasWorkers {
		add("workers", fmt.Sprintf("%d busy / %d idle", s.Busy, s.Idle))
	}
	if haveRate {
		add("requests/s", strconv.FormatFloat(rps, 'f', 1, 64))
		add("traffic", module.FormatBytes(bps)+"/s")
	}
	add("requests", strconv.FormatFloat(s.TotalAccesses, 'f', 0, 64))
	add("sent", module.FormatBytes(s.TotalKBytes*1024))
	if s.CPULoad > 0 {
		add("cpu", fmt.Sprintf("%.1f%%", s.CPULoad))
	}
	if s.HasLoad {
		add("load", fmt.Sprintf("%.2f %.2f %.2f", s.Load1, s.Load5, s.Load15))
	}
	if s.Restart > 0 {
		add("generation", strconv.Itoa(s.Restart)) // grows with every graceful restart
	}
	_ = total
	return module.StatData{Items: items}
}

func scoreboardTable(sb string) module.TableData {
	counts := countScoreboard(sb)
	t := module.TableData{Columns: []module.Column{{Title: "state"}, {Title: "workers", Align: module.AlignRight}, {Title: "share", Align: module.AlignRight}}}
	for _, l := range scoreboardLegend {
		n := counts[l.Char]
		if n == 0 {
			continue
		}
		sev := module.SevNone
		if l.Char == 'W' || l.Char == 'R' {
			sev = module.SevOK
		}
		t.Rows = append(t.Rows, []module.Cell{
			{Text: string(l.Char) + " " + l.Name, Severity: sev},
			{Text: strconv.Itoa(n)},
			{Text: fmt.Sprintf("%.0f%%", float64(n)*100/float64(len(sb)))},
		})
	}
	return t
}
