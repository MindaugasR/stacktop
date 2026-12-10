// Package litespeed watches LiteSpeed Web Server and OpenLiteSpeed through
// their logs: requests, status classes, timing and the traffic map. LiteSpeed
// writes Apache-style access logs, so the same LogFormat language applies.
package litespeed

import (
	"context"
	"errors"
	"slices"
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
	idAccess = "litespeed.access"
	idErrors = "litespeed.errors"
)

// Where LiteSpeed (Enterprise and Open) keep their logs by default.
var (
	accessCandidates = []string{"/usr/local/lsws/logs/access.log", "/usr/local/lsws/logs/access_log", "/var/log/litespeed/access.log"}
	errorCandidates  = []string{"/usr/local/lsws/logs/error.log", "/var/log/litespeed/error.log"}
	rootCandidates   = []string{"/usr/local/lsws/conf/httpd_config.conf", "/usr/local/lsws/conf/httpd_config.xml"}
	processNames     = []string{"litespeed", "openlitespeed", "lshttpd", "lscgid"}
)

// Module implements module.Module.
type Module struct {
	mu        sync.Mutex
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	tickEvery time.Duration
}

// New returns the litespeed module.
func New() *Module { return &Module{tickEvery: time.Second} }

// Name implements module.Module.
func (*Module) Name() string { return "litespeed" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"default", "prod", "dev", "tv"}
	w := func(id, title string, t module.WidgetType, desc string, in []string) module.WidgetSpec {
		return module.WidgetSpec{ID: id, Title: title, Type: t, Description: desc, DefaultIn: in}
	}
	return []module.WidgetSpec{
		w("litespeed.requests", "requests", module.Table, "Latest requests from the access log", def),
		w("litespeed.traffic", "requests/s", module.Sparkline, "Requests per second from the access log", def),
		w("litespeed.bandwidth", "bandwidth", module.Sparkline, "Bytes sent per second from the access log", nil),
		w("litespeed.status", "status", module.Stat, "Status classes and timing over the last minute (access log)", def),
		w("litespeed.codes", "status codes", module.Table, "Exact status codes of the last 5 minutes", nil),
		w("litespeed.slowest", "slowest", module.Table, "Slowest requests of the last 5 minutes (needs %D in the log format)", []string{"dev"}),
		w("litespeed.top", "top paths", module.Table, "Busiest paths of the last 5 minutes", nil),
		w("litespeed.clients", "top clients", module.Table, "Busiest client addresses of the last 5 minutes", nil),
		w("litespeed.flow", "litespeed traffic", module.Flow, "This server's part of the traffic map: requests in, how they ended, static files (access log)", nil),
		w(idAccess, "access log", module.LogStream, "The access log, line by line", nil),
		w(idErrors, "errors", module.LogStream, "LiteSpeed error log", def),
	}
}

func first(env module.DetectEnv, paths []string) string {
	for _, p := range paths {
		if _, err := env.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// Detect implements module.Module: a LiteSpeed process, or its install directory.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	running := false
	for _, p := range env.Processes() {
		if slices.Contains(processNames, p) {
			running = true
		}
	}
	conf := first(env, rootCandidates)
	if !running && conf == "" {
		return module.Detection{}
	}
	d := module.Detection{Found: true, Confidence: 0.7, Details: map[string]string{}}
	if running && conf != "" {
		d.Confidence = 1
	} else if running {
		d.Confidence = 0.9
	}
	if conf != "" {
		d.Details["config"] = conf
	}
	var hints []string
	access, errLog := first(env, accessCandidates), first(env, errorCandidates)
	if access == "" {
		hints = append(hints, "access log not found; set modules.litespeed.access_log (per-virtual-host logs live in the vhost's own directory)")
	}
	d.Details["access_log"], d.Details["error_log"] = access, errLog
	d.Details["log_format"] = weblog.CombinedTemplate
	hints = append(hints, "add %D to the access log format for request durations")
	d.Hint = strings.Join(hints, "; ")
	d.Details["hint"] = d.Hint
	return d
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("litespeed: already started")
	}
	str := func(key, def string) string {
		if v := rt.Config.String(key, def); v != "auto" && v != "" {
			return v
		}
		return def
	}
	wantParsed := weblog.WantsAny("litespeed", rt.Widgets)
	wantAccess := wantParsed || slices.Contains(rt.Widgets, idAccess)
	wantError := slices.Contains(rt.Widgets, idErrors)
	var format *weblog.LogFormat
	if wantAccess {
		f, err := weblog.CompileFormat(str("log_format", weblog.CombinedTemplate))
		if err != nil {
			return err
		}
		format = f
	}
	ctx, cancel := context.WithCancel(ctx)
	var problems []string
	started := 0
	if wantAccess {
		p := str("access_log", accessCandidates[0])
		raw, err := rt.Services.Tail(ctx, p, module.TailOptions{})
		if err != nil {
			problems = append(problems, services.DescribeFileError(p, err))
		} else {
			started++
			if wantParsed {
				agg := weblog.New(weblog.Options{
					Prefix: "litespeed", Widgets: rt.Widgets, Parse: format.Parse, Runtime: rt,
					SetupHint: "set modules.litespeed.log_format to your log format string",
					Upstreams: webflow.Decode(rt.Config.String("upstreams", "")),
				})
				m.wg.Add(1)
				go func() { defer m.wg.Done(); agg.Run(ctx, raw, m.tickEvery) }()
			}
			if slices.Contains(rt.Widgets, idAccess) {
				if lines, err := rt.Services.Tail(ctx, p, module.TailOptions{}); err == nil {
					m.followAccess(rt, format, lines)
				}
			}
		}
	}
	if wantError {
		p := str("error_log", errorCandidates[0])
		ch, err := rt.Services.Tail(ctx, p, module.TailOptions{})
		if err != nil {
			problems = append(problems, services.DescribeFileError(p, err))
		} else {
			started++
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				for line := range ch {
					rt.Emit.Emit(idErrors, parseErrorLine(line))
				}
			}()
		}
	}
	if started == 0 && len(problems) > 0 {
		cancel()
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "cannot read " + problems[0]})
		return nil // a Warn with a hint, not a failure
	}
	m.cancel = cancel
	switch hint := rt.Config.String("hint", ""); {
	case len(problems) > 0:
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "cannot read " + problems[0]})
	case hint != "":
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: hint})
	default:
		rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "watching litespeed"})
	}
	return nil
}

func (m *Module) followAccess(rt module.Runtime, f *weblog.LogFormat, ch <-chan module.Line) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		for l := range ch {
			ll := module.LogLine{Time: l.Time, Source: "litespeed.access", Text: l.Text}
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

// parseErrorLine reads "2026-12-10 10:14:02.123456 [ERROR] [1.2.3.4:5] message".
func parseErrorLine(l module.Line) module.LogLine {
	out := module.LogLine{Time: l.Time, Source: "litespeed", Level: module.LevelInfo, Text: l.Text}
	text := l.Text
	if i := strings.IndexByte(text, '['); i >= 0 {
		if j := strings.IndexByte(text[i:], ']'); j > 0 {
			switch strings.ToUpper(text[i+1 : i+j]) {
			case "ERROR", "CRIT", "ALERT", "EMERG", "FATAL":
				out.Level = module.LevelError
			case "WARN", "WARNING", "NOTICE":
				out.Level = module.LevelWarn
			case "DEBUG":
				out.Level = module.LevelDebug
			}
		}
	}
	return out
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
