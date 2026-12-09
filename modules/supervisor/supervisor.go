// Package supervisor watches supervisord through its XML-RPC interface
// (unix socket or HTTP): every program with its state, pid and uptime, plus
// the programs' stdout/stderr logs and supervisord's own log. It only calls
// read-only methods; it never starts, stops or restarts anything.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	defaultInterval = 2 * time.Second
	minInterval     = 500 * time.Millisecond
	defaultSocket   = "unix:///var/run/supervisor.sock"
	maxTails        = 30

	idStats     = "supervisor.stats"
	idProcesses = "supervisor.processes"
	idHealth    = "supervisor.health"
	idProblems  = "supervisor.problems"
	idLogs      = "supervisor.logs"
	idEvents    = "supervisor.events"
)

// Module implements module.Module.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New returns the supervisor module.
func New() *Module { return &Module{} }

// Name implements module.Module.
func (*Module) Name() string { return "supervisor" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"default", "prod", "dev", "tv"}
	return []module.WidgetSpec{
		{ID: idStats, Title: "supervisor", Type: module.Stat, Description: "Version, state and how many programs run, wait or failed", DefaultIn: def},
		{ID: idProcesses, Title: "programs", Type: module.Table, Description: "Every program: state, pid, uptime, restarts seen, last error", DefaultIn: def},
		{ID: idHealth, Title: "running", Type: module.Gauge, Description: "Programs running out of all programs", DefaultIn: []string{"dev"}},
		{ID: idProblems, Title: "problems", Type: module.Table, Description: "Programs that are not running as they should (FATAL, BACKOFF, EXITED unexpectedly)", DefaultIn: []string{"prod"}},
		{ID: idLogs, Title: "program logs", Type: module.LogStream, Description: "stdout and stderr of the programs, merged (modules.supervisor.log_programs narrows it)", DefaultIn: []string{"dev"}},
		{ID: idEvents, Title: "supervisord log", Type: module.LogStream, Description: "supervisord's own log: spawned, exited, gave up, ...", DefaultIn: def},
	}
}

// Detect implements module.Module.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	running := slices.Contains(env.Processes(), "supervisord")
	var file string
	for _, p := range confCandidates {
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
	var c conf
	if file != "" {
		d.Details["config"] = file
		if b, err := env.ReadFile(file); err == nil {
			parseConf(string(b), &c)
			for _, inc := range c.includes { // [include] files = conf.d/*.conf, relative to the config
				pat := inc
				if !strings.HasPrefix(pat, "/") {
					pat = file[:strings.LastIndexByte(file, '/')+1] + pat
				}
				m, _ := env.Glob(pat)
				for _, f := range m {
					if b, err := env.ReadFile(f); err == nil {
						parseConf(string(b), &c)
					}
				}
			}
		}
	}
	target := c.target()
	var hints []string
	if target == "" {
		target = defaultSocket
		if file != "" {
			hints = append(hints, "no [unix_http_server] or [inet_http_server] in the config: the RPC interface is off; add `[unix_http_server] file=/var/run/supervisor.sock`")
		}
	}
	d.Details["url"] = target
	if c.user != "" {
		d.Details["username"] = c.user
	}
	if c.logfile != "" && c.logfile != "AUTO" {
		d.Details["supervisord_log"] = c.logfile
	} else if _, err := env.Stat("/var/log/supervisor/supervisord.log"); err == nil {
		d.Details["supervisord_log"] = "/var/log/supervisor/supervisord.log"
	}
	d.Hint = strings.Join(hints, "; ")
	if d.Hint != "" {
		d.Details["hint"] = d.Hint
	}
	return d
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("supervisor: already started")
	}
	cfg := rt.Config
	target := cfg.String("url", defaultSocket)
	if target == "auto" || target == "" {
		target = defaultSocket
	}
	user, pass := cfg.String("username", ""), cfg.String("password", "")
	if f := cfg.String("password_file", ""); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return fmt.Errorf("supervisor: password_file: %w", err)
		}
		pass = strings.TrimRight(string(b), "\r\n")
	}
	if user != "" && pass == "" {
		pass = passwordFromConf(cfg.String("config", ""), user)
	}
	wantRPC := slices.ContainsFunc(rt.Widgets, func(id string) bool { return id != idEvents })

	ctx, cancel := context.WithCancel(ctx)
	started := 0
	if wantRPC {
		started++
		p := &poller{rt: rt, c: newRPCClient(target, user, pass), show: map[string]bool{}, tails: map[string]context.CancelFunc{},
			only: cfg.Strings("log_programs"), restarts: map[string]int{}, pids: map[string]int64{}}
		for _, id := range rt.Widgets {
			p.show[id] = true
		}
		every := max(cfg.Duration("interval", defaultInterval), minInterval)
		m.wg.Add(1)
		go func() { defer m.wg.Done(); p.run(ctx, every) }()
	}
	var problem string
	if slices.Contains(rt.Widgets, idEvents) {
		path := cfg.String("supervisord_log", "")
		if path == "" || path == "auto" {
			path = "/var/log/supervisor/supervisord.log"
		}
		ch, err := rt.Services.Tail(ctx, path, module.TailOptions{})
		if err != nil {
			problem = services.DescribeFileError(path, err)
		} else {
			started++
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				for l := range ch {
					rt.Emit.Emit(idEvents, parseEventLine(l.Text, l.Time))
				}
			}()
		}
	}
	if started == 0 {
		cancel()
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "cannot read " + problem})
		return nil
	}
	m.cancel = cancel
	switch hint := cfg.String("hint", ""); {
	case problem != "":
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "cannot read " + problem})
	case hint != "":
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: hint})
	default:
		rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "watching supervisord"})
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

// passwordFromConf reads the HTTP password of user from supervisord.conf, so
// it need not be repeated in stacktop's own config. Unreadable means empty.
func passwordFromConf(path, user string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var c conf
	parseConf(string(b), &c)
	if c.user == user {
		return c.pass
	}
	return ""
}

// ---- supervisord log ----

var eventRe = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d),\d+ (\w+) (.*)$`)

func parseEventLine(text string, read time.Time) module.LogLine {
	l := module.LogLine{Time: read, Source: "supervisord", Text: text}
	m := eventRe.FindStringSubmatch(text)
	if m == nil {
		return l
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", m[1], time.Local); err == nil {
		l.Time = t
	}
	switch m[2] {
	case "DEBUG", "TRACE", "BLAT":
		l.Level = module.LevelDebug
	case "INFO":
		l.Level = module.LevelInfo
		if strings.HasPrefix(m[3], "gave up:") || strings.Contains(m[3], "entered FATAL") {
			l.Level = module.LevelError
		}
	case "WARN":
		l.Level = module.LevelWarn
	case "ERRO", "ERROR", "CRIT":
		l.Level = module.LevelError
	}
	l.Text = m[3]
	return l
}

// ---- RPC poller ----

type program struct {
	Name, Group, State, SpawnErr string
	Desc                         string
	PID, Exit                    int64
	Start, Now                   int64
	Stdout, Stderr               string
}

func (p program) full() string {
	if p.Group != "" && p.Group != p.Name {
		return p.Group + ":" + p.Name
	}
	return p.Name
}

func toPrograms(v any) []program {
	arr, _ := v.([]any)
	var out []program
	for _, e := range arr {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, program{
			Name: str(m, "name"), Group: str(m, "group"), State: str(m, "statename"), SpawnErr: str(m, "spawnerr"),
			Desc: str(m, "description"), PID: num(m, "pid"), Exit: num(m, "exitstatus"),
			Start: num(m, "start"), Now: num(m, "now"), Stdout: str(m, "stdout_logfile"), Stderr: str(m, "stderr_logfile"),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].full() < out[j].full() })
	return out
}

type poller struct {
	rt   module.Runtime
	c    *rpcClient
	show map[string]bool
	only []string

	restarts map[string]int
	pids     map[string]int64
	tails    map[string]context.CancelFunc
	failing  bool
	ctx      context.Context
}

func (p *poller) emit(id string, d module.WidgetData) {
	if p.show[id] {
		p.rt.Emit.Emit(id, d)
	}
}

func (p *poller) run(ctx context.Context, every time.Duration) {
	p.ctx = ctx
	p.tick(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			for _, c := range p.tails {
				c()
			}
			return
		case <-t.C:
			p.tick(ctx)
		}
	}
}

func (p *poller) tick(ctx context.Context) {
	v, err := p.c.call(ctx, "supervisor.getAllProcessInfo")
	if err != nil {
		if ctx.Err() == nil && !p.failing {
			p.failing = true
			p.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(p.c, err)})
		}
		return
	}
	if p.failing {
		p.failing = false
		p.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
	}
	progs := toPrograms(v)
	for _, pr := range progs { // a new pid for a known program means it was restarted
		k := pr.full()
		if old, seen := p.pids[k]; seen && pr.PID != 0 && old != 0 && pr.PID != old {
			p.restarts[k]++
		}
		if pr.PID != 0 {
			p.pids[k] = pr.PID
		} else if _, seen := p.pids[k]; !seen {
			p.pids[k] = 0
		}
	}
	p.emit(idProcesses, p.table(progs))
	p.emit(idProblems, problemsTable(progs))
	running := 0
	for _, pr := range progs {
		if pr.State == "RUNNING" {
			running++
		}
	}
	if p.show[idHealth] && len(progs) > 0 {
		sev := module.SevNone
		if running < len(progs) {
			sev = module.SevWarn
		}
		p.emit(idHealth, module.GaugeData{Label: fmt.Sprintf("%d / %d running", running, len(progs)), Value: float64(running), Max: float64(len(progs)), Severity: sev})
	}
	if p.show[idStats] {
		p.emit(idStats, p.stats(ctx, progs, running))
	}
	if p.show[idLogs] {
		p.syncTails(progs)
	}
}

func describe(c *rpcClient, err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "no such file"), strings.Contains(s, "connection refused"):
		return fmt.Sprintf("cannot connect to supervisord at %s (is it running? modules.supervisor.url)", c.url)
	case strings.Contains(s, "permission denied"):
		return "permission denied on the supervisor socket: set `chmod`/`chown` in [unix_http_server] or run stacktop as that group"
	}
	return s
}

func (p *poller) stats(ctx context.Context, progs []program, running int) module.StatData {
	var items []module.KV
	add := func(k, v string) { items = append(items, module.KV{Key: k, Value: v}) }
	if v, err := p.c.call(ctx, "supervisor.getSupervisorVersion"); err == nil {
		if s, ok := v.(string); ok {
			add("version", s)
		}
	}
	if v, err := p.c.call(ctx, "supervisor.getState"); err == nil {
		if m, ok := v.(map[string]any); ok {
			add("state", str(m, "statename"))
		}
	}
	if v, err := p.c.call(ctx, "supervisor.getPID"); err == nil {
		if n, ok := v.(int64); ok {
			add("pid", strconv.FormatInt(n, 10))
		}
	}
	count := map[string]int{}
	for _, pr := range progs {
		count[pr.State]++
	}
	kv := func(label string, n int, sev module.Severity) {
		if n > 0 || label == "running" {
			it := module.KV{Key: label, Value: strconv.Itoa(n)}
			if n > 0 {
				it.Severity = sev
			}
			items = append(items, it)
		}
	}
	kv("running", running, module.SevNone)
	kv("starting", count["STARTING"], module.SevWarn)
	kv("backoff", count["BACKOFF"], module.SevWarn)
	kv("fatal", count["FATAL"], module.SevError)
	kv("exited", count["EXITED"], module.SevWarn)
	kv("stopped", count["STOPPED"], module.SevNone)
	total := 0
	for _, n := range p.restarts {
		total += n
	}
	if total > 0 {
		items = append(items, module.KV{Key: "restarts seen", Value: strconv.Itoa(total), Severity: module.SevWarn})
	}
	return module.StatData{Items: items}
}

func stateSeverity(s string) module.Severity {
	switch s {
	case "RUNNING":
		return module.SevOK
	case "STARTING", "BACKOFF", "STOPPING", "EXITED":
		return module.SevWarn
	case "FATAL", "UNKNOWN":
		return module.SevError
	}
	return module.SevNone
}

func duration(secs int64) string {
	if secs < 0 {
		secs = 0
	}
	return (time.Duration(secs) * time.Second).String()
}

func (p *poller) table(progs []program) module.TableData {
	t := module.TableData{Columns: []module.Column{{Title: "PROGRAM"}, {Title: "STATE"}, {Title: "PID", Align: module.AlignRight},
		{Title: "UPTIME", Align: module.AlignRight}, {Title: "RESTARTS", Align: module.AlignRight}, {Title: "INFO"}}}
	for _, pr := range progs {
		pid, up, info := "", "", ""
		if pr.State == "RUNNING" {
			pid, up = strconv.FormatInt(pr.PID, 10), duration(pr.Now-pr.Start)
		} else {
			info = pr.SpawnErr
			if info == "" {
				info = pr.Desc
			}
			if pr.State == "EXITED" {
				info = fmt.Sprintf("exit status %d", pr.Exit)
			}
		}
		r := ""
		if n := p.restarts[pr.full()]; n > 0 {
			r = strconv.Itoa(n)
		}
		rs := module.SevNone
		if r != "" {
			rs = module.SevWarn
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: pr.full()}, {Text: pr.State, Severity: stateSeverity(pr.State)},
			{Text: pid}, {Text: up}, {Text: r, Severity: rs}, {Text: info}})
	}
	return t
}

func problemsTable(progs []program) module.TableData {
	t := module.TableData{Columns: []module.Column{{Title: "PROGRAM"}, {Title: "STATE"}, {Title: "SINCE", Align: module.AlignRight}, {Title: "WHY"}}}
	for _, pr := range progs {
		switch pr.State {
		case "FATAL", "BACKOFF", "UNKNOWN":
		case "EXITED":
			if pr.Exit == 0 {
				continue // a clean exit of a one-shot program is not a problem
			}
		default:
			continue
		}
		why := pr.SpawnErr
		if why == "" {
			why = fmt.Sprintf("exit status %d", pr.Exit)
		}
		since := ""
		if pr.Now > 0 && pr.Start > 0 {
			since = duration(pr.Now-pr.Start) + " ago"
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: pr.full()}, {Text: pr.State, Severity: stateSeverity(pr.State)}, {Text: since}, {Text: why}})
	}
	return t
}

// syncTails follows the stdout/stderr files of the programs, one tail each,
// and drops tails of files that are no longer in use (restarts rotate them).
func (p *poller) syncTails(progs []program) {
	want := map[string]string{} // path -> source
	for _, pr := range progs {
		if len(p.only) > 0 && !slices.Contains(p.only, pr.Name) && !slices.Contains(p.only, pr.full()) {
			continue
		}
		for _, f := range []struct{ path, stream string }{{pr.Stdout, "out"}, {pr.Stderr, "err"}} {
			if f.path == "" || f.path == "NONE" || f.path == "AUTO" || !strings.HasPrefix(f.path, "/") {
				continue
			}
			want[f.path] = pr.Name + "." + f.stream
		}
	}
	for path, cancel := range p.tails {
		if _, ok := want[path]; !ok {
			cancel()
			delete(p.tails, path)
		}
	}
	paths := make([]string, 0, len(want))
	for path := range want {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if _, ok := p.tails[path]; ok || len(p.tails) >= maxTails {
			continue
		}
		tctx, cancel := context.WithCancel(p.ctx)
		ch, err := p.rt.Services.Tail(tctx, path, module.TailOptions{})
		if err != nil { // unreadable now (permissions, not created yet): retry on the next tick
			cancel()
			continue
		}
		p.tails[path] = cancel
		source := want[path]
		lvl := module.LevelInfo
		if strings.HasSuffix(source, ".err") {
			lvl = module.LevelWarn
		}
		go func() {
			for l := range ch {
				p.rt.Emit.Emit(idLogs, module.LogLine{Time: l.Time, Level: lvl, Source: source, Text: l.Text})
			}
		}()
	}
}
