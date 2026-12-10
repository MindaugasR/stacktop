// Package mysql watches a MySQL or MariaDB server: global status counters,
// the statements running right now, the slow log and, where performance_schema
// is on, the statements that cost the most. It only reads.
package mysql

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
	idStats   = "mysql.stats"
	idQueries = "mysql.queries"
	idQPS     = "mysql.qps"
	idFlow    = "mysql.flow"
	idThreads = "mysql.threads"
	idSlow    = "mysql.slow"
	idDigest  = "mysql.digest"
	idErrors  = "mysql.errors"
	idInnoDB  = "mysql.innodb"
	idCmds    = "mysql.commands"
	idTraffic = "mysql.traffic"
	idMem     = "mysql.memory"
	idCPU     = "mysql.cpu"
	idRepl    = "mysql.replication"
	idLocks   = "mysql.locks"
	idSizes   = "mysql.sizes"
	idHistory = "mysql.history"

	defaultInterval = 2 * time.Second
	minInterval     = 500 * time.Millisecond
	digestEvery     = 10 * time.Second
	queryTimeout    = 5 * time.Second
	digestRows      = 15
)

var socketCandidates = []string{"/var/run/mysqld/mysqld.sock", "/run/mysqld/mysqld.sock", "/tmp/mysql.sock", "/var/lib/mysql/mysql.sock"}

// Module implements module.Module.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	rt     module.Runtime
	open   func(conn) (db, error) // swapped in tests
}

// New returns the mysql module.
func New() *Module { return &Module{open: openSQL} }

// Name implements module.Module.
func (*Module) Name() string { return "mysql" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"prod", "dev"}
	return []module.WidgetSpec{
		{ID: idStats, Title: "mysql", Type: module.Stat, Description: "Queries/s, threads, connections, slow queries, table cache", DefaultIn: def,
			Detail: []string{idQueries, idHistory, idSlow, idErrors, idLocks, idDigest}},
		{ID: idQueries, Title: "running queries", Type: module.Table, Description: "What the server is executing right now, longest first", DefaultIn: def},
		{ID: idHistory, Title: "query history", Type: module.LogStream, Description: "Statements as they finish: who, how long, rows, SQL. Scrolls; old ones drop off (performance_schema)", DefaultIn: def},
		{ID: idFlow, Title: "mysql traffic", Type: module.Flow, Description: "MySQL's part of the traffic map: statements per second, how many were slow, threads running"},
		{ID: idQPS, Title: "queries/s", Type: module.Sparkline, Description: "Statements per second over time", DefaultIn: def},
		{ID: idThreads, Title: "running threads", Type: module.Sparkline, Description: "Threads executing a statement over time"},
		{ID: idTraffic, Title: "network traffic", Type: module.Sparkline, Description: "Bytes received plus sent per second"},
		{ID: idMem, Title: "mysql memory", Type: module.Sparkline, Description: "Resident memory of mysqld; the memory the server accounts for when it runs elsewhere"},
		{ID: idCPU, Title: "mysql cpu", Type: module.Sparkline, Description: "CPU used by mysqld (100% = one core); only when mysqld runs on this machine"},
		{ID: idInnoDB, Title: "innodb", Type: module.Stat, Description: "Buffer pool size, fill, dirty pages, hit rate, row operations, row locks"},
		{ID: idCmds, Title: "commands", Type: module.Stat, Description: "Selects, inserts, updates, deletes, transactions per second; full scans and temp tables"},
		{ID: idSlow, Title: "slow queries", Type: module.LogStream, Description: "The slow query log, from its file or from mysql.slow_log", DefaultIn: def},
		{ID: idErrors, Title: "error log", Type: module.LogStream, Description: "The server error log, from its file or performance_schema.error_log", DefaultIn: def},
		{ID: idLocks, Title: "lock waits", Type: module.Table, Description: "Transactions waiting for a row lock and who blocks them (sys schema)"},
		{ID: idRepl, Title: "replication", Type: module.Stat, Description: "Replica threads and lag; says so when this is not a replica"},
		{ID: idSizes, Title: "biggest tables", Type: module.Table, Description: "Tables by data plus index size (refreshed every minute)"},
		{ID: idDigest, Title: "top statements", Type: module.Table, Description: "Statements by total time since server start (needs performance_schema)"},
	}
}

// Detect implements module.Module: a server process or its socket. A server in
// a container is not seen here; point `host` at it in the config instead.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	d := module.Detection{Details: map[string]string{}}
	for _, p := range env.Processes() {
		if p == "mysqld" || p == "mariadbd" || p == "mysqld_safe" {
			d.Found, d.Confidence = true, 1
			break
		}
	}
	for _, s := range socketCandidates {
		if fi, err := env.Stat(s); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			d.Found, d.Confidence = true, 1
			d.Details["socket"] = s
			break
		}
	}
	if !d.Found {
		return module.Detection{}
	}
	// Credentials, in order: the user's ~/.my.cnf. The password stays in this
	// process: only the file it came from is reported.
	if home := env.Getenv("HOME"); home != "" {
		if b, err := env.ReadFile(home + "/.my.cnf"); err == nil {
			c := parseCnf(b)
			d.Details["cnf"] = home + "/.my.cnf"
			if d.Details["socket"] == "" && c.Socket != "" {
				d.Details["socket"] = c.Socket
			}
		}
	}
	return d
}

// credentials resolves how to log in: explicit `dsn`, then `user`/`password`
// in the config, then ~/.my.cnf, then the current user over the socket.
func (m *Module) connection(rt module.Runtime) (conn, error) { return connectionFor(rt.Config) }

func connectionFor(cfg module.Config) (conn, error) {
	if dsn := cfg.String("dsn", ""); dsn != "" {
		return conn{DSN: dsn, Display: "dsn from config"}, nil
	}
	var c credentials
	cnf := cfg.String("cnf", "")
	if cnf == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cnf = home + "/.my.cnf"
		}
	}
	if b, err := readFile(cnf); err == nil {
		c = parseCnf(b)
	}
	if v := cfg.String("user", ""); v != "" {
		c.User = v
	}
	if v := cfg.String("password", ""); v != "" {
		c.Password = v
	}
	if v := cfg.String("socket", ""); v != "" {
		c.Socket, c.Host = v, ""
	}
	if v := cfg.String("host", ""); v != "" {
		c.Host, c.Socket = v, ""
	}
	if c.User == "" {
		c.User = currentUser()
	}
	return buildConn(c), nil
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("mysql: already started")
	}
	c, err := m.connection(rt)
	if err != nil {
		return err
	}
	m.rt = rt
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
	m       *Module
	d       db
	vars    map[string]string
	prev    map[string]float64
	prevAt  time.Time
	slow    *slowFollower
	errlog  *slowFollower
	lastDig time.Time

	slowTable, errTable bool   // the log comes from SQL, not a file
	slowAfter, errAfter string // paging cursors of those
	lastSizes, lastRepl time.Time
	lastTracked         time.Time
	histSeen            map[int64]int64 // last event id reported per thread
	histWarned          bool
	lastHist            time.Time
	cpuPrev             map[int]uint64
	cpuAt               time.Time
}

func (m *Module) run(ctx context.Context, c conn, every time.Duration) {
	s := &session{m: m}
	defer s.close()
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
	s.prev, s.vars = nil, nil
	s.slowTable, s.errTable = false, false
	s.histSeen = nil
	s.slow.stop()
	s.slow = nil
	s.errlog.stop()
	s.errlog = nil
}

func (s *session) close() {
	s.drop()
	s.slow.stop()
	s.slow = nil
	s.errlog.stop()
	s.errlog = nil
}

func (s *session) poll(ctx context.Context, c conn) error {
	qctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if s.d == nil {
		d, err := s.m.open(c)
		if err != nil {
			return err
		}
		s.d = d
	}
	if s.vars == nil {
		v, err := s.d.Variables(qctx, "version", "version_comment", "max_connections", "slow_query_log", "slow_query_log_file", "long_query_time", "datadir", "performance_schema", "log_output", "log_error", "innodb_buffer_pool_size", "table_open_cache")
		if err != nil {
			return err
		}
		s.vars = v
		s.startLogs(ctx)
	}
	st, err := s.d.Status(qctx)
	if err != nil {
		return err
	}
	s.emitStats(st)
	if s.m.visible(idQueries) {
		ths, err := s.d.Processlist(qctx)
		switch {
		case err != nil:
			s.m.rt.Emit.Emit(idQueries, module.TableData{Columns: []module.Column{{Title: "QUERY"}},
				Rows: [][]module.Cell{{{Text: describeQueryErr(err), Severity: module.SevWarn}}}})
		default:
			td := s.queryTable(ths)
			if len(td.Rows) == 0 {
				td = module.TableData{Columns: []module.Column{{Title: "QUERY"}}, Rows: [][]module.Cell{{{Text: "nothing is running right now (finished statements are in the query history)"}}}}
			}
			s.m.rt.Emit.Emit(idQueries, td)
		}
	}
	if s.m.visible(idDigest) && time.Since(s.lastDig) >= digestEvery {
		s.lastDig = time.Now()
		ds, err := s.d.Digests(qctx, digestRows)
		if err != nil {
			s.m.rt.Emit.Emit(idDigest, module.TableData{Columns: []module.Column{{Title: "STATEMENT"}},
				Rows: [][]module.Cell{{{Text: describeDigestErr(err, s.vars["performance_schema"]), Severity: module.SevWarn}}}})
		} else {
			s.m.rt.Emit.Emit(idDigest, digestTable(ds))
		}
	}
	s.pollExtras(qctx)
	return nil
}

func short(comment string) string {
	// "MySQL Community Server (GPL)" -> "MySQL"; "mariadb.org binary distribution" -> "MariaDB"
	switch {
	case strings.Contains(strings.ToLower(comment), "mariadb"):
		return "(MariaDB)"
	case strings.Contains(strings.ToLower(comment), "percona"):
		return "(Percona)"
	}
	return ""
}

func humanSeconds(sec float64) string {
	s := int64(sec)
	d, h, m := s/86400, s/3600%24, s/60%60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd %dh %dm", d, h, m)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm %ds", m, s%60)
}

// ---- tables ----

func (s *session) queryTable(ths []thread) module.TableData {
	redactSQL := s.m.rt.Config.Bool("redact_literals", true)
	sort.SliceStable(ths, func(i, j int) bool { return ths[i].Time > ths[j].Time })
	td := module.TableData{Columns: []module.Column{{Title: "ID", Align: module.AlignRight}, {Title: "USER"}, {Title: "DB"},
		{Title: "TIME", Align: module.AlignRight}, {Title: "STATE"}, {Title: "QUERY"}}}
	for i, t := range ths {
		if i >= 50 {
			break
		}
		q := t.Info
		if redactSQL {
			q = redact(q)
		}
		q = s.m.rt.Services.Mask(oneLine(q, 300))
		sev := module.SevNone
		switch {
		case t.Time >= 30:
			sev = module.SevError
		case t.Time >= 5:
			sev = module.SevWarn
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: strconv.FormatInt(t.ID, 10)}, {Text: t.User}, {Text: t.DB},
			{Text: fmt.Sprintf("%ds", t.Time), Severity: sev}, {Text: oneLine(t.State, 24)}, {Text: q}})
	}
	return td
}

func digestTable(ds []digest) module.TableData {
	td := module.TableData{Columns: []module.Column{{Title: "STATEMENT"}, {Title: "COUNT", Align: module.AlignRight},
		{Title: "AVG", Align: module.AlignRight}, {Title: "TOTAL", Align: module.AlignRight}, {Title: "EXAM/SENT", Align: module.AlignRight}}}
	for _, d := range ds {
		avg := float64(d.TotalPs) / 1e12 / float64(max(d.Count, 1))
		ratio := "-"
		if d.RowsSent > 0 {
			ratio = fmt.Sprintf("%.0f", float64(d.Examined)/float64(d.RowsSent))
		}
		sev := module.SevNone
		if avg > 1 {
			sev = module.SevWarn
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: oneLine(d.Text, 200)}, {Text: strconv.FormatUint(d.Count, 10)},
			{Text: fmtSecs(avg), Severity: sev}, {Text: fmtSecs(float64(d.TotalPs) / 1e12)}, {Text: ratio}})
	}
	return td
}

// ---- errors ----

func describe(c conn, err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "Access denied"):
		return fmt.Sprintf("%s: access denied. Create a read-only user: CREATE USER 'stacktop'@'localhost' IDENTIFIED BY '…'; GRANT PROCESS ON *.* TO 'stacktop'@'localhost'; GRANT SELECT ON performance_schema.* TO 'stacktop'@'localhost'; then set modules.mysql.user and password (or put them in ~/.my.cnf under [client])", c.Display)
	case errors.Is(err, fs.ErrNotExist) || strings.Contains(msg, "no such file or directory"):
		return fmt.Sprintf("%s: the socket does not exist. Is the server running? Set modules.mysql.socket or host", c.Display)
	case strings.Contains(msg, "connection refused"):
		return fmt.Sprintf("%s: connection refused. Is the server running and listening there? Set modules.mysql.host or socket", c.Display)
	case strings.Contains(msg, "permission denied"):
		return fmt.Sprintf("%s: permission denied on the socket: your user cannot open it; connect over TCP with modules.mysql.host", c.Display)
	case strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "deadline exceeded"):
		return fmt.Sprintf("%s: no answer from the server (timeout)", c.Display)
	}
	return fmt.Sprintf("mysql %s: %v", c.Display, err)
}

func describeQueryErr(err error) string {
	return "cannot list threads: " + err.Error() + " (the PROCESS privilege shows every user's queries)"
}

func describeDigestErr(err error, ps string) string {
	if ps == "OFF" || ps == "0" {
		return "performance_schema is off; enable it with performance_schema=ON in my.cnf and restart"
	}
	return "cannot read performance_schema: " + err.Error() + " (needs SELECT on performance_schema.*)"
}
