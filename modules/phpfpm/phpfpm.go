// Package phpfpm shows the state of PHP-FPM pools by asking the pool's status
// page over FastCGI, straight to the FPM socket: no web server in between. It
// also follows the pool's slow log. Read-only.
package phpfpm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stacktop/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	idPool    = "phpfpm.pool"
	idWorkers = "phpfpm.workers"
	idSlow    = "phpfpm.slow"
	idAccess  = "phpfpm.access"
	idErrors  = "phpfpm.errors"
	ctlPool   = "pool"

	defaultInterval = 2 * time.Second
	minInterval     = 500 * time.Millisecond
	reqTimeout      = 2 * time.Second
)

var poolGlobs = []string{
	"/etc/php/*/fpm/pool.d/*.conf",
	"/etc/php-fpm.d/*.conf",
	"/etc/php*/php-fpm.d/*.conf",
	"/etc/php*/fpm/pool.d/*.conf",
	"/usr/local/etc/php-fpm.d/*.conf",
	"/opt/remi/php*/root/etc/php-fpm.d/*.conf",
}

// Module implements module.Module and module.Controllable.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	rt     module.Runtime
	pools  []pool
	sel    string // label of the pool in view
	kick   chan struct{}
}

// New returns the phpfpm module.
func New() *Module { return &Module{kick: make(chan struct{}, 1)} }

// Name implements module.Module.
func (*Module) Name() string { return "phpfpm" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"prod", "dev"}
	return []module.WidgetSpec{
		{ID: idPool, Title: "php-fpm", Type: module.Stat, Description: "Pool state: workers, listen queue, slow requests",
			DefaultIn: def, Detail: []string{idWorkers, idSlow, idAccess, idErrors},
			Controls: []module.ControlSpec{{ID: ctlPool, Label: "pool", Kind: module.Select, Key: "[ ]", Description: "Which pool to show"}}},
		{ID: idWorkers, Title: "requests", Type: module.Table, Description: "Every worker with its current or last request, running ones first", DefaultIn: def},
		{ID: idSlow, Title: "slow requests", Type: module.LogStream, Description: "The pool's slow log", DefaultIn: def},
		{ID: idAccess, Title: "access log", Type: module.LogStream, Description: "The pool's access.log, coloured by HTTP status"},
		{ID: idErrors, Title: "error log", Type: module.LogStream, Description: "php-fpm and PHP errors", DefaultIn: def},
	}
}

// Detect implements module.Module: a php-fpm process, and pool files that tell
// where to ask and whether the status page is enabled.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	running := false
	for _, p := range env.Processes() {
		if strings.HasPrefix(p, "php-fpm") {
			running = true
			break
		}
	}
	if !running {
		return module.Detection{}
	}
	var usable, noStatus []pool
	seen := map[string]bool{}
	for _, g := range poolGlobs {
		files, _ := env.Glob(g)
		sort.Strings(files)
		for _, f := range files {
			if seen[f] {
				continue
			}
			seen[f] = true
			b, err := env.ReadFile(f)
			if err != nil {
				continue
			}
			for _, p := range parsePools(f, b) {
				if p.ErrorLog == "" {
					p.ErrorLog = globalErrorLog(env, f)
				}
				switch {
				case p.Listen == "":
				case p.StatusPath == "":
					noStatus = append(noStatus, p)
				default:
					usable = append(usable, p)
				}
			}
		}
	}
	d := module.Detection{Found: true, Confidence: 1, Details: map[string]string{}}
	if len(usable) > 0 {
		d.Details["pools"] = encodePools(usable)
	}
	if len(usable) == 0 {
		hint := "php-fpm is running; enable its status page with `pm.status_path = /status` in a pool file and reload php-fpm"
		if len(noStatus) > 0 {
			hint = fmt.Sprintf("php-fpm pool [%s] has no status page: set `pm.status_path = /status` in %s and reload php-fpm", noStatus[0].Name, noStatus[0].File)
		}
		d.Hint = hint
		d.Details["hint"] = hint
	}
	return d
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("phpfpm: already started")
	}
	pools, err := decodePools(rt.Config.String("pools", ""))
	if err != nil {
		return err
	}
	if l := rt.Config.String("listen", ""); l != "" { // the user says where the pool is
		pools = []pool{{Name: "custom", Label: "custom", Listen: l, StatusPath: rt.Config.String("status_path", "/status"),
			SlowLog: rt.Config.String("slowlog", ""), AccessLog: rt.Config.String("access_log", ""), ErrorLog: rt.Config.String("error_log", ""), MaxChildren: rt.Config.Int("max_children", 0)}}
	}
	m.rt, m.pools = rt, pools
	m.sel = rt.Config.String("pool", "")
	if len(pools) == 0 {
		msg := rt.Config.String("hint", "no php-fpm pool with a status page was found; set modules.phpfpm.listen and status_path")
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: msg})
		return nil
	}
	ctx, m.cancel = context.WithCancel(ctx)
	every := max(rt.Config.Duration("interval", defaultInterval), minInterval)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.run(ctx, every)
	}()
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

// Control implements module.Controllable.
func (m *Module) Control(ev module.ControlEvent) {
	if ev.Widget != idPool || ev.Control != ctlPool {
		return
	}
	m.mu.Lock()
	m.sel = ev.Value
	m.mu.Unlock()
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// current returns the pool in view: the chosen one, else the first.
func (m *Module) current() pool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.pools {
		if p.Label == m.sel {
			return p
		}
	}
	return m.pools[0]
}

func (m *Module) labels() []string {
	out := make([]string, len(m.pools))
	for i, p := range m.pools {
		out[i] = p.Label
	}
	return out
}

func (m *Module) run(ctx context.Context, every time.Duration) {
	st := &state{m: m}
	failing := false
	do := func() {
		p := m.current()
		m.rt.Emit.Control(idPool, ctlPool, module.ControlState{Options: m.labels(), Value: p.Label})
		st.followSlow(ctx, p)
		st.followPlain(ctx, idAccess, p.AccessLog, p.Name, "this pool has no access.log; set `access.log = /var/log/php-fpm-$pool.access.log` in its pool file", parseAccess, statusPoll(p.StatusPath))
		st.followPlain(ctx, idErrors, p.ErrorLog, p.Name, "no error log file found (php-fpm may log to syslog); set `error_log` under modules.phpfpm", parseError, nil)
		err := st.poll(ctx, p)
		switch {
		case err != nil && ctx.Err() == nil && !failing:
			failing = true
			m.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(p, err)})
		case err == nil && failing:
			failing = false
			m.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
		}
	}
	do()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			st.stopSlow()
			st.stopPlain(idAccess)
			st.stopPlain(idErrors)
			return
		case <-t.C:
			do()
		case <-m.kick:
			do()
		}
	}
}

// describe turns an error into a message with a hint (SPEC §11).
func describe(p pool, err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return fmt.Sprintf("%s: permission denied. The socket belongs to the pool's user (usually www-data): add this user to that group, or set listen.acl_users", p.Listen)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Sprintf("%s: not found, is php-fpm running?", p.Listen)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return fmt.Sprintf("%s: no answer from the pool (timeout)", p.Listen)
	}
	if strings.Contains(err.Error(), "pool answered") || strings.Contains(err.Error(), "status JSON") {
		return fmt.Sprintf("pool [%s]: %v. Check `pm.status_path = %s` in %s and that php-fpm was reloaded", p.Name, err, p.StatusPath, p.File)
	}
	return fmt.Sprintf("php-fpm [%s]: %v", p.Label, err)
}

// ---- polling ----

type fpmStatus struct {
	Pool           string `json:"pool"`
	Manager        string `json:"process manager"`
	StartSince     int64  `json:"start since"`
	Accepted       uint64 `json:"accepted conn"`
	ListenQueue    int    `json:"listen queue"`
	MaxListenQueue int    `json:"max listen queue"`
	Idle           int    `json:"idle processes"`
	Active         int    `json:"active processes"`
	Total          int    `json:"total processes"`
	MaxActive      int    `json:"max active processes"`
	MaxChildrenHit int    `json:"max children reached"`
	SlowRequests   uint64 `json:"slow requests"`
	Processes      []proc `json:"processes"`
}

type proc struct {
	PID        int     `json:"pid"`
	State      string  `json:"state"`
	StartSince int64   `json:"start since"`
	Requests   uint64  `json:"requests"`
	Duration   int64   `json:"request duration"` // microseconds
	Method     string  `json:"request method"`
	URI        string  `json:"request uri"`
	Script     string  `json:"script"`
	CPU        float64 `json:"last request cpu"`
	Memory     uint64  `json:"last request memory"`
}

type state struct {
	m        *Module
	prevPool string
	prevConn uint64
	prevAt   time.Time
	prevSlow uint64
	slow     *slowFollower
	tails    map[string]*plainFollower
}

func (s *state) poll(ctx context.Context, p pool) error {
	full := slices.Contains(s.m.rt.Widgets, idWorkers)
	query := "json"
	if full {
		query = "json&full"
	}
	conn, err := dial(p.Listen, reqTimeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	finished := make(chan struct{})
	defer close(finished)
	go func() { // honor cancellation while waiting for the pool
		select {
		case <-ctx.Done():
			conn.Close()
		case <-finished:
		}
	}()
	body, err := fcgiGet(conn, p.StatusPath, query, reqTimeout)
	if err != nil {
		return err
	}
	var st fpmStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return fmt.Errorf("status JSON expected, got %.60q", strings.TrimSpace(string(body)))
	}
	now := s.m.rt.Services.Clock().Now()
	var rate float64
	if s.prevPool == p.Label && s.prevConn <= st.Accepted && !s.prevAt.IsZero() {
		if dt := now.Sub(s.prevAt).Seconds(); dt > 0 {
			rate = float64(st.Accepted-s.prevConn) / dt
		}
	}
	slowUp := s.prevPool == p.Label && st.SlowRequests > s.prevSlow
	s.prevPool, s.prevConn, s.prevAt, s.prevSlow = p.Label, st.Accepted, now, st.SlowRequests

	s.m.rt.Emit.Emit(idPool, module.StatData{Items: poolItems(st, p, rate, slowUp)})
	if full {
		s.m.rt.Emit.Emit(idWorkers, workerTable(withoutStatusPolls(st.Processes, p.StatusPath)))
	}
	return nil
}

func poolItems(st fpmStatus, p pool, rate float64, slowUp bool) []module.KV {
	sev := func(cond bool, s module.Severity) module.Severity {
		if cond {
			return s
		}
		return module.SevNone
	}
	workers := fmt.Sprintf("%d active, %d idle, %d total", st.Active, st.Idle, st.Total)
	saturated := false
	if p.MaxChildren > 0 {
		workers += fmt.Sprintf(" of %d", p.MaxChildren)
		saturated = st.Active >= p.MaxChildren
	}
	return []module.KV{
		{Key: "pool", Value: fmt.Sprintf("%s (%s)", cmpOr(st.Pool, p.Name), st.Manager)},
		{Key: "uptime", Value: humanSeconds(st.StartSince)},
		{Key: "requests", Value: fmt.Sprintf("%d  (%.1f/s)", st.Accepted, rate)},
		{Key: "workers", Value: workers, Severity: sev(saturated, module.SevError)},
		{Key: "max active", Value: fmt.Sprint(st.MaxActive)},
		{Key: "listen queue", Value: fmt.Sprintf("%d (max %d)", st.ListenQueue, st.MaxListenQueue), Severity: sev(st.ListenQueue > 0, module.SevError)},
		{Key: "children limit hit", Value: fmt.Sprint(st.MaxChildrenHit), Severity: sev(st.MaxChildrenHit > 0, module.SevWarn)},
		{Key: "slow requests", Value: fmt.Sprint(st.SlowRequests), Severity: sev(slowUp, module.SevWarn)},
	}
}

// workerTable lists workers, busiest first.
func workerTable(ps []proc) module.TableData {
	sort.SliceStable(ps, func(i, j int) bool {
		ai, aj := ps[i].State == "Running", ps[j].State == "Running"
		if ai != aj {
			return ai
		}
		if ps[i].Duration != ps[j].Duration {
			return ps[i].Duration > ps[j].Duration
		}
		return ps[i].PID < ps[j].PID
	})
	td := module.TableData{Columns: []module.Column{
		{Title: "PID", Align: module.AlignRight}, {Title: "STATE"}, {Title: "REQS", Align: module.AlignRight},
		{Title: "TIME", Align: module.AlignRight}, {Title: "CPU%", Align: module.AlignRight}, {Title: "MEM", Align: module.AlignRight},
		{Title: "REQUEST"},
	}}
	for _, w := range ps {
		sev := module.SevNone
		if w.State == "Running" && w.Duration > 5_000_000 {
			sev = module.SevWarn
		}
		req := strings.TrimSpace(w.Method + " " + w.URI)
		if req == "" {
			req = "-"
		}
		td.Rows = append(td.Rows, []module.Cell{
			{Text: fmt.Sprint(w.PID)}, {Text: w.State}, {Text: fmt.Sprint(w.Requests)},
			{Text: micros(w.Duration), Severity: sev}, {Text: fmt.Sprintf("%.1f", w.CPU)}, {Text: module.FormatBytes(float64(w.Memory))},
			{Text: req},
		})
	}
	return td
}

func micros(us int64) string {
	d := time.Duration(us) * time.Microsecond
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%dµs", us)
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

func humanSeconds(s int64) string {
	d := time.Duration(s) * time.Second
	days, h, m := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %dm", days, h, m)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm %ds", m, int(d.Seconds())%60)
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// withoutStatusPolls drops workers whose current request is our own status
// poll; showing it would put stacktop itself at the top of every table.
func withoutStatusPolls(ps []proc, statusPath string) []proc {
	out := make([]proc, 0, len(ps))
	for _, w := range ps {
		if w.State == "Running" && statusPath != "" && strings.HasPrefix(w.URI, statusPath) {
			continue
		}
		out = append(out, w)
	}
	return out
}

// globalErrorLog reads error_log from the php-fpm.conf that sits above a pool.d
// directory (/etc/php/8.1/fpm/php-fpm.conf, or /etc/php-fpm.conf).
func globalErrorLog(env module.DetectEnv, poolFile string) string {
	dir := path.Dir(path.Dir(poolFile))
	for _, f := range []string{dir + "/php-fpm.conf", "/etc/php-fpm.conf"} {
		if b, err := env.ReadFile(f); err == nil {
			return parseGlobalErrorLog(b)
		}
	}
	return ""
}
