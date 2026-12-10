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
	"os"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	idPool    = "phpfpm.pool"
	idFlow    = "phpfpm.flow"
	idWorkers = "phpfpm.workers"
	idSlow    = "phpfpm.slow"
	idAccess  = "phpfpm.access"
	idErrors  = "phpfpm.errors"
	idTop     = "phpfpm.top"
	idPools   = "phpfpm.pools"
	idActiveG = "phpfpm.active"
	idRateG   = "phpfpm.rate"
	idQueueG  = "phpfpm.queue"
	idMemG    = "phpfpm.memory"
	idCPUG    = "phpfpm.cpu"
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
			DefaultIn: def, Detail: []string{idWorkers, idSlow, idAccess, idErrors, idTop},
			Controls: []module.ControlSpec{{ID: ctlPool, Label: "pool", Kind: module.Select, Key: "[ ]", Description: "Which pool to show"}}},
		{ID: idWorkers, Title: "requests", Type: module.Table, Description: "Every worker with its current or last request, running ones first", DefaultIn: def},
		{ID: idSlow, Title: "slow requests", Type: module.LogStream, Description: "The pool's slow log", DefaultIn: def},
		{ID: idAccess, Title: "access log", Type: module.LogStream, Description: "The pool's access.log, coloured by HTTP status"},
		{ID: idTop, Title: "top requests (5 min)", Type: module.Table, Description: "Paths from the access log: count, time, 5xx. Ids in paths are folded ({id}); time needs `%{mili}d ms` in access.format"},
		{ID: idPools, Title: "php-fpm pools", Type: module.Table, Description: "Every pool at once: workers, queue, requests/s, slow, memory"},
		{ID: idActiveG, Title: "active workers", Type: module.Sparkline, Description: "Busy workers over time", DefaultIn: def},
		{ID: idRateG, Title: "requests/s", Type: module.Sparkline, Description: "Requests per second over time", DefaultIn: def},
		{ID: idMemG, Title: "php memory", Type: module.Sparkline, Description: "Resident memory (RSS) of the pool's workers over time"},
		{ID: idCPUG, Title: "php cpu", Type: module.Sparkline, Description: "CPU used by the pool's workers over time (100% = one core)"},
		{ID: idQueueG, Title: "listen queue", Type: module.Sparkline, Description: "Requests waiting for a worker over time"},
		{ID: idErrors, Title: "error log", Type: module.LogStream, Description: "php-fpm and PHP errors", DefaultIn: def},
		{ID: idFlow, Title: "php-fpm traffic", Type: module.Flow, Description: "This pool's part of the traffic map: requests per second and how busy the workers are"},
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
		st.followAccess(ctx, p)
		st.followPlain(ctx, idErrors, p.ErrorLog, p.Name, "no error log file found (php-fpm may log to syslog); set `error_log` under modules.phpfpm", parseError, nil, nil)
		err := st.tick(ctx, p)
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
	m       *Module
	slow    *slowFollower
	tails   map[string]*plainFollower
	rates   map[string]*rateState
	graph   string
	top     topAgg
	topPath string
	cpuPrev map[int]uint64
	cpuAt   time.Time
}

// poolResult is one pool's answer in one tick.
type poolResult struct {
	st      fpmStatus
	err     error
	rate    float64
	slowUp  bool
	hasRate bool
}

// rateState is what the previous poll of a pool saw, for counter deltas.
type rateState struct {
	conn, slow uint64
	at         time.Time
}

func (s *state) visible(id string) bool { return slices.Contains(s.m.rt.Widgets, id) }

// tick polls the pool in view, and every pool when the pools table is shown.
// It returns the error of the pool in view.
func (s *state) tick(ctx context.Context, sel pool) error {
	got := map[string]*poolResult{}
	get := func(p pool) *poolResult {
		if r, ok := got[p.Label]; ok {
			return r
		}
		r := &poolResult{}
		r.st, r.err = s.fetch(ctx, p)
		if r.err == nil {
			r.rate, r.slowUp, r.hasRate = s.observe(p, r.st)
		}
		got[p.Label] = r
		return r
	}
	if s.visible(idPools) {
		var rows [][]module.Cell
		for _, p := range s.m.pools {
			rows = append(rows, s.poolRow(ctx, p, get(p)))
		}
		s.m.rt.Emit.Emit(idPools, poolsTable(rows))
	}
	r := get(sel)
	if r.err != nil {
		return r.err
	}
	s.emitSelected(sel, r)
	return nil
}

func (s *state) emitSelected(p pool, r *poolResult) {
	st := r.st
	if s.graph != p.Label {
		for _, id := range []string{idActiveG, idRateG, idQueueG, idMemG, idCPUG} {
			s.m.rt.Emit.Clear(id)
		}
		s.graph = p.Label
		s.cpuPrev = nil
	}
	procs := s.procs(st.Processes)
	rss := rssOf(procs)
	s.m.rt.Emit.Emit(idPool, module.StatData{Items: poolItems(st, p, r.rate, r.slowUp, rss)})
	if s.visible(idFlow) {
		s.m.rt.Emit.Emit(idFlow, flowOf(st, p, r))
	}
	if s.visible(idWorkers) {
		s.m.rt.Emit.Emit(idWorkers, workerTable(withoutStatusPolls(st.Processes, p.StatusPath), rss))
	}
	if s.visible(idActiveG) {
		s.m.rt.Emit.Emit(idActiveG, module.SparklineData{Label: "active", Point: float64(st.Active)})
	}
	if s.visible(idQueueG) {
		s.m.rt.Emit.Emit(idQueueG, module.SparklineData{Label: "queue", Point: float64(st.ListenQueue)})
	}
	if s.visible(idRateG) && r.hasRate {
		s.m.rt.Emit.Emit(idRateG, module.SparklineData{Label: "req/s", Point: r.rate, Unit: "/s"})
	}
	if s.visible(idMemG) {
		var sum uint64
		for _, v := range rss {
			sum += v
		}
		s.m.rt.Emit.Emit(idMemG, module.SparklineData{Label: "rss", Point: float64(sum), Unit: "B"})
	}
	if s.visible(idCPUG) {
		if v, ok := s.cpuPercent(procs); ok {
			s.m.rt.Emit.Emit(idCPUG, module.SparklineData{Label: "cpu", Point: v, Unit: "%"})
		}
	}
	if s.visible(idTop) {
		s.m.rt.Emit.Emit(idTop, s.top.table(s.m.rt.Services.Clock().Now()))
	}
}

// observe turns the counters of a poll into a request rate and a "slow
// requests went up" flag, against the previous poll of the same pool.
func (s *state) observe(p pool, st fpmStatus) (rate float64, slowUp, hasRate bool) {
	now := s.m.rt.Services.Clock().Now()
	if s.rates == nil {
		s.rates = map[string]*rateState{}
	}
	prev := s.rates[p.Label]
	s.rates[p.Label] = &rateState{conn: st.Accepted, slow: st.SlowRequests, at: now}
	if prev == nil || now.Sub(prev.at) > time.Minute || prev.conn > st.Accepted {
		return 0, false, false
	}
	if dt := now.Sub(prev.at).Seconds(); dt > 0 {
		rate, hasRate = float64(st.Accepted-prev.conn)/dt, true
	}
	return rate, st.SlowRequests > prev.slow, hasRate
}

// fetch asks one pool for its status; with the full list of workers.
func (s *state) fetch(ctx context.Context, p pool) (fpmStatus, error) {
	var st fpmStatus
	conn, err := dial(p.Listen, reqTimeout)
	if err != nil {
		return st, err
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
	body, err := fcgiGet(conn, p.StatusPath, "json&full", reqTimeout)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(body, &st); err != nil {
		return st, fmt.Errorf("status JSON expected, got %.60q", strings.TrimSpace(string(body)))
	}
	return st, nil
}

// procs reads the workers' /proc entries, keyed by pid. The status page only
// knows the memory and CPU of the last request, which is often 0.
func (s *state) procs(ps []proc) map[int]module.Process {
	if len(ps) == 0 {
		return nil
	}
	want := make(map[int]bool, len(ps))
	for _, w := range ps {
		want[w.PID] = true
	}
	all, err := s.m.rt.Services.Proc().Processes()
	if err != nil {
		return nil
	}
	out := map[int]module.Process{}
	for _, pr := range all {
		if want[pr.PID] {
			out[pr.PID] = pr
		}
	}
	return out
}

// rssOf maps pid to resident bytes.
func rssOf(procs map[int]module.Process) map[int]uint64 {
	out := make(map[int]uint64, len(procs))
	page := uint64(os.Getpagesize())
	for pid, pr := range procs {
		out[pid] = pr.RSSPages * page
	}
	return out
}

func (s *state) rss(ps []proc) map[int]uint64 { return rssOf(s.procs(ps)) }

// userHz is the unit of /proc CPU times; 100 on every mainstream Linux.
const userHz = 100

// cpuPercent is the CPU the pool's workers used since the previous call, 100
// meaning one full core. Only workers seen both times count, so a worker that
// exits between polls costs a little accuracy rather than a spike.
func (s *state) cpuPercent(procs map[int]module.Process) (float64, bool) {
	now := s.m.rt.Services.Clock().Now()
	prev, prevAt := s.cpuPrev, s.cpuAt
	s.cpuPrev, s.cpuAt = make(map[int]uint64, len(procs)), now
	var ticks uint64
	for pid, pr := range procs {
		cur := pr.UTime + pr.STime
		s.cpuPrev[pid] = cur
		if before, ok := prev[pid]; ok && cur >= before {
			ticks += cur - before
		}
	}
	dt := now.Sub(prevAt).Seconds()
	if prev == nil || dt <= 0 {
		return 0, false
	}
	return float64(ticks) / userHz / dt * 100, true
}

func (s *state) poolRow(_ context.Context, p pool, r *poolResult) []module.Cell {
	if r.err != nil {
		return []module.Cell{{Text: p.Label}, {Text: "unreachable: " + r.err.Error(), Severity: module.SevError}}
	}
	st := r.st
	sev := module.SevNone
	if p.MaxChildren > 0 && st.Active >= p.MaxChildren || st.ListenQueue > 0 {
		sev = module.SevError
	}
	workers := fmt.Sprintf("%d/%d", st.Active, st.Total)
	if p.MaxChildren > 0 {
		workers = fmt.Sprintf("%d/%d of %d", st.Active, st.Total, p.MaxChildren)
	}
	mem := "-"
	var sum uint64
	for _, v := range s.rss(st.Processes) {
		sum += v
	}
	if sum > 0 {
		mem = module.FormatBytes(float64(sum))
	}
	rate := "-"
	if r.hasRate {
		rate = fmt.Sprintf("%.1f", r.rate)
	}
	slowSev := module.SevNone
	if r.slowUp {
		slowSev = module.SevWarn
	}
	return []module.Cell{{Text: p.Label}, {Text: st.Manager}, {Text: workers, Severity: sev},
		{Text: fmt.Sprint(st.ListenQueue), Severity: ifSev(st.ListenQueue > 0, module.SevError)},
		{Text: rate}, {Text: fmt.Sprint(st.SlowRequests), Severity: slowSev}, {Text: mem}}
}

func ifSev(c bool, s module.Severity) module.Severity {
	if c {
		return s
	}
	return module.SevNone
}

func poolsTable(rows [][]module.Cell) module.TableData {
	return module.TableData{
		Columns: []module.Column{{Title: "POOL"}, {Title: "PM"}, {Title: "ACTIVE"}, {Title: "QUEUE", Align: module.AlignRight},
			{Title: "REQ/S", Align: module.AlignRight}, {Title: "SLOW", Align: module.AlignRight}, {Title: "RSS", Align: module.AlignRight}},
		Rows: rows,
	}
}

func poolItems(st fpmStatus, p pool, rate float64, slowUp bool, rss map[int]uint64) []module.KV {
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
	items := []module.KV{
		{Key: "pool", Value: fmt.Sprintf("%s (%s)", cmpOr(st.Pool, p.Name), st.Manager)},
		{Key: "uptime", Value: humanSeconds(st.StartSince)},
		{Key: "requests", Value: fmt.Sprintf("%d  (%.1f/s)", st.Accepted, rate)},
		{Key: "workers", Value: workers, Severity: sev(saturated, module.SevError)},
		{Key: "max active", Value: fmt.Sprint(st.MaxActive)},
		{Key: "listen queue", Value: fmt.Sprintf("%d (max %d)", st.ListenQueue, st.MaxListenQueue), Severity: sev(st.ListenQueue > 0, module.SevError)},
		{Key: "children limit hit", Value: fmt.Sprint(st.MaxChildrenHit), Severity: sev(st.MaxChildrenHit > 0, module.SevWarn)},
		{Key: "slow requests", Value: fmt.Sprint(st.SlowRequests), Severity: sev(slowUp, module.SevWarn)},
	}
	var sum uint64
	for _, v := range rss {
		sum += v
	}
	if sum > 0 {
		// RSS counts shared pages (opcache) once per worker, so the sum overstates.
		items = append(items, module.KV{Key: "memory (RSS)", Value: fmt.Sprintf("%s total, %s per worker", module.FormatBytes(float64(sum)), module.FormatBytes(float64(sum)/float64(len(rss))))})
	}
	return items
}

// workerTable lists workers, busiest first.
func workerTable(ps []proc, rss map[int]uint64) module.TableData {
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
		{Title: "TIME", Align: module.AlignRight}, {Title: "CPU%", Align: module.AlignRight}, {Title: "RSS", Align: module.AlignRight},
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
			{Text: micros(w.Duration), Severity: sev}, {Text: fmt.Sprintf("%.1f", w.CPU)}, {Text: memText(w, rss)},
			{Text: req},
		})
	}
	return td
}

// memText prefers the worker's real RSS over the last request's memory.
func memText(w proc, rss map[int]uint64) string {
	if v, ok := rss[w.PID]; ok && v > 0 {
		return module.FormatBytes(float64(v))
	}
	return module.FormatBytes(float64(w.Memory))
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
// poll and blanks idle workers whose last one was; showing them would put
// stacktop itself in every table.
func withoutStatusPolls(ps []proc, statusPath string) []proc {
	out := make([]proc, 0, len(ps))
	for _, w := range ps {
		if statusPath != "" && strings.HasPrefix(w.URI, statusPath) {
			if w.State == "Running" {
				continue
			}
			w.Method, w.URI = "", "" // an idle worker's last request was our poll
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

// flowOf is php-fpm's part of the traffic map: what the pool handles and how
// close its workers are to the limit. Who sends it requests is the web
// server's to say, and what the application does is the application's.
func flowOf(st fpmStatus, p pool, r *poolResult) module.FlowData {
	n := module.FlowNode{ID: "phpfpm", Label: "php-fpm", Rate: -1, Unit: "req/s"}
	if r.hasRate {
		n.Rate = r.rate
	}
	n.Note = fmt.Sprintf("%d busy", st.Active)
	if p.MaxChildren > 0 {
		n.Note = fmt.Sprintf("%d of %d workers busy", st.Active, p.MaxChildren)
		if st.Active >= p.MaxChildren {
			n.Severity = module.SevError
		}
	} else {
		n.Note += fmt.Sprintf(" of %d workers", st.Total)
	}
	if st.ListenQueue > 0 {
		n.Note += fmt.Sprintf(", %d waiting", st.ListenQueue)
		n.Severity = max(n.Severity, module.SevError)
	} else if r.slowUp {
		n.Severity = max(n.Severity, module.SevWarn)
	}
	return module.FlowData{Nodes: []module.FlowNode{n}}
}
