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
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stacktop/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	idStats   = "mysql.stats"
	idQueries = "mysql.queries"
	idQPS     = "mysql.qps"
	idThreads = "mysql.threads"
	idSlow    = "mysql.slow"
	idDigest  = "mysql.digest"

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
		{ID: idStats, Title: "mysql", Type: module.Stat, Description: "Queries/s, threads, connections, slow queries, buffer pool hit rate", DefaultIn: def,
			Detail: []string{idQueries, idSlow, idDigest}},
		{ID: idQueries, Title: "running queries", Type: module.Table, Description: "What the server is executing right now, longest first", DefaultIn: def},
		{ID: idQPS, Title: "queries/s", Type: module.Sparkline, Description: "Statements per second over time", DefaultIn: def},
		{ID: idThreads, Title: "running threads", Type: module.Sparkline, Description: "Threads executing a statement over time"},
		{ID: idSlow, Title: "slow queries", Type: module.LogStream, Description: "The slow query log (when the server has it on)", DefaultIn: []string{"dev"}},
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
func (m *Module) connection(rt module.Runtime) (conn, error) {
	if dsn := rt.Config.String("dsn", ""); dsn != "" {
		return conn{DSN: dsn, Display: "dsn from config"}, nil
	}
	var c credentials
	cnf := rt.Config.String("cnf", "")
	if cnf == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cnf = home + "/.my.cnf"
		}
	}
	if b, err := readFile(cnf); err == nil {
		c = parseCnf(b)
	}
	if v := rt.Config.String("user", ""); v != "" {
		c.User = v
	}
	if v := rt.Config.String("password", ""); v != "" {
		c.Password = v
	}
	if v := rt.Config.String("socket", ""); v != "" {
		c.Socket, c.Host = v, ""
	}
	if v := rt.Config.String("host", ""); v != "" {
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
	lastDig time.Time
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
		s.d.Close()
		s.d = nil
	}
	s.prev, s.vars = nil, nil
}

func (s *session) close() {
	s.drop()
	s.slow.stop()
	s.slow = nil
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
		v, err := s.d.Variables(qctx, "version", "version_comment", "max_connections", "slow_query_log", "slow_query_log_file", "long_query_time", "datadir", "performance_schema")
		if err != nil {
			return err
		}
		s.vars = v
		s.startSlow(ctx)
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
			s.m.rt.Emit.Emit(idQueries, s.queryTable(ths))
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
	return nil
}

// startSlow follows the slow log if the server has it on and we can read it.
func (s *session) startSlow(ctx context.Context) {
	if !s.m.visible(idSlow) || s.slow != nil {
		return
	}
	on := strings.EqualFold(s.vars["slow_query_log"], "ON") || s.vars["slow_query_log"] == "1"
	file := s.vars["slow_query_log_file"]
	switch {
	case !on:
		s.m.rt.Emit.Emit(idSlow, module.LogLine{Level: module.LevelInfo, Text: "the slow query log is off: SET GLOBAL slow_query_log = 'ON' (and long_query_time) to see slow statements here"})
		s.slow = &slowFollower{cancel: func() {}, done: closed()}
	case file == "":
		s.m.rt.Emit.Emit(idSlow, module.LogLine{Level: module.LevelInfo, Text: "the server logs slow queries to a table, not a file; stacktop follows files only"})
		s.slow = &slowFollower{cancel: func() {}, done: closed()}
	default:
		if !path.IsAbs(file) {
			file = path.Join(s.vars["datadir"], file)
		}
		s.slow = s.m.followSlow(ctx, file, s.m.rt.Config.Bool("redact_literals", true))
	}
}

func closed() chan struct{} { c := make(chan struct{}); close(c); return c }

// ---- statistics ----

func num(st map[string]string, k string) float64 {
	f, _ := strconv.ParseFloat(st[k], 64)
	return f
}

func (s *session) emitStats(st map[string]string) {
	now := s.m.rt.Services.Clock().Now()
	cur := map[string]float64{}
	for _, k := range []string{"Questions", "Slow_queries", "Connections", "Aborted_connects", "Aborted_clients",
		"Innodb_buffer_pool_reads", "Innodb_buffer_pool_read_requests", "Created_tmp_disk_tables"} {
		cur[k] = num(st, k)
	}
	dt := now.Sub(s.prevAt).Seconds()
	have := s.prev != nil && dt > 0
	delta := func(k string) float64 {
		if !have || cur[k] < s.prev[k] {
			return 0
		}
		return cur[k] - s.prev[k]
	}
	qps := delta("Questions") / max(dt, 1e-9)
	s.prev, s.prevAt = cur, now

	connected, running := num(st, "Threads_connected"), num(st, "Threads_running")
	maxConn, _ := strconv.ParseFloat(s.vars["max_connections"], 64)
	sev := func(c bool, v module.Severity) module.Severity {
		if c {
			return v
		}
		return module.SevNone
	}
	threads := fmt.Sprintf("%.0f connected, %.0f running", connected, running)
	connSev := module.SevNone
	if maxConn > 0 {
		threads += fmt.Sprintf(" (max %.0f)", maxConn)
		switch {
		case connected >= maxConn*0.95:
			connSev = module.SevError
		case connected >= maxConn*0.8:
			connSev = module.SevWarn
		}
	}
	items := []module.KV{
		{Key: "server", Value: strings.TrimSpace(s.vars["version"] + " " + short(s.vars["version_comment"]))},
		{Key: "uptime", Value: humanSeconds(num(st, "Uptime"))},
		{Key: "queries", Value: fmt.Sprintf("%.0f/s  (%.0f total)", qps, cur["Questions"])},
		{Key: "threads", Value: threads, Severity: connSev},
		{Key: "connections", Value: fmt.Sprintf("%.1f/s, aborted %.0f", delta("Connections")/max(dt, 1e-9), cur["Aborted_connects"]),
			Severity: sev(delta("Aborted_connects") > 0, module.SevWarn)},
		{Key: "slow queries", Value: fmt.Sprintf("%.0f  (long_query_time %ss)", cur["Slow_queries"], s.vars["long_query_time"]),
			Severity: sev(delta("Slow_queries") > 0, module.SevWarn)},
	}
	if req := delta("Innodb_buffer_pool_read_requests"); req > 0 {
		hit := 100 * (1 - delta("Innodb_buffer_pool_reads")/req)
		items = append(items, module.KV{Key: "buffer pool hit", Value: fmt.Sprintf("%.1f%%", hit), Severity: sev(hit < 95, module.SevWarn)})
	}
	if tmp := delta("Created_tmp_disk_tables"); tmp > 0 {
		items = append(items, module.KV{Key: "tmp tables on disk", Value: fmt.Sprintf("%.0f in the last poll", tmp), Severity: module.SevWarn})
	}
	if w := num(st, "Innodb_row_lock_current_waits"); w > 0 {
		items = append(items, module.KV{Key: "row lock waits", Value: fmt.Sprintf("%.0f waiting now", w), Severity: module.SevWarn})
	}
	s.m.rt.Emit.Emit(idStats, module.StatData{Items: items})
	if have && s.m.visible(idQPS) {
		s.m.rt.Emit.Emit(idQPS, module.SparklineData{Label: "queries", Point: qps, Unit: "/s"})
	}
	if s.m.visible(idThreads) {
		s.m.rt.Emit.Emit(idThreads, module.SparklineData{Label: "running", Point: running})
	}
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
