// Package nginx follows nginx access and error logs. It finds the log paths
// and the log_format by parsing nginx.conf (never by executing nginx).
package nginx

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/internal/webflow"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	defaultAccessLog = "/var/log/nginx/access.log"
	defaultErrorLog  = "/var/log/nginx/error.log"
	// HintRequestTime is shown when the log format has no timing information.
	HintRequestTime = "add $request_time to log_format for durations"
)

var configCandidates = []string{
	"/etc/nginx/nginx.conf", "/usr/local/nginx/conf/nginx.conf", "/usr/local/etc/nginx/nginx.conf",
}

// Module implements module.Module.
type Module struct {
	tickEvery time.Duration // 1s; tests shorten it

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New returns the nginx module.
func New() *Module { return &Module{tickEvery: time.Second} }

// Name implements module.Module.
func (*Module) Name() string { return "nginx" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"default", "prod", "dev", "tv"}
	return []module.WidgetSpec{
		{ID: "nginx.requests", Title: "requests", Type: module.Table, Description: "Latest requests", DefaultIn: def},
		{ID: "nginx.traffic", Title: "traffic", Type: module.Sparkline, Description: "Requests per second", DefaultIn: def},
		{ID: "nginx.flow", Title: "nginx traffic", Type: module.Flow, Description: "This server's part of the traffic map: requests in, how they ended, static files and where the rest is passed on (access log and nginx.conf)"},
		{ID: "nginx.status", Title: "status", Type: module.Stat, Description: "Status classes and timing over the last minute", DefaultIn: def},
		{ID: "nginx.slowest", Title: "slowest", Type: module.Table, Description: "Slowest requests of the last 5 minutes (needs $request_time)", DefaultIn: []string{"dev"}},
		{ID: "nginx.errors", Title: "errors", Type: module.LogStream, Description: "nginx error log", DefaultIn: def},
	}
}

// Detect implements module.Module.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	running := slices.Contains(env.Processes(), "nginx")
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
		d.Confidence = 0.7 // installed but not running
	}

	cfg := nginxConfig{formats: map[string]logFormatDef{}}
	var hints []string
	if confPath != "" {
		d.Details["config"] = confPath
		l := &loader{env: env, baseDir: path.Dir(confPath)}
		dirs, err := l.load(confPath, 0)
		if err != nil {
			hints = append(hints, fmt.Sprintf("cannot read %s (%v); assuming default log paths", confPath, err))
		} else {
			cfg = extract(dirs)
		}
	} else {
		hints = append(hints, "nginx.conf not found; assuming default log paths")
	}

	access := defaultAccessLog
	formatName := "combined"
	if a, ok := cfg.pickAccess(); ok {
		access, formatName = a.path, a.format
	}
	errLog := defaultErrorLog
	if e, ok := cfg.pickError(); ok {
		errLog = e
	}
	def, known := cfg.formats[formatName]
	if !known {
		def = logFormatDef{template: combinedTemplate, escape: "default"}
		if formatName != "combined" {
			hints = append(hints, fmt.Sprintf("log_format %q not found in the config; assuming combined", formatName))
		}
	}
	d.Details["access_log"] = access
	d.Details["error_log"] = errLog
	d.Details["format_name"] = formatName
	d.Details["log_format"] = def.template
	d.Details["escape"] = def.escape
	if len(cfg.upstreams) > 0 {
		d.Details["upstreams"] = webflow.Encode(cfg.upstreams)
	}

	switch f, err := compileFormat(def.template); {
	case def.escape == "json":
		hints = append(hints, "log_format uses escape=json, which is not supported yet")
	case err != nil:
		hints = append(hints, "log_format could not be parsed: "+err.Error())
	case !f.hasRequestTime:
		hints = append(hints, HintRequestTime)
	}
	d.Hint = strings.Join(hints, "; ")
	if d.Hint != "" {
		d.Details["hint"] = d.Hint
	}
	return d
}

var accessWidgets = []string{"nginx.requests", "nginx.traffic", "nginx.status", "nginx.slowest", "nginx.flow"}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("nginx: already started")
	}
	cfg := rt.Config
	str := func(key, def string) string {
		if v := cfg.String(key, def); v != "auto" && v != "" {
			return v
		}
		return def
	}
	wantAccess := slices.ContainsFunc(rt.Widgets, func(id string) bool { return slices.Contains(accessWidgets, id) })
	wantError := slices.Contains(rt.Widgets, "nginx.errors")

	var format *logFormat
	if wantAccess {
		tmpl := str("log_format", combinedTemplate)
		if cfg.String("escape", "") == "json" && cfg.String("log_format", "") == "" {
			// Detection already explained this with a hint; keep the widgets
			// alive but empty rather than failing.
			tmpl = combinedTemplate
		}
		f, err := compileFormat(tmpl)
		if err != nil {
			return err
		}
		format = f
	}

	ctx, cancel := context.WithCancel(ctx)
	var problems []string
	started := 0

	if wantAccess {
		p := str("access_log", defaultAccessLog)
		ch, err := rt.Services.Tail(ctx, p, module.TailOptions{})
		if err != nil {
			problems = append(problems, services.DescribeFileError(p, err))
			explain(rt, accessWidgets, problems[len(problems)-1], "access_log")
		} else {
			started++
			agg := newAggregator(rt, format, rt.Widgets)
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				agg.run(ctx, ch, m.tickEvery)
			}()
		}
	}
	if wantError {
		p := str("error_log", defaultErrorLog)
		ch, err := rt.Services.Tail(ctx, p, module.TailOptions{})
		if err != nil {
			problems = append(problems, services.DescribeFileError(p, err))
			explain(rt, []string{"nginx.errors"}, problems[len(problems)-1], "error_log")
		} else {
			started++
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				for line := range ch {
					rt.Emit.Emit("nginx.errors", parseErrorLine(line.Text, line.Time))
				}
			}()
		}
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
		rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "following logs"})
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

// ---- error log ----

var errorLineRe = regexp.MustCompile(`^(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}) \[(\w+)\] \d+#\d+: (.*)$`)

func errorLevel(s string) module.Level {
	switch s {
	case "debug":
		return module.LevelDebug
	case "info", "notice":
		return module.LevelInfo
	case "warn":
		return module.LevelWarn
	case "error", "crit", "alert", "emerg":
		return module.LevelError
	}
	return module.LevelUnknown
}

// parseErrorLine understands "2026/01/02 03:04:05 [error] 1#1: message". Other
// lines (continuations) are passed through unchanged.
func parseErrorLine(text string, read time.Time) module.LogLine {
	l := module.LogLine{Time: read, Source: "nginx.error", Text: text}
	if m := errorLineRe.FindStringSubmatch(text); m != nil {
		if t, err := time.ParseInLocation("2006/01/02 15:04:05", m[1], time.Local); err == nil {
			l.Time = t
		}
		l.Level, l.Text = errorLevel(m[2]), m[3]
	}
	return l
}

// explain fills the widgets that cannot get data with the reason, instead of
// leaving them on "waiting for data".
func explain(rt module.Runtime, ids []string, problem, key string) {
	msg := "cannot read " + problem
	if strings.Contains(problem, "not a regular file") {
		msg += `. In a container nginx logs to stdout: also log to a file (access_log /var/log/nginx/access-file.log main;) and set modules.nginx.` + key + ` to it`
	}
	for _, id := range ids {
		if !slices.Contains(rt.Widgets, id) {
			continue
		}
		switch id {
		case "nginx.requests", "nginx.slowest":
			rt.Emit.Emit(id, module.TableData{Columns: []module.Column{{Title: "NOTE"}}, Rows: [][]module.Cell{{{Text: msg, Severity: module.SevWarn}}}})
		case "nginx.traffic":
			rt.Emit.Emit(id, module.SparklineData{Label: "no data: " + short(problem), Unit: "req/s"})
		case "nginx.status":
			rt.Emit.Emit(id, module.StatData{Items: []module.KV{{Key: "note", Value: msg, Severity: module.SevWarn}}})
		case "nginx.errors":
			rt.Emit.Emit(id, module.LogLine{Level: module.LevelWarn, Source: "stacktop", Text: msg})
		}
	}
}

// short keeps the part of a problem that fits a sparkline label.
func short(problem string) string {
	if strings.Contains(problem, "not a regular file") {
		return "log is stdout, not a file (see the requests panel)"
	}
	return problem
}
