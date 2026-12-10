// Package laravel watches a Laravel application from the outside: its log
// (stack traces folded, exceptions grouped), .env and composer.lock facts,
// the queue (Redis driver) and the artisan workers running on the machine.
// It never runs artisan or PHP and never writes anything.
package laravel

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	defaultInterval = 3 * time.Second
	minInterval     = time.Second
	primeBytes      = 1 << 20
	primeShown      = 30
	idleFlush       = 400 * time.Millisecond

	idApp        = "laravel.app"
	idLog        = "laravel.log"
	idExceptions = "laravel.exceptions"
	idLevels     = "laravel.levels"
	idErrors     = "laravel.errors"
	idQueues     = "laravel.queues"
	idQueue      = "laravel.queue"
	idFlow       = "laravel.flow"
	idWorkers    = "laravel.workers"
	ctlProject   = "project"
)

// Module implements module.Module and module.Controllable.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	sel    string
	kick   chan struct{}
}

// New returns the laravel module.
func New() *Module { return &Module{kick: make(chan struct{}, 1)} }

// Name implements module.Module.
func (*Module) Name() string { return "laravel" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"default", "dev", "prod", "tv"}
	w := func(id, title string, t module.WidgetType, desc string, in []string) module.WidgetSpec {
		return module.WidgetSpec{ID: id, Title: title, Type: t, Description: desc, DefaultIn: in}
	}
	app := w(idApp, "laravel", module.Stat, "The app: environment, debug flag, version, packages, maintenance mode, queue and cache drivers, workers", def)
	app.Controls = []module.ControlSpec{{ID: ctlProject, Label: "project", Kind: module.Select, Key: "[ ]", Description: "Which Laravel project to show"}}
	return []module.WidgetSpec{
		app,
		w(idFlow, "laravel traffic", module.Flow, "The app's part of the traffic map: which database, cache, queue and workers it uses (from .env), errors per minute", nil),
		w(idLog, "laravel log", module.LogStream, "storage/logs: one line per entry, stack traces folded, exception class and location in front", def),
		w(idExceptions, "exceptions", module.Table, "Errors and warnings of the last hour grouped by message (ids and numbers folded), most frequent first", []string{"dev", "prod"}),
		w(idLevels, "log levels", module.Stat, "Entries per level over the last hour", nil),
		w(idErrors, "errors/min", module.Sparkline, "Entries of level error or worse in the last minute", []string{"dev", "prod"}),
		w(idQueues, "queues", module.Table, "Redis queues: ready, delayed and reserved jobs (QUEUE_CONNECTION=redis)", []string{"dev", "prod"}),
		w(idQueue, "jobs waiting", module.Sparkline, "Ready jobs in all queues over time", nil),
		w(idWorkers, "workers", module.Table, "Running artisan queue:work, horizon, schedule:work, octane, reverb ... processes of this project", []string{"dev", "prod"}),
		w(idFailed, "failed jobs", module.Table, "The newest rows of the failed_jobs table: job, queue and the first line of the exception", []string{"dev", "prod"}),
		w(idRequests, "requests (telescope)", module.Table, "Laravel Telescope: the newest requests with method, URI, status and duration", []string{"dev"}),
		w(idQueries, "slow queries (telescope)", module.Table, "Laravel Telescope: the newest queries folded by statement, most total time first", []string{"dev"}),
		w(idJobs, "jobs (telescope)", module.Table, "Laravel Telescope: the newest queued jobs with their status", []string{"dev"}),
		w(idSchedule, "schedule", module.Table, "The scheduled tasks read from app/Console/Kernel.php and routes/console.php; with Telescope also when each ran last", []string{"dev", "prod"}),
		w(idMigr, "migrations", module.Table, "Migration files not yet run (database/migrations against the migrations table)", []string{"dev"}),
		w(idSessions, "sessions", module.Stat, "Active sessions, logged-in users and guests (SESSION_DRIVER=database)", nil),
		w(idBatches, "job batches", module.Table, "The newest job batches: progress, failures and state", nil),
		w(idMail, "mail (telescope)", module.Table, "Laravel Telescope: the newest mails sent", nil),
	}
}

// Detect implements module.Module.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	var dirs []string
	add := func(artisan string) {
		dir := filepath.Dir(artisan)
		if _, err := env.Stat(dir + "/bootstrap/app.php"); err != nil {
			return // an artisan file without a Laravel skeleton
		}
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	if pwd := env.Getenv("PWD"); pwd != "" {
		if _, err := env.Stat(pwd + "/artisan"); err == nil {
			add(pwd + "/artisan")
		}
	}
	for _, pat := range []string{"/var/www/artisan", "/var/www/html/artisan", "/var/www/*/artisan", "/var/www/*/current/artisan", "/srv/*/artisan",
		"/srv/www/*/artisan", "/opt/*/artisan", "/home/*/*/artisan", "/home/*/*/current/artisan"} {
		m, _ := env.Glob(pat)
		sort.Strings(m)
		for _, a := range m {
			add(a)
		}
	}
	if len(dirs) == 0 {
		return module.Detection{}
	}
	return module.Detection{Found: true, Confidence: 0.8, Details: map[string]string{"projects": strings.Join(dirs, "|")}}
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("laravel: already started")
	}
	cfg := rt.Config
	var dirs []string
	if p := cfg.String("path", ""); p != "" && p != "auto" {
		dirs = append(dirs, p)
	}
	dirs = append(dirs, cfg.Strings("paths")...)
	if len(dirs) == 0 {
		if s := cfg.String("projects", ""); s != "" {
			dirs = strings.Split(s, "|")
		}
	}
	for i := range dirs {
		dirs[i] = filepath.Clean(strings.Replace(dirs[i], "~", os.Getenv("HOME"), 1))
	}
	if len(dirs) == 0 {
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "no Laravel project found; set modules.laravel.path to the project directory (the one with artisan)"})
		return nil
	}
	p := &poller{m: m, rt: rt, dirs: dirs, show: map[string]bool{}, cfg: cfg}
	for _, id := range rt.Widgets {
		p.show[id] = true
	}
	m.sel = ""
	ctx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	every := max(cfg.Duration("interval", defaultInterval), minInterval)
	m.wg.Add(1)
	go func() { defer m.wg.Done(); p.run(ctx, every) }()
	rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "watching " + strconv.Itoa(len(dirs)) + " project(s)"})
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
	if ev.Widget != idApp || ev.Control != ctlProject {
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

// ---- poller ----

type project struct {
	dir     string
	label   string
	env     map[string]string
	comp    composerInfo
	compMod time.Time

	mu       sync.Mutex
	stats    *stats
	tailPath string
	cancel   context.CancelFunc
	failing  string // last queue problem reported

	workers int // artisan worker processes seen on this machine

	// the application's database (jobs, failed_jobs, Telescope)
	db          appDB
	dbErr       string
	dbTried     time.Time
	dbLast      time.Time
	dbReported  string
	hasTele     bool
	teleChecked time.Time
	failedTotal int64 // -1 when unknown
	pending     int   // pending migrations, -1 unknown
	batchNo     int64
	tasks       []task
	tasksRead   time.Time
	teleSched   []teleEntry
}

type poller struct {
	m    *Module
	rt   module.Runtime
	dirs []string
	show map[string]bool
	cfg  module.Config

	cur *project
	loc *time.Location
	ctx context.Context
	wg  sync.WaitGroup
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

func labels(dirs []string) []string {
	out := make([]string, len(dirs))
	count := map[string]int{}
	for _, d := range dirs {
		count[filepath.Base(d)]++
	}
	for i, d := range dirs {
		out[i] = filepath.Base(d)
		if count[out[i]] > 1 {
			out[i] = d
		}
	}
	return out
}

func (p *poller) run(ctx context.Context, every time.Duration) {
	p.ctx = ctx
	p.tick(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			p.cur.close()
			p.wg.Wait()
			return
		case <-t.C:
			p.tick(ctx)
		case <-p.m.kick:
			p.tick(ctx)
		}
	}
}

// selected returns the directory in view: the chosen one, else the first.
func (p *poller) selected() (string, []string) {
	ls := labels(p.dirs)
	p.m.mu.Lock()
	sel := p.m.sel
	p.m.mu.Unlock()
	for i, l := range ls {
		if l == sel {
			return p.dirs[i], ls
		}
	}
	return p.dirs[0], ls
}

func (p *poller) tick(ctx context.Context) {
	dir, ls := p.selected()
	if p.cur == nil || p.cur.dir != dir {
		p.cur.close()
		p.cur = &project{dir: dir, failedTotal: -1, pending: -1, stats: &stats{window: p.cfg.Duration("window", windowDefault)}}
		for i, d := range p.dirs {
			if d == dir {
				p.cur.label = ls[i]
			}
		}
	}
	pr := p.cur
	p.rt.Emit.Control(idApp, ctlProject, module.ControlState{Options: ls, Value: pr.label})

	if b, err := os.ReadFile(filepath.Join(dir, p.cfg.String("env_file", ".env"))); err == nil {
		pr.env = parseEnv(string(b))
	} else if pr.env == nil {
		pr.env = map[string]string{}
	}
	if fi, err := os.Stat(filepath.Join(dir, "composer.lock")); err == nil && !fi.ModTime().Equal(pr.compMod) {
		pr.comp, pr.compMod = readComposer(dir), fi.ModTime()
	}
	p.loc = location(p.cfg.String("timezone", ""), pr.env)

	now := p.rt.Services.Clock().Now()
	if p.want(idLog, idExceptions, idLevels, idErrors, idFlow) {
		p.followLog(ctx, pr)
	}
	if p.show[idLevels] {
		pr.mu.Lock()
		d := pr.stats.levels(now)
		pr.mu.Unlock()
		p.emit(idLevels, d)
	}
	if p.show[idExceptions] {
		limit := max(p.cfg.Int("exceptions_limit", 15), 1)
		rank := levelRank(p.cfg.String("exceptions_level", "warning"))
		pr.mu.Lock()
		d := pr.stats.exceptions(now, limit, rank)
		pr.mu.Unlock()
		p.emit(idExceptions, d)
	}
	if p.show[idErrors] {
		pr.mu.Lock()
		n := pr.stats.errorsSince(now.Add(-time.Minute))
		pr.mu.Unlock()
		p.emit(idErrors, module.SparklineData{Label: fmt.Sprintf("%d errors/min", n), Point: float64(n), Unit: "err/min"})
	}

	var workers []workerGroup
	if p.want(idWorkers, idApp, idQueues, idFlow) {
		if procs, err := p.rt.Services.Proc().Processes(); err == nil {
			workers = findWorkers(procs, dir, uint64(os.Getpagesize()))
		}
		pr.workers = len(workers)
		p.emit(idWorkers, workersTable(workers))
	}
	if p.show[idFlow] {
		pr.mu.Lock()
		n := pr.stats.errorsSince(now.Add(-time.Minute))
		pr.mu.Unlock()
		p.emit(idFlow, flowOf(pr.env, pr.comp, len(workers), n))
	}
	if p.want(idSchedule, idApp) && time.Since(pr.tasksRead) > 10*time.Second {
		pr.tasks, pr.tasksRead = readSchedule(dir), time.Now()
	}
	if p.wantDB() {
		p.readDB(ctx, pr)
	}
	if p.show[idSchedule] {
		p.emitSchedule(pr, now)
	}
	if p.show[idApp] {
		p.emit(idApp, p.appStat(pr, workers))
	}
	if p.want(idQueues, idQueue) {
		p.readQueues(ctx, pr, len(workers) > 0)
	}
}

func location(name string, env map[string]string) *time.Location {
	if name == "" || name == "auto" {
		name = get(env, "UTC", "APP_TIMEZONE")
	}
	if name == "local" {
		return time.Local
	}
	if l, err := time.LoadLocation(name); err == nil {
		return l
	}
	return time.UTC
}

// ---- log ----

// newestLog picks the file to follow: the configured one, or the most recently
// written *.log in storage/logs (daily channels roll over at midnight).
func newestLog(pr *project, configured string) string {
	if configured != "" && configured != "auto" {
		return configured
	}
	files, _ := filepath.Glob(filepath.Join(pr.dir, "storage", "logs", "*.log"))
	var best string
	var bestT time.Time
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() && (best == "" || fi.ModTime().After(bestT)) {
			best, bestT = f, fi.ModTime()
		}
	}
	return best
}

func (p *poller) followLog(ctx context.Context, pr *project) {
	path := newestLog(pr, p.cfg.String("log_file", ""))
	if path == "" || path == pr.tailPath {
		return
	}
	if pr.cancel != nil {
		pr.cancel()
	}
	tctx, cancel := context.WithCancel(ctx)
	pr.cancel, pr.tailPath = cancel, path
	asm := &assembler{loc: p.loc}

	// Fill the widgets from the end of the file, then follow it.
	pr.mu.Lock()
	recent := primeFrom(path, asm, pr.stats)
	pr.mu.Unlock()
	for _, e := range recent {
		p.emitEntry(e)
	}
	lines, err := p.rt.Services.Tail(tctx, path, module.TailOptions{})
	if err != nil {
		p.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "cannot read " + path + ": " + err.Error()})
		return
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		idle := time.NewTimer(idleFlush)
		defer idle.Stop()
		done := func(e *entry) {
			if e == nil {
				return
			}
			pr.mu.Lock()
			pr.stats.add(e)
			pr.mu.Unlock()
			p.emitEntry(e)
		}
		for {
			select {
			case <-tctx.Done():
				return
			case l, ok := <-lines:
				if !ok {
					return
				}
				done(asm.feed(l.Text))
				idle.Reset(idleFlush)
			case <-idle.C:
				done(asm.flush())
				idle.Reset(idleFlush)
			}
		}
	}()
}

func (p *poller) emitEntry(e *entry) {
	if !p.show[idLog] {
		return
	}
	t := e.Time
	if t.IsZero() {
		t = p.rt.Services.Clock().Now()
	}
	p.rt.Emit.Emit(idLog, module.LogLine{Time: t, Level: levelOf(e.Level), Source: "laravel." + e.Env, Text: e.text()})
}

// primeFrom reads the last primeBytes of the file into the statistics and
// returns the newest entries for the log widget.
func primeFrom(path string, asm *assembler, st *stats) []*entry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	start := max(fi.Size()-primeBytes, 0)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	var all []*entry
	first := start > 0 // the first line is probably cut in half
	for sc.Scan() {
		if first {
			first = false
			continue
		}
		if e := asm.feed(sc.Text()); e != nil {
			st.add(e)
			all = append(all, e)
		}
	}
	if e := asm.flush(); e != nil {
		st.add(e)
		all = append(all, e)
	}
	if len(all) > primeShown {
		all = all[len(all)-primeShown:]
	}
	return all
}

// ---- app stat ----

func (p *poller) appStat(pr *project, workers []workerGroup) module.StatData {
	env := pr.env
	var items []module.KV
	add := func(k, v string) { items = append(items, module.KV{Key: k, Value: v}) }
	addSev := func(k, v string, s module.Severity) { items = append(items, module.KV{Key: k, Value: v, Severity: s}) }

	name := get(env, filepath.Base(pr.dir), "APP_NAME")
	add("app", name)
	appEnv := get(env, "", "APP_ENV")
	if appEnv != "" {
		add("env", appEnv)
	}
	if debug := strings.ToLower(get(env, "", "APP_DEBUG")); debug != "" {
		switch {
		case debug == "true" && appEnv == "production":
			addSev("debug", "ON in production", module.SevError)
		case debug == "true":
			add("debug", "on")
		default:
			add("debug", "off")
		}
	}
	if u := get(env, "", "APP_URL"); u != "" {
		add("url", u)
	}
	if pr.comp.Framework != "" {
		v := pr.comp.Framework
		if len(pr.comp.Packages) > 0 {
			v += " (" + strings.Join(pr.comp.Packages, ", ") + ")"
		}
		add("laravel", v)
	}
	if _, err := os.Stat(filepath.Join(pr.dir, "storage", "framework", "down")); err == nil {
		addSev("maintenance", "ON (php artisan down)", module.SevWarn)
	}
	if db := dbSummary(env); db != "" {
		add("database", db)
	}
	if pr.pending >= 0 {
		if pr.pending > 0 {
			addSev("migrations", fmt.Sprintf("%d pending", pr.pending), module.SevWarn)
		} else {
			add("migrations", fmt.Sprintf("up to date (batch %d)", pr.batchNo))
		}
	}
	if pr.failedTotal >= 0 {
		sev := module.SevNone
		if pr.failedTotal > 0 {
			sev = module.SevWarn
		}
		addSev("failed jobs", strconv.FormatInt(pr.failedTotal, 10), sev)
	}
	add("queue", get(env, "sync", "QUEUE_CONNECTION"))
	add("cache", get(env, "file", "CACHE_STORE", "CACHE_DRIVER"))
	if s := get(env, "", "SESSION_DRIVER"); s != "" {
		add("session", s)
	}
	if l := get(env, "stack", "LOG_CHANNEL"); l != "" {
		add("log", l)
	}
	var cached []string
	for _, c := range []struct{ file, name string }{{"config.php", "config"}, {"routes-v7.php", "routes"}, {"events.php", "events"}} {
		if _, err := os.Stat(filepath.Join(pr.dir, "bootstrap", "cache", c.file)); err == nil {
			cached = append(cached, c.name)
		}
	}
	if len(cached) > 0 {
		add("cached", strings.Join(cached, ", "))
	}
	if seen := schedulerSeen(pr.dir, workers); len(pr.tasks) > 0 || seen != "" {
		if seen == "" {
			add("scheduler", fmt.Sprintf("%d tasks; no schedule:work or cron entry seen here (cron of other users or a container is invisible)", len(pr.tasks)))
		} else {
			add("scheduler", fmt.Sprintf("%d tasks, run by %s", len(pr.tasks), seen))
		}
	}
	if p.want(idWorkers, idApp) {
		kv := module.KV{Key: "workers", Value: workerSummary(workers)}
		if len(workers) == 0 && get(env, "sync", "QUEUE_CONNECTION") != "sync" {
			kv.Severity = module.SevWarn // jobs are queued but nobody runs them
		}
		items = append(items, kv)
	}
	return module.StatData{Items: items}
}

// dbSummary describes the database without any credential.
func dbSummary(env map[string]string) string {
	conn := get(env, "", "DB_CONNECTION")
	if conn == "" {
		return ""
	}
	if conn == "sqlite" {
		return "sqlite " + get(env, "database/database.sqlite", "DB_DATABASE")
	}
	s := conn + " @ " + get(env, "127.0.0.1", "DB_HOST")
	if port := get(env, "", "DB_PORT"); port != "" {
		s += ":" + port
	}
	if db := get(env, "", "DB_DATABASE"); db != "" {
		s += "/" + db
	}
	return s
}

// ---- queues ----

func (p *poller) readQueues(ctx context.Context, pr *project, haveWorkers bool) {
	conn := p.cfg.String("queue_connection", get(pr.env, "sync", "QUEUE_CONNECTION"))
	if conn == "database" {
		return // readDB fills the queue widgets
	}
	if conn != "redis" {
		hint := fmt.Sprintf("queue connection is %q; only the redis and database drivers are read", conn)
		p.emit(idQueues, module.TableData{Columns: []module.Column{{Title: "QUEUE"}}, Rows: [][]module.Cell{{{Text: hint}}}})
		return
	}
	t := targetFromEnv(pr.env)
	if v := p.cfg.String("redis_addr", ""); v != "" {
		t.Addr = v
	}
	if v := p.cfg.String("redis_password", ""); v != "" {
		t.Pass = v
	}
	if v := p.cfg.String("redis_prefix", ""); v != "" {
		t.Prefix = v
	}
	if v := p.cfg.Int("redis_db", -1); v >= 0 {
		t.DB = v
	}
	qs, err := readQueues(ctx, t, p.cfg.Strings("queues"), max(p.cfg.Int("queue_limit", 30), 1))
	if err != nil {
		if ctx.Err() == nil && pr.failing == "" {
			pr.failing = describeRedis(t, err)
			p.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: pr.failing})
		}
		return
	}
	if pr.failing != "" {
		pr.failing = ""
		p.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
	}
	p.emitQueueRows(qs, haveWorkers)
}

func (p *poller) emitQueueRows(qs []queueInfo, haveWorkers bool) {
	var ready int64
	tb := module.TableData{Columns: []module.Column{{Title: "QUEUE"}, {Title: "READY", Align: module.AlignRight},
		{Title: "DELAYED", Align: module.AlignRight}, {Title: "RESERVED", Align: module.AlignRight}}}
	if len(qs) == 0 {
		tb.Rows = [][]module.Cell{{{Text: "no queues yet (a queue shows up once a job has been pushed to it)"}, {}, {}, {}}}
	}
	sort.SliceStable(qs, func(i, j int) bool { return qs[i].Ready > qs[j].Ready })
	for _, q := range qs {
		ready += q.Ready
		sev := module.SevNone
		switch {
		case q.Ready > 0 && !haveWorkers:
			sev = module.SevWarn // jobs waiting and no worker process on this machine (workers may run elsewhere)
		case q.Ready >= 1000:
			sev = module.SevWarn
		}
		tb.Rows = append(tb.Rows, []module.Cell{{Text: q.Name}, {Text: strconv.FormatInt(q.Ready, 10), Severity: sev},
			{Text: strconv.FormatInt(q.Delayed, 10)}, {Text: strconv.FormatInt(q.Reserved, 10)}})
	}
	p.emit(idQueues, tb)
	p.emit(idQueue, module.SparklineData{Label: fmt.Sprintf("%d ready", ready), Point: float64(ready), Unit: "jobs"})
}

// close stops the log tail and drops the database connection.
func (pr *project) close() {
	if pr == nil {
		return
	}
	if pr.cancel != nil {
		pr.cancel()
	}
	if pr.db != nil {
		_ = pr.db.Close()
		pr.db = nil
	}
}
