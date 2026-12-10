// Package postgres watches a PostgreSQL server: sessions and what they run
// right now, throughput, cache hit rate, lock waits, the statements that cost
// the most (pg_stat_statements), table bloat hints and replication. It only
// reads, with a session that is read-only and has a statement timeout.
//
// Every widget copes with a server that does not provide its data (no
// extension, no privilege, an older version): it says what is missing and how
// to fix it, and the other widgets keep working.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	idStats      = "postgres.stats"
	idFlow       = "postgres.flow"
	idQueries    = "postgres.queries"
	idTPS        = "postgres.tps"
	idConns      = "postgres.connections"
	idDatabases  = "postgres.databases"
	idLocks      = "postgres.locks"
	idStatements = "postgres.statements"
	idTables     = "postgres.tables"
	idRepl       = "postgres.replication"

	defaultInterval = 2 * time.Second
	minInterval     = 500 * time.Millisecond
	slowEvery       = 15 * time.Second // statements, tables, replication
	queryTimeout    = 5 * time.Second
	minMajor        = 13 // pg_stat_statements columns, pg_stat_activity.backend_type
)

var socketCandidates = []string{"/var/run/postgresql/.s.PGSQL.5432", "/run/postgresql/.s.PGSQL.5432", "/tmp/.s.PGSQL.5432"}

// Module implements module.Module.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	rt     module.Runtime
	open   func(context.Context, conn) (db, error) // swapped in tests
}

// New returns the postgres module.
func New() *Module { return &Module{open: openPG} }

// Name implements module.Module.
func (*Module) Name() string { return "postgres" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"prod", "dev"}
	return []module.WidgetSpec{
		{ID: idStats, Title: "postgres", Type: module.Stat, Description: "Version, uptime, transactions/s, connections, cache hit rate, deadlocks, temp files", DefaultIn: def,
			Detail: []string{idQueries, idLocks, idStatements, idDatabases, idTables, idRepl}},
		{ID: idQueries, Title: "running queries", Type: module.Table, Description: "Sessions executing a statement or idle in a transaction, longest first", DefaultIn: def},
		{ID: idFlow, Title: "postgres traffic", Type: module.Flow, Description: "PostgreSQL's part of the traffic map: transactions per second, rollbacks, busy connections"},
		{ID: idTPS, Title: "transactions/s", Type: module.Sparkline, Description: "Commits plus rollbacks per second over time", DefaultIn: def},
		{ID: idConns, Title: "connections", Type: module.Sparkline, Description: "Client connections over time"},
		{ID: idLocks, Title: "lock waits", Type: module.Table, Description: "Sessions waiting for a lock and who holds it", DefaultIn: def},
		{ID: idStatements, Title: "top statements", Type: module.Table, Description: "Statements by total time since the statistics were reset (needs the pg_stat_statements extension)"},
		{ID: idDatabases, Title: "databases", Type: module.Table, Description: "Size, connections, cache hit rate and rollbacks per database"},
		{ID: idTables, Title: "biggest tables", Type: module.Table, Description: "Tables of the connected database by size, with dead rows and sequential scans (refreshed every 15 s)"},
		{ID: idRepl, Title: "replication", Type: module.Stat, Description: "Primary or replica, replicas and their lag; says so when there is no replication"},
	}
}

// Detect implements module.Module: a server process or its socket. A server in
// a container is not seen here; point `host` at it in the config instead.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	d := module.Detection{Details: map[string]string{}}
	for _, p := range env.Processes() {
		if p == "postgres" || p == "postmaster" {
			d.Found, d.Confidence = true, 1
			break
		}
	}
	for _, s := range socketCandidates {
		if fi, err := env.Stat(s); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			d.Found, d.Confidence = true, 1
			d.Details["host"] = s[:strings.LastIndexByte(s, '/')] // pgx wants the directory
			break
		}
	}
	if !d.Found {
		return module.Detection{}
	}
	return d
}

// connection resolves how to log in: an explicit `dsn`, else the pieces in the
// config; whatever is missing is left to PG* variables, ~/.pgpass and the
// default socket, like psql does.
func connection(cfg module.Config) conn {
	if dsn := cfg.String("dsn", ""); dsn != "" {
		return conn{DSN: dsn, Display: "dsn from config"}
	}
	pw := cfg.String("password", "")
	if f := cfg.String("password_file", ""); f != "" && pw == "" {
		if b, err := os.ReadFile(f); err == nil {
			pw = strings.TrimSpace(string(b))
		}
	}
	return buildConn(cfg.String("host", ""), cfg.String("port", ""), cfg.String("user", ""), pw,
		cfg.String("dbname", ""), cfg.String("sslmode", ""))
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("postgres: already started")
	}
	m.rt = rt
	c := connection(rt.Config)
	ctx, m.cancel = context.WithCancel(ctx)
	every := max(rt.Config.Duration("interval", defaultInterval), minInterval)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.run(ctx, c, every)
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

func (m *Module) visible(id string) bool {
	for _, w := range m.rt.Widgets {
		if w == id {
			return true
		}
	}
	return false
}

// session is the state of one run: the connection and the previous counters.
type session struct {
	m        *Module
	d        db
	vars     map[string]string
	major    int
	prev     map[string]float64
	prevAt   time.Time
	lastSlow time.Time
	hidden   bool // the role cannot see other sessions' statements
}

func (m *Module) run(ctx context.Context, c conn, every time.Duration) {
	s := &session{m: m}
	defer s.drop()
	failing := false
	poll := func() {
		err := s.poll(ctx, c)
		switch {
		case err != nil && ctx.Err() == nil:
			failing = true
			m.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(c, err)})
			s.drop() // reconnect next time
		case err == nil && failing:
			failing = false
			m.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
		}
	}
	poll()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			poll()
		}
	}
}

func (s *session) drop() {
	if s.d != nil {
		_ = s.d.Close()
		s.d = nil
	}
	s.prev, s.vars, s.lastSlow = nil, nil, time.Time{}
}

// settingNames are read once per connection.
var settingNames = []string{"server_version", "server_version_num", "max_connections", "shared_buffers", "track_activities",
	"track_counts", "shared_preload_libraries", "log_min_duration_statement", "statement_timeout"}

func (s *session) poll(ctx context.Context, c conn) error {
	qctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if s.d == nil {
		d, err := s.m.open(qctx, c)
		if err != nil {
			return err
		}
		s.d = d
	}
	if s.vars == nil {
		v, err := s.d.Settings(qctx, settingNames...)
		if err != nil {
			return err
		}
		s.vars, s.major = v, verMajor(v["server_version_num"])
	}
	if s.major < minMajor {
		return fmt.Errorf("PostgreSQL %s is older than the %d that stacktop supports", s.vars["server_version"], minMajor)
	}
	emit := s.m.rt.Emit.Emit
	up, uerr := s.d.Uptime(qctx)
	sess, serr := s.d.Sessions(qctx)
	dbs, derr := s.d.Databases(qctx)
	if serr != nil && derr != nil {
		return serr // the connection is gone or unusable
	}
	s.emitStats(up, uerr, sess, serr, dbs, derr)

	if s.m.visible(idQueries) {
		bs, err := s.d.Activity(qctx, s.m.rt.Config.Bool("show_idle", false))
		emit(idQueries, s.queryTable(bs, err))
	}
	if s.m.visible(idLocks) {
		ls, err := s.d.Locks(qctx)
		emit(idLocks, s.lockTable(ls, err))
	}
	if s.m.visible(idDatabases) && derr == nil {
		emit(idDatabases, databaseTable(dbs))
	}
	if time.Since(s.lastSlow) >= slowEvery {
		s.lastSlow = time.Now()
		s.pollSlow(qctx)
	}
	return nil
}

// pollSlow runs the widgets that change slowly or cost more.
func (s *session) pollSlow(ctx context.Context) {
	emit := s.m.rt.Emit.Emit
	if s.m.visible(idStatements) {
		st, err := s.d.Statements(ctx, s.m.rt.Config.Int("statements", 15))
		emit(idStatements, s.statementTable(st, err))
	}
	if s.m.visible(idTables) {
		ts, err := s.d.Tables(ctx, 15)
		emit(idTables, tableTable(ts, err))
	}
	if s.m.visible(idRepl) {
		r, err := s.d.Replication(ctx)
		emit(idRepl, replicationStat(r, err))
	}
}

// ---- stats ----

func sevIf(cond bool, sev module.Severity) module.Severity {
	if cond {
		return sev
	}
	return module.SevNone
}

func (s *session) sample(dbs []dbStat) (rate func(k string) float64, have bool, tot map[string]float64) {
	tot = map[string]float64{}
	for _, d := range dbs {
		tot["xact"] += float64(d.Commit + d.Rollback)
		tot["rollback"] += float64(d.Rollback)
		tot["hit"] += float64(d.BlksHit)
		tot["read"] += float64(d.BlksRead)
	}
	now := time.Now()
	prev, prevAt := s.prev, s.prevAt
	s.prev, s.prevAt = tot, now
	dt := now.Sub(prevAt).Seconds()
	have = prev != nil && dt > 0
	rate = func(k string) float64 {
		if !have || tot[k] < prev[k] { // stats reset
			return 0
		}
		return (tot[k] - prev[k]) / dt
	}
	return rate, have, tot
}

func (s *session) emitStats(up time.Duration, uerr error, sess sessionCounts, serr error, dbs []dbStat, derr error) {
	emit := s.m.rt.Emit.Emit
	items := []module.KV{{Key: "server", Value: "PostgreSQL " + s.vars["server_version"]}}
	if uerr == nil {
		items = append(items, module.KV{Key: "uptime", Value: humanDuration(up)})
	}
	var rate func(string) float64
	var have bool
	var tot map[string]float64
	if derr == nil {
		rate, have, tot = s.sample(dbs)
		if have {
			items = append(items, module.KV{Key: "transactions", Value: fmt.Sprintf("%.0f/s  (rollbacks %.1f/s)", rate("xact"), rate("rollback")),
				Severity: sevIf(rate("rollback") > 5, module.SevWarn)})
		} else {
			items = append(items, module.KV{Key: "transactions", Value: "measuring…"})
		}
		if all := tot["hit"] + tot["read"]; all > 0 {
			pct := 100 * tot["hit"] / all
			items = append(items, module.KV{Key: "cache hit rate", Value: fmt.Sprintf("%.1f%%", pct), Severity: sevIf(pct < 90 && all > 10000, module.SevWarn)})
		}
		var dl, tf, tb int64
		for _, d := range dbs {
			dl += d.Deadlocks
			tf += d.TempFiles
			tb += d.TempB
		}
		items = append(items,
			module.KV{Key: "deadlocks", Value: strconv.FormatInt(dl, 10), Severity: sevIf(dl > 0, module.SevWarn)},
			module.KV{Key: "temp files", Value: fmt.Sprintf("%d  (%s written)", tf, humanBytes(tb))})
	} else {
		items = append(items, module.KV{Key: "database stats", Value: "cannot read pg_stat_database: " + fmtErr(derr), Severity: module.SevWarn})
	}
	if serr == nil {
		maxc, _ := strconv.ParseFloat(s.vars["max_connections"], 64)
		line := fmt.Sprintf("%d of %.0f  (%d active, %d idle in transaction, %d idle)", sess.Total, maxc, sess.Active, sess.IdleInTx, sess.Idle)
		sev := module.SevNone
		switch {
		case maxc > 0 && float64(sess.Total) >= maxc*0.95:
			sev = module.SevError
		case maxc > 0 && float64(sess.Total) >= maxc*0.8:
			sev = module.SevWarn
		}
		items = append(items, module.KV{Key: "connections", Value: line, Severity: sev})
		if sess.IdleInTx > 0 {
			items = append(items, module.KV{Key: "idle in transaction", Value: strconv.FormatInt(sess.IdleInTx, 10) + " (can hold locks and block vacuum)", Severity: module.SevWarn})
		}
		if sess.Unknown > 0 {
			s.hidden = true
			items = append(items, module.KV{Key: "privileges", Value: fmt.Sprintf("%d sessions of other roles are hidden: GRANT pg_monitor TO this user", sess.Unknown), Severity: module.SevWarn})
		}
		if s.m.visible(idConns) {
			emit(idConns, module.SparklineData{Label: "connections", Point: float64(sess.Total)})
		}
	} else {
		items = append(items, module.KV{Key: "connections", Value: "cannot read pg_stat_activity: " + fmtErr(serr), Severity: module.SevWarn})
	}
	if s.vars["track_activities"] == "off" || s.vars["track_counts"] == "off" {
		items = append(items, module.KV{Key: "settings", Value: "track_activities or track_counts is off: statistics stay empty", Severity: module.SevWarn})
	}
	emit(idStats, module.StatData{Items: items})
	if have && s.m.visible(idFlow) {
		emit(idFlow, flowOf(rate("xact"), rate("rollback"), sess, serr == nil))
	}
	if have && s.m.visible(idTPS) {
		emit(idTPS, module.SparklineData{Label: "transactions", Point: rate("xact"), Unit: "/s"})
	}
}

// ---- tables ----

// Column sets. A table that has nothing to show keeps its columns and puts the
// message in the last one: the UI never lets a column shrink, so a message in
// the first column of a one-column table would leave a wide gap there for good.
var (
	queryCols = []module.Column{{Title: "PID", Align: module.AlignRight}, {Title: "USER"}, {Title: "DB"}, {Title: "TIME", Align: module.AlignRight},
		{Title: "STATE"}, {Title: "WAIT"}, {Title: "QUERY"}}
	lockCols = []module.Column{{Title: "WAIT", Align: module.AlignRight}, {Title: "WAITING PID", Align: module.AlignRight}, {Title: "WAITING QUERY"},
		{Title: "BLOCKED BY", Align: module.AlignRight}, {Title: "HOLDER STATE"}, {Title: "HOLDER QUERY"}}
	statementCols = []module.Column{{Title: "STATEMENT"}, {Title: "CALLS", Align: module.AlignRight}, {Title: "MEAN", Align: module.AlignRight},
		{Title: "TOTAL", Align: module.AlignRight}, {Title: "ROWS", Align: module.AlignRight}, {Title: "CACHE", Align: module.AlignRight}}
	tableCols = []module.Column{{Title: "TABLE"}, {Title: "SIZE", Align: module.AlignRight}, {Title: "ROWS", Align: module.AlignRight},
		{Title: "DEAD", Align: module.AlignRight}, {Title: "SEQ SCANS", Align: module.AlignRight}, {Title: "IDX SCANS", Align: module.AlignRight}, {Title: "VACUUMED"}}
)

// note is a table with one line of text and no data, in the column that
// should carry it.
func note(cols []module.Column, at int, text string, sev module.Severity) module.TableData {
	row := make([]module.Cell, len(cols))
	row[at].Text, row[at].Severity = text, sev
	return module.TableData{Columns: cols, Rows: [][]module.Cell{row}}
}

func (s *session) queryTable(bs []backend, err error) module.TableData {
	if err != nil {
		return note(queryCols, 6, "cannot read pg_stat_activity: "+fmtErr(err), module.SevWarn)
	}
	redactSQL := s.m.rt.Config.Bool("redact_literals", true)
	td := module.TableData{Columns: queryCols}
	hidden := 0
	for i, b := range bs {
		if i >= 50 {
			break
		}
		q := b.Query
		switch {
		case b.Hidden:
			hidden++
			q = "(hidden: not your role)"
		case redactSQL:
			q = redact(q)
		}
		q = s.m.rt.Services.Mask(oneLine(q, 300))
		sev := module.SevNone
		switch {
		case b.State == "idle in transaction" && b.Secs >= 30, b.Secs >= 60 && b.State == "active":
			sev = module.SevError
		case b.State == "idle in transaction" && b.Secs >= 5, b.Secs >= 5 && b.State == "active":
			sev = module.SevWarn
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: strconv.FormatInt(b.PID, 10)}, {Text: b.User}, {Text: b.DB},
			{Text: fmtSecs(b.Secs), Severity: sev}, {Text: strings.TrimPrefix(b.State, "idle in transaction")}, {Text: b.Wait}, {Text: q}})
		if b.State == "idle in transaction" {
			td.Rows[len(td.Rows)-1][4].Text = "idle in tx" + strings.TrimPrefix(b.State, "idle in transaction")
		}
	}
	if len(td.Rows) == 0 {
		return note(queryCols, 6, "nothing is running right now", module.SevNone)
	}
	if hidden > 0 {
		td.Rows = append(td.Rows, []module.Cell{{}, {}, {}, {}, {}, {}, {Text: fmt.Sprintf("%d statement(s) of other roles are hidden: GRANT pg_monitor TO this user", hidden), Severity: module.SevWarn}})
	}
	return td
}

func (s *session) lockTable(ls []lockWait, err error) module.TableData {
	if err != nil {
		return note(lockCols, 2, "cannot read lock waits: "+fmtErr(err), module.SevWarn)
	}
	if len(ls) == 0 {
		return note(lockCols, 2, "no session is waiting for a lock", module.SevNone)
	}
	redactSQL := s.m.rt.Config.Bool("redact_literals", true)
	prep := func(q string) string {
		if redactSQL && q != "<insufficient privilege>" {
			q = redact(q)
		}
		return s.m.rt.Services.Mask(oneLine(q, 120))
	}
	td := module.TableData{Columns: lockCols}
	for _, l := range ls {
		sev := sevIf(l.WaitSecs >= 5, module.SevWarn)
		if l.WaitSecs >= 30 {
			sev = module.SevError
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: fmtSecs(l.WaitSecs), Severity: sev}, {Text: strconv.FormatInt(l.WaitingPID, 10)}, {Text: prep(l.WaitingQuery)},
			{Text: strconv.FormatInt(l.BlockingPID, 10)}, {Text: l.BlockingState}, {Text: prep(l.BlockingQuery)}})
	}
	return td
}

func (s *session) statementTable(st []statement, err error) module.TableData {
	if err != nil {
		return note(statementCols, 0, describeStatementsErr(err, s.vars["shared_preload_libraries"]), module.SevWarn)
	}
	if len(st) == 0 {
		return note(statementCols, 0, "pg_stat_statements has recorded nothing for this database yet", module.SevWarn)
	}
	td := module.TableData{Columns: statementCols}
	redactSQL := s.m.rt.Config.Bool("redact_literals", true)
	for _, x := range st {
		if redactSQL { // the server normalises queries, but not utility statements: CREATE ROLE … PASSWORD 'x' keeps its literal
			x.Query = redact(x.Query)
		}
		cache := "-"
		if t := x.Hit + x.Read; t > 0 {
			cache = fmt.Sprintf("%.0f%%", 100*float64(x.Hit)/float64(t))
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: s.m.rt.Services.Mask(oneLine(x.Query, 200))}, {Text: strconv.FormatInt(x.Calls, 10)},
			{Text: fmtSecs(x.MeanMs / 1000), Severity: sevIf(x.MeanMs > 1000, module.SevWarn)}, {Text: fmtSecs(x.TotalMs / 1000)},
			{Text: strconv.FormatInt(x.Rows, 10)}, {Text: cache}})
	}
	return td
}

func describeStatementsErr(err error, preload string) string {
	switch sqlState(err) {
	case "42P01": // undefined_table: the view is not in this database
		return "the pg_stat_statements extension is not created in this database: run CREATE EXTENSION pg_stat_statements; (it must also be in shared_preload_libraries) or set modules.postgres.dbname to the database that has it"
	case "55000": // object_not_in_prerequisite_state
		return "pg_stat_statements is not loaded: add it to shared_preload_libraries in postgresql.conf and restart the server"
	case "42501":
		return "no permission to read pg_stat_statements: GRANT pg_read_all_stats TO this user"
	case "42703":
		return "pg_stat_statements has other column names (version " + preload + "?): " + fmtErr(err)
	}
	return "cannot read pg_stat_statements: " + fmtErr(err)
}

func databaseTable(dbs []dbStat) module.TableData {
	sort.SliceStable(dbs, func(i, j int) bool { return dbs[i].Size > dbs[j].Size })
	td := module.TableData{Columns: []module.Column{{Title: "DATABASE"}, {Title: "SIZE", Align: module.AlignRight}, {Title: "CONN", Align: module.AlignRight},
		{Title: "CACHE", Align: module.AlignRight}, {Title: "ROLLBACK", Align: module.AlignRight}, {Title: "DEADLOCKS", Align: module.AlignRight}, {Title: "TEMP", Align: module.AlignRight}}}
	for _, d := range dbs {
		size := "-"
		if d.Size >= 0 {
			size = humanBytes(d.Size)
		}
		cache := "-"
		if t := d.BlksHit + d.BlksRead; t > 0 {
			cache = fmt.Sprintf("%.1f%%", 100*float64(d.BlksHit)/float64(t))
		}
		roll := "-"
		if t := d.Commit + d.Rollback; t > 0 {
			roll = fmt.Sprintf("%.1f%%", 100*float64(d.Rollback)/float64(t))
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: d.Name}, {Text: size}, {Text: strconv.FormatInt(d.Backends, 10)}, {Text: cache}, {Text: roll},
			{Text: strconv.FormatInt(d.Deadlocks, 10), Severity: sevIf(d.Deadlocks > 0, module.SevWarn)}, {Text: humanBytes(d.TempB)}})
	}
	return td
}

func tableTable(ts []tableStat, err error) module.TableData {
	if err != nil {
		return note(tableCols, 0, "cannot read pg_stat_user_tables: "+fmtErr(err), module.SevWarn)
	}
	if len(ts) == 0 {
		return note(tableCols, 0, "this database has no user tables (set modules.postgres.dbname to look at another one)", module.SevWarn)
	}
	td := module.TableData{Columns: tableCols}
	for _, t := range ts {
		name := t.Table
		if t.Schema != "public" {
			name = t.Schema + "." + t.Table
		}
		dead := "0"
		sev := module.SevNone
		if t.Live+t.Dead > 0 {
			pct := 100 * float64(t.Dead) / float64(t.Live+t.Dead)
			dead = fmt.Sprintf("%d (%.0f%%)", t.Dead, pct)
			sev = sevIf(pct >= 20 && t.Dead > 1000, module.SevWarn)
		}
		vac := "never"
		if !t.LastVacuum.IsZero() {
			vac = fmtSecs(time.Since(t.LastVacuum).Seconds()) + " ago"
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: name}, {Text: humanBytes(t.Size)}, {Text: strconv.FormatInt(t.Live, 10)}, {Text: dead, Severity: sev},
			{Text: strconv.FormatInt(t.SeqScan, 10), Severity: sevIf(t.SeqScan > 1000 && t.SeqScan > 10*t.IdxScan && t.Live > 10000, module.SevWarn)},
			{Text: strconv.FormatInt(t.IdxScan, 10)}, {Text: vac}})
	}
	return td
}

func replicationStat(r replication, err error) module.StatData {
	if err != nil {
		return module.StatData{Items: []module.KV{{Key: "replication", Value: "cannot read replication state: " + fmtErr(err), Severity: module.SevWarn}}}
	}
	if r.Recovery {
		lag := "unknown (nothing replayed yet)"
		sev := module.SevNone
		if r.LagSecs >= 0 {
			lag = fmtSecs(r.LagSecs)
			sev = sevIf(r.LagSecs > 30, module.SevWarn)
		}
		return module.StatData{Items: []module.KV{{Key: "role", Value: "replica (in recovery)"}, {Key: "replay lag", Value: lag, Severity: sev}}}
	}
	items := []module.KV{{Key: "role", Value: "primary"}}
	if len(r.Replicas) == 0 {
		return module.StatData{Items: append(items, module.KV{Key: "replicas", Value: "no replica is connected"})}
	}
	for _, x := range r.Replicas {
		lag := "unknown"
		sev := module.SevNone
		if x.LagBytes >= 0 {
			lag = humanBytes(x.LagBytes) + " behind"
			sev = sevIf(x.LagBytes > 64<<20, module.SevWarn)
		}
		items = append(items, module.KV{Key: x.Addr, Value: fmt.Sprintf("%s, %s, %s", x.State, x.Sync, lag), Severity: sev})
	}
	return module.StatData{Items: items}
}

// ---- errors ----

func describe(c conn, err error) string {
	msg := err.Error()
	switch st := sqlState(err); {
	case st == "28P01" || st == "28000" || strings.Contains(msg, "password authentication failed"):
		return fmt.Sprintf("postgres %s: login refused. Create a read-only role: CREATE ROLE stacktop LOGIN PASSWORD '…'; GRANT pg_monitor TO stacktop; then set modules.postgres.user and password (or PGUSER/PGPASSWORD, ~/.pgpass)", c.Display)
	case st == "3D000":
		return fmt.Sprintf("postgres %s: the database does not exist. Set modules.postgres.dbname", c.Display)
	case errors.Is(err, fs.ErrNotExist) || strings.Contains(msg, "no such file or directory"):
		return fmt.Sprintf("postgres %s: the socket does not exist. Is the server running? Set modules.postgres.host (a directory for a socket, or a host name)", c.Display)
	case strings.Contains(msg, "connection refused"):
		return fmt.Sprintf("postgres %s: connection refused. Is the server listening there? Set modules.postgres.host and port", c.Display)
	case strings.Contains(msg, "permission denied") && strings.Contains(msg, ".s.PGSQL"):
		return fmt.Sprintf("postgres %s: your user cannot open the socket; connect over TCP with modules.postgres.host", c.Display)
	case strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "deadline exceeded"):
		return fmt.Sprintf("postgres %s: no answer from the server (timeout)", c.Display)
	case strings.Contains(msg, "no pg_hba.conf entry"):
		return fmt.Sprintf("postgres %s: pg_hba.conf has no rule for this client; allow it there or connect over the local socket", c.Display)
	}
	return fmt.Sprintf("postgres %s: %v", c.Display, err)
}

// ---- formatting ----

func humanDuration(d time.Duration) string {
	s := int64(d.Seconds())
	days, h, m := s/86400, s/3600%24, s/60%60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %dm", days, h, m)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm %ds", m, s%60)
}

func fmtSecs(sec float64) string {
	switch {
	case sec < 0:
		return "-"
	case sec < 1:
		return fmt.Sprintf("%.0fms", sec*1000)
	case sec < 60:
		return fmt.Sprintf("%.1fs", sec)
	case sec < 3600:
		return fmt.Sprintf("%dm%02ds", int(sec)/60, int(sec)%60)
	}
	return fmt.Sprintf("%dh%02dm", int(sec)/3600, int(sec)/60%60)
}

func humanBytes(b int64) string {
	const k = 1024.0
	f := float64(b)
	for _, u := range []string{"B", "KB", "MB", "GB", "TB"} {
		if f < k || u == "TB" {
			if u == "B" {
				return fmt.Sprintf("%d B", b)
			}
			return fmt.Sprintf("%.1f %s", f, u)
		}
		f /= k
	}
	return fmt.Sprintf("%d B", b)
}

// flowOf is PostgreSQL's part of the traffic map: transactions per second, the
// share that rolled back, and how many sessions are doing something.
func flowOf(xact, rollback float64, sess sessionCounts, haveSess bool) module.FlowData {
	rollback = min(rollback, xact)
	n := module.FlowNode{ID: "postgres", Label: "postgres", Rate: xact, Unit: "tx/s"}
	if xact > 0 {
		n.Outcomes = []module.FlowPart{{Label: "commit", Rate: xact - rollback, Severity: module.SevOK}, {Label: "rollback", Rate: rollback, Severity: module.SevWarn}}
		if rollback/xact >= 0.05 {
			n.Severity = module.SevWarn
		}
	}
	if haveSess {
		n.Note = fmt.Sprintf("%d active of %d connections", sess.Active, sess.Total)
		if sess.IdleInTx > 0 {
			n.Note += fmt.Sprintf(", %d idle in tx", sess.IdleInTx)
		}
	}
	return module.FlowData{Nodes: []module.FlowNode{n}}
}
