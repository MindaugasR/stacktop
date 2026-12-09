package mysql

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type recorder struct {
	mu       sync.Mutex
	emits    map[string][]module.WidgetData
	statuses []module.ModuleStatus
}

func newRecorder() *recorder { return &recorder{emits: map[string][]module.WidgetData{}} }
func (r *recorder) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	r.emits[id] = append(r.emits[id], d)
	r.mu.Unlock()
}
func (r *recorder) Status(s module.ModuleStatus) {
	r.mu.Lock()
	r.statuses = append(r.statuses, s)
	r.mu.Unlock()
}
func (*recorder) Control(string, string, module.ControlState) {}
func (*recorder) Clear(string)                                {}
func (r *recorder) last(id string) module.WidgetData {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.emits[id]; len(l) > 0 {
		return l[len(l)-1]
	}
	return nil
}
func (r *recorder) count(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.emits[id])
}
func (r *recorder) status() module.ModuleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.statuses) == 0 {
		return module.ModuleStatus{Message: "(none)"}
	}
	return r.statuses[len(r.statuses)-1]
}

func eventually(t *testing.T, cond func() bool, what string) {
	t.Helper()
	for end := time.Now().Add(4 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// fakeDB answers like a server.
type fakeDB struct {
	mu      sync.Mutex
	status  map[string]string
	vars    map[string]string
	threads []thread
	digests []digest
	err     error // returned by every call while set
	opens   int
	thErr   error
	digErr  error

	hist     []histRow
	histErr  error
	slowRows []slowRow
	errRows  []errRow
	repl     map[string]string
	locks    []lockWait
	sizes    []tableSize
	tracked  uint64
	slowErr  error
	errErr   error
	slowArgs []string
	errArgs  []string
}

func (f *fakeDB) set(fn func()) { f.mu.Lock(); fn(); f.mu.Unlock() }
func (f *fakeDB) Close() error  { return nil }
func (f *fakeDB) Status(context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]string{}
	for k, v := range f.status {
		out[k] = v
	}
	return out, nil
}
func (f *fakeDB) Variables(context.Context, ...string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.vars, f.err
}
func (f *fakeDB) Processlist(context.Context) ([]thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]thread(nil), f.threads...), f.thErr
}
func (f *fakeDB) Digests(context.Context, int) ([]digest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.digests, f.digErr
}

func (f *fakeDB) SlowTable(_ context.Context, after string) ([]slowRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.slowArgs = append(f.slowArgs, after)
	var out []slowRow
	for _, r := range f.slowRows {
		if r.Start > after {
			out = append(out, r)
		}
	}
	return out, f.slowErr
}
func (f *fakeDB) ErrorTable(_ context.Context, after string) ([]errRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errArgs = append(f.errArgs, after)
	var out []errRow
	for _, r := range f.errRows {
		if r.Logged > after {
			out = append(out, r)
		}
	}
	return out, f.errErr
}
func (f *fakeDB) History(context.Context) ([]histRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]histRow(nil), f.hist...), f.histErr
}
func (f *fakeDB) Replication(context.Context) (map[string]string, error) { return f.repl, nil }
func (f *fakeDB) Locks(context.Context) ([]lockWait, error)              { return f.locks, nil }
func (f *fakeDB) Sizes(context.Context, int) ([]tableSize, error)        { return f.sizes, nil }
func (f *fakeDB) TrackedMemory(context.Context) (uint64, error)          { return f.tracked, nil }

func newFake() *fakeDB {
	return &fakeDB{
		vars: map[string]string{"version": "5.7.44", "version_comment": "MySQL Community Server (GPL)", "max_connections": "100",
			"long_query_time": "1.000000", "slow_query_log": "OFF", "performance_schema": "ON"},
		status: map[string]string{"Uptime": "93720", "Questions": "1000", "Threads_connected": "10", "Threads_running": "2",
			"Slow_queries": "0", "Connections": "50", "Aborted_connects": "0"},
	}
}

func start(t *testing.T, f *fakeDB, cfg module.Config, widgets ...string) (*Module, *recorder) {
	svc := services.New(services.Options{})
	t.Cleanup(func() { svc.Close() })
	rec := newRecorder()
	m := New()
	m.open = func(conn) (db, error) {
		f.set(func() { f.opens++ })
		return f, nil
	}
	if cfg == nil {
		cfg = module.Config{}
	}
	cfg["interval"] = "500ms"
	cfg["user"] = "stacktop"
	if err := m.Start(context.Background(), module.Runtime{Config: cfg, Widgets: widgets, Emit: rec, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Stop() })
	return m, rec
}

func kv(d module.WidgetData) map[string]module.KV {
	out := map[string]module.KV{}
	for _, i := range d.(module.StatData).Items {
		out[i.Key] = i
	}
	return out
}

func TestParseCnfAndBuildConn(t *testing.T) {
	c := parseCnf([]byte("[mysqld]\nport=1\n[client]\nuser = monitor\npassword = \"s3cr#t\"\nsocket=/tmp/my.sock\n"))
	if c.User != "monitor" || c.Password != "s3cr#t" || c.Socket != "/tmp/my.sock" {
		t.Errorf("%+v", c)
	}
	cn := buildConn(c)
	if !strings.Contains(cn.DSN, "s3cr#t") || strings.Contains(cn.Display, "s3cr#t") || cn.Display != "monitor@/tmp/my.sock" {
		t.Errorf("%+v", cn)
	}
	if !strings.Contains(cn.DSN, "program_name%3Astacktop") {
		t.Errorf("the connection names itself: %s", cn.DSN)
	}
	if cn := buildConn(credentials{User: "u", Host: "db.internal"}); cn.Display != "u@db.internal:3306" {
		t.Errorf("a bare host gets the default port: %+v", cn)
	}
	if c := parseCnf([]byte("[client]\nhost=h\nport=3307\n")); c.Host != "h:3307" {
		t.Errorf("%+v", c)
	}
}

func TestRedact(t *testing.T) {
	got := redact(`SELECT * FROM u WHERE email = 'a@b.c' AND name = "O\"Neil" AND n = 5 AND x = 'it''s' AND h = 0xDEADBEEFCAFE`)
	want := `SELECT * FROM u WHERE email = '?' AND name = '?' AND n = 5 AND x = '?' AND h = 0x?`
	if got != want {
		t.Errorf("%q", got)
	}
	if oneLine("a \n\t b  c", 100) != "a b c" || oneLine("abcdef", 4) != "abc…" {
		t.Error("oneLine")
	}
}

func TestSlowEntryAssembly(t *testing.T) {
	b, _ := os.ReadFile(filepath.Join("..", "..", "testdata", "mysql", "slow.log"))
	e := slowEntry{redact: true}
	var got []module.LogLine
	for _, l := range strings.Split(string(b), "\n") {
		if line, ok := e.feed(l); ok {
			got = append(got, line)
		}
	}
	if line, ok := e.finish(); ok {
		got = append(got, line)
	}
	if len(got) != 2 {
		t.Fatalf("%d entries: %+v", len(got), got)
	}
	a := got[0]
	if a.Source != "app@shop" || a.Level != module.LevelWarn || a.Time.Year() != 2026 ||
		a.Text != "2.50s  rows 1/1200000  SELECT COUNT(*) FROM orders WHERE email = '?' AND total > 100;" {
		t.Errorf("%+v", a)
	}
	if got[1].Level != module.LevelError || !strings.HasPrefix(got[1].Text, "12.00s") || got[1].Source != "report" {
		t.Errorf("12 s is an error: %+v", got[1])
	}
}

func TestDetect(t *testing.T) {
	d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"systemd", "mariadbd"}})
	if !d.Found {
		t.Errorf("%+v", d)
	}
	if New().Detect(context.Background(), services.FakeEnv{Procs: []string{"nginx"}}).Found {
		t.Error("no server")
	}
}

func TestStatsAndRates(t *testing.T) {
	f := newFake()
	_, rec := start(t, f, nil, idStats, idQPS, idThreads)
	eventually(t, func() bool { return rec.count(idStats) >= 1 }, "first poll")
	q := 1000
	eventually(t, func() bool {
		q += 500
		f.set(func() { f.status["Questions"] = itoa(q) })
		v := kv(rec.last(idStats))["queries"].Value
		return !strings.HasPrefix(v, "0/s") && rec.count(idQPS) >= 1
	}, "qps")
	s := kv(rec.last(idStats))
	if s["server"].Value != "5.7.44" || s["uptime"].Value != "1d 2h 2m" || s["threads"].Value != "10 connected, 2 running (max 100)" {
		t.Errorf("%+v", s)
	}
	if s["threads"].Severity != module.SevNone {
		t.Error("10 of 100 is fine")
	}
	f.set(func() {
		f.status["Threads_connected"] = "97"
		f.status["Slow_queries"] = "3"
		f.status["Innodb_row_lock_current_waits"] = "2"
	})
	eventually(t, func() bool { return kv(rec.last(idStats))["threads"].Severity == module.SevError }, "near max_connections")
	if g := rec.last(idThreads).(module.SparklineData); g.Point != 2 {
		t.Errorf("%+v", g)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestQueriesTableRedactsAndSorts(t *testing.T) {
	f := newFake()
	f.threads = []thread{
		{ID: 1, User: "app", DB: "shop", Command: "Query", Time: 1, State: "executing", Info: "SELECT 1"},
		{ID: 2, User: "app", DB: "shop", Command: "Query", Time: 40, State: "Sending data", Info: "SELECT * FROM u WHERE email = 'x@y.z'\n  AND id = 7"},
		{ID: 3, User: "app", DB: "shop", Command: "Query", Time: 6, State: "update", Info: "UPDATE t SET a = 'secret'"},
	}
	_, rec := start(t, f, nil, idQueries)
	eventually(t, func() bool { return rec.count(idQueries) >= 1 }, "table")
	td := rec.last(idQueries).(module.TableData)
	if len(td.Rows) != 3 || td.Rows[0][0].Text != "2" || td.Rows[0][3].Severity != module.SevError || td.Rows[2][0].Text != "1" ||
		td.Rows[1][3].Severity != module.SevWarn {
		t.Fatalf("%+v", td.Rows)
	}
	if q := td.Rows[0][5].Text; q != "SELECT * FROM u WHERE email = '?' AND id = 7" {
		t.Errorf("%q", q)
	}
	if strings.Contains(td.Rows[1][5].Text, "secret") {
		t.Error("literal leaked")
	}
}

func TestQueriesCanShowLiterals(t *testing.T) {
	f := newFake()
	f.threads = []thread{{ID: 1, Info: "SELECT 'plain'"}}
	_, rec := start(t, f, module.Config{"redact_literals": false}, idQueries)
	eventually(t, func() bool { return rec.count(idQueries) >= 1 }, "table")
	if got := rec.last(idQueries).(module.TableData).Rows[0][5].Text; got != "SELECT 'plain'" {
		t.Errorf("%q", got)
	}
}

func TestDigestAndItsErrors(t *testing.T) {
	f := newFake()
	f.digests = []digest{{Text: "SELECT * FROM `t` WHERE `a` = ?", Count: 4, TotalPs: 8e12, Examined: 1000, RowsSent: 10}}
	_, rec := start(t, f, nil, idDigest)
	eventually(t, func() bool { return rec.count(idDigest) >= 1 }, "digest")
	td := rec.last(idDigest).(module.TableData)
	if td.Rows[0][1].Text != "4" || td.Rows[0][2].Text != "2.00s" || td.Rows[0][2].Severity != module.SevWarn || td.Rows[0][3].Text != "8.00s" || td.Rows[0][4].Text != "100" {
		t.Errorf("%+v", td.Rows)
	}

	g := newFake()
	g.vars["performance_schema"] = "OFF"
	g.digErr = errors.New("table doesn't exist")
	_, rec = start(t, g, nil, idDigest)
	eventually(t, func() bool { return rec.count(idDigest) >= 1 }, "digest error")
	if txt := rec.last(idDigest).(module.TableData).Rows[0][0].Text; !strings.Contains(txt, "performance_schema is off") {
		t.Errorf("%q", txt)
	}
}

func TestAccessDeniedExplainsAndRecovers(t *testing.T) {
	f := newFake()
	f.err = errors.New("Error 1045 (28000): Access denied for user 'x'@'localhost'")
	_, rec := start(t, f, nil, idStats)
	eventually(t, func() bool { return rec.status().State == module.Warn }, "warning")
	if msg := rec.status().Message; !strings.Contains(msg, "GRANT PROCESS") || !strings.Contains(msg, "stacktop@") {
		t.Errorf("%q", msg)
	}
	f.set(func() { f.err = nil })
	eventually(t, func() bool { return rec.status().State == module.OK && rec.count(idStats) >= 1 }, "recovered")
	f.mu.Lock()
	opens := f.opens
	f.mu.Unlock()
	if opens < 2 {
		t.Errorf("a failed connection is dropped and reopened, opens=%d", opens)
	}
}

func TestDescribeCases(t *testing.T) {
	c := conn{Display: "u@host:3306"}
	for err, want := range map[string]string{
		"dial tcp 127.0.0.1:3306: connect: connection refused":  "connection refused",
		"dial unix /x.sock: connect: no such file or directory": "socket does not exist",
		"dial unix /x.sock: connect: permission denied":         "TCP",
		"read tcp: i/o timeout":                                 "timeout",
	} {
		if got := describe(c, errors.New(err)); !strings.Contains(got, want) {
			t.Errorf("%q -> %q", err, got)
		}
	}
}

func TestSlowLogFollowedAndOffExplained(t *testing.T) {
	dir := t.TempDir()
	slow := filepath.Join(dir, "slow.log")
	os.WriteFile(slow, nil, 0o644)
	f := newFake()
	f.vars["slow_query_log"], f.vars["slow_query_log_file"], f.vars["log_output"] = "ON", slow, "FILE"
	_, rec := start(t, f, nil, idStats, idSlow)
	eventually(t, func() bool { return rec.count(idStats) >= 1 }, "poll")
	time.Sleep(200 * time.Millisecond)
	b, _ := os.ReadFile(filepath.Join("..", "..", "testdata", "mysql", "slow.log"))
	fh, _ := os.OpenFile(slow, os.O_APPEND|os.O_WRONLY, 0)
	fh.Write(b)
	fh.Close()
	eventually(t, func() bool { return rec.count(idSlow) >= 2 }, "slow entries")
	if l := rec.last(idSlow).(module.LogLine); !strings.Contains(l.Text, "SLEEP(12)") {
		t.Errorf("%+v", l)
	}

	_, rec = start(t, newFake(), nil, idSlow)
	eventually(t, func() bool { return rec.count(idSlow) >= 1 }, "explanation")
	if l := rec.last(idSlow).(module.LogLine); !strings.Contains(l.Text, "slow query log is off") {
		t.Errorf("%+v", l)
	}
}

func TestStopDoesNotHang(t *testing.T) {
	m, rec := start(t, newFake(), nil, idStats, idQueries, idSlow)
	eventually(t, func() bool { return rec.count(idStats) >= 1 }, "poll")
	done := make(chan struct{})
	go func() { m.Stop(); m.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop hangs")
	}
}

func TestSlowLogFallsBackToTable(t *testing.T) {
	f := newFake()
	f.vars["slow_query_log"], f.vars["log_output"] = "ON", "FILE,TABLE"
	f.vars["slow_query_log_file"] = filepath.Join(t.TempDir(), "not-here.log") // another filesystem
	f.slowRows = []slowRow{{Start: "2026-12-09 18:21:14.000001", UserHost: "app[app] @ web [10.0.0.1]", DB: "shop", QuerySecs: 2.5, Sent: 1, Examined: 900, SQL: "SELECT * FROM o WHERE e = 'a@b.c'"}}
	_, rec := start(t, f, nil, idStats, idSlow)
	eventually(t, func() bool { return rec.count(idSlow) >= 1 }, "table rows")
	l := rec.last(idSlow).(module.LogLine)
	if l.Source != "app@shop" || l.Text != "2.50s  rows 1/900  SELECT * FROM o WHERE e = '?'" || l.Level != module.LevelWarn {
		t.Errorf("%+v", l)
	}
	// only entries after the cursor are fetched next time, so nothing repeats
	time.Sleep(1200 * time.Millisecond)
	f.mu.Lock()
	args := append([]string(nil), f.slowArgs...)
	f.mu.Unlock()
	if args[0] != "" || args[len(args)-1] != "2026-12-09 18:21:14.000001" || rec.count(idSlow) != 1 {
		t.Errorf("args %q, lines %d", args, rec.count(idSlow))
	}
}

func TestSlowLogOnlyFileOutputExplains(t *testing.T) {
	f := newFake()
	f.vars["slow_query_log"], f.vars["log_output"] = "ON", "FILE"
	f.vars["slow_query_log_file"] = filepath.Join(t.TempDir(), "nope.log")
	_, rec := start(t, f, nil, idSlow)
	eventually(t, func() bool { return rec.count(idSlow) >= 1 }, "explanation")
	if l := rec.last(idSlow).(module.LogLine); !strings.Contains(l.Text, "log_output") || l.Level != module.LevelWarn {
		t.Errorf("%+v", l)
	}
}

func TestErrorLogFromTableAndFile(t *testing.T) {
	f := newFake()
	f.vars["log_error"] = "stderr"
	f.errRows = []errRow{
		{Logged: "2026-12-09 18:00:00.000001", Prio: "Warning", Subsystem: "Server", Data: "Aborted connection 9"},
		{Logged: "2026-12-09 18:00:01.000001", Prio: "Error", Subsystem: "InnoDB", Data: "Table is full"},
		{Logged: "2026-12-09 18:00:02.000001", Prio: "System", Subsystem: "Server", Data: "ready"},
	}
	_, rec := start(t, f, nil, idErrors)
	eventually(t, func() bool { return rec.count(idErrors) >= 3 }, "rows")
	l := rec.last(idErrors).(module.LogLine)
	if l.Level != module.LevelInfo || l.Source != "Server" {
		t.Errorf("%+v", l)
	}
	rec.mu.Lock()
	second := rec.emits[idErrors][1].(module.LogLine)
	rec.mu.Unlock()
	if second.Level != module.LevelError || second.Source != "InnoDB" {
		t.Errorf("%+v", second)
	}

	// a log file that can be read wins over the table
	dir := t.TempDir()
	log := filepath.Join(dir, "error.log")
	os.WriteFile(log, nil, 0o644)
	g := newFake()
	g.vars["log_error"] = log
	_, rec = start(t, g, nil, idErrors)
	eventually(t, func() bool { return rec.count(idStats) == 0 }, "no-op")
	time.Sleep(700 * time.Millisecond)
	fh, _ := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
	fh.WriteString("2026-12-09T18:21:14.123456Z 0 [Warning] [MY-010068] [Server] CA certificate is self signed\n")
	fh.Close()
	eventually(t, func() bool { return rec.count(idErrors) >= 1 }, "file line")
	if l := rec.last(idErrors).(module.LogLine); l.Level != module.LevelWarn || l.Source != "Server" || l.Text != "CA certificate is self signed" {
		t.Errorf("%+v", l)
	}
}

func TestParseErrorLine(t *testing.T) {
	cases := []struct {
		in    string
		level module.Level
		text  string
	}{
		{"2026-12-09T18:21:14.123456Z 0 [ERROR] [MY-010119] [Server] Aborting", module.LevelError, "Aborting"},
		{"2026-12-09T18:21:14.123456Z 0 [Note] InnoDB: Buffer pool", module.LevelInfo, "InnoDB: Buffer pool"},
		{"2026-12-09 18:21:14 0 [Warning] Aborted connection", module.LevelWarn, "Aborted connection"},
		{"stack trace follows", module.LevelInfo, "stack trace follows"},
	}
	for _, c := range cases {
		if l := parseErrorLine(c.in); l.Level != c.level || l.Text != c.text {
			t.Errorf("%q -> %+v", c.in, l)
		}
	}
}

func TestCommandsAndInnoDB(t *testing.T) {
	f := newFake()
	f.status["Innodb_buffer_pool_pages_total"], f.status["Innodb_buffer_pool_pages_free"], f.status["Innodb_buffer_pool_pages_dirty"] = "1000", "200", "100"
	_, rec := start(t, f, nil, idCmds, idInnoDB, idTraffic)
	eventually(t, func() bool { return rec.count(idInnoDB) >= 1 }, "first")
	n := 100
	eventually(t, func() bool {
		n += 1000
		f.set(func() {
			f.status["Com_select"], f.status["Select_scan"] = itoa(n), itoa(n)
			f.status["Innodb_rows_read"], f.status["Bytes_sent"] = itoa(n*10), itoa(n*100)
		})
		return kv(rec.last(idCmds))["select"].Value != "0.0/s" && rec.count(idTraffic) >= 1 &&
			strings.HasPrefix(kv(rec.last(idInnoDB))["rows"].Value, "read ") && !strings.HasPrefix(kv(rec.last(idInnoDB))["rows"].Value, "read 0/s")
	}, "rates")
	c := kv(rec.last(idCmds))
	if c["full table scans"].Severity != module.SevWarn {
		t.Errorf("%+v", c)
	}
	in := kv(rec.last(idInnoDB))
	if in["buffer pool"].Value != "15.6M, 80% used, 10.0% dirty" {
		t.Errorf("%+v", in["buffer pool"])
	}
}

func TestReplicationItems(t *testing.T) {
	if got := replicationItems(map[string]string{}, nil); got[0].Value != "not a replica" {
		t.Errorf("%+v", got)
	}
	got := replicationItems(map[string]string{"Replica_IO_Running": "Yes", "Replica_SQL_Running": "No", "Source_Host": "db1", "Source_Port": "3306",
		"Seconds_Behind_Source": "42", "Last_Error": "Duplicate entry"}, nil)
	by := map[string]module.KV{}
	for _, i := range got {
		by[i.Key] = i
	}
	if by["io thread"].Severity != module.SevNone || by["sql thread"].Severity != module.SevError || by["lag"].Value != "42 s" ||
		by["lag"].Severity != module.SevError || by["source"].Value != "db1:3306" || by["last error"].Value != "Duplicate entry" {
		t.Errorf("%+v", by)
	}
	old := replicationItems(map[string]string{"Slave_IO_Running": "Yes", "Slave_SQL_Running": "Yes", "Seconds_Behind_Master": "NULL"}, nil)
	for _, i := range old {
		if i.Key == "lag" && i.Severity != module.SevError {
			t.Errorf("NULL lag is a problem: %+v", i)
		}
	}
}

func TestLocksSizesAndTrackedMemory(t *testing.T) {
	f := newFake()
	f.locks = []lockWait{{AgeSecs: 12, WaitingPID: 5, WaitingQuery: "UPDATE t SET a = 'x'", BlockingPID: 4, BlockingQuery: "SELECT * FROM t FOR UPDATE"}}
	f.sizes = []tableSize{{Schema: "shop", Table: "orders", Rows: 1000, Data: 2 << 20, Index: 1 << 20}}
	f.tracked = 512 << 20
	_, rec := start(t, f, nil, idLocks, idSizes, idMem, idRepl)
	eventually(t, func() bool { return rec.count(idLocks) >= 1 && rec.count(idSizes) >= 1 && rec.count(idRepl) >= 1 }, "extras")
	l := rec.last(idLocks).(module.TableData)
	if l.Rows[0][0].Text != "12s" || l.Rows[0][0].Severity != module.SevError || l.Rows[0][3].Text != "UPDATE t SET a = '?'" || l.Rows[0][2].Text != "4" {
		t.Errorf("%+v", l.Rows)
	}
	sz := rec.last(idSizes).(module.TableData)
	if sz.Rows[0][0].Text != "shop.orders" || sz.Rows[0][4].Text != "3.0M" {
		t.Errorf("%+v", sz.Rows)
	}
	// mysqld is not a process on this machine: the server's own accounting is used
	eventually(t, func() bool { return rec.count(idMem) >= 1 }, "tracked memory")
	if g := rec.last(idMem).(module.SparklineData); g.Label != "tracked" || g.Point != float64(512<<20) {
		t.Errorf("%+v", g)
	}
}

func TestHistoryReportsFinishedStatementsOnce(t *testing.T) {
	f := newFake()
	f.hist = []histRow{{Thread: 1, Event: 5, User: "app", Schema: "shop", SQL: "SELECT 'old'", Ps: 1e9}}
	_, rec := start(t, f, nil, idStats, idHistory)
	eventually(t, func() bool { return rec.count(idHistory) >= 2 }, "backfill")
	rec.mu.Lock()
	head, old := rec.emits[idHistory][0].(module.LogLine), rec.emits[idHistory][1].(module.LogLine)
	rec.mu.Unlock()
	if !strings.Contains(head.Text, "just before stacktop looked") || !strings.Contains(old.Text, "SELECT '?'") {
		t.Errorf("backfill: %+v / %+v", head, old)
	}
	time.Sleep(700 * time.Millisecond)
	if rec.count(idHistory) != 2 {
		t.Fatal("the backfill is not repeated")
	}
	f.set(func() {
		f.hist = append(f.hist,
			histRow{Thread: 1, Event: 6, User: "app", Schema: "shop", SQL: "SELECT * FROM o WHERE e = 'a@b.c'", Ps: 2_500_000_000_000, Sent: 3, Examined: 900},
			histRow{Thread: 2, Event: 1, User: "web", SQL: "INSERT INTO t VALUES (1)", Ps: 4_000_000_000, Errno: 1062, ErrText: "Duplicate entry '1' for key 'PRIMARY'"})
	})
	eventually(t, func() bool { return rec.count(idHistory) >= 4 }, "new statements")
	time.Sleep(1200 * time.Millisecond) // later polls do not repeat them
	if rec.count(idHistory) != 4 {
		t.Fatalf("%d lines, each statement must appear once", rec.count(idHistory))
	}
	rec.mu.Lock()
	a, b := rec.emits[idHistory][2].(module.LogLine), rec.emits[idHistory][3].(module.LogLine)
	rec.mu.Unlock()
	if a.Source != "app@shop" || a.Level != module.LevelWarn || a.Text != "  2.50s  rows 3/900  SELECT * FROM o WHERE e = '?'" {
		t.Errorf("%+v", a)
	}
	if b.Level != module.LevelError || !strings.Contains(b.Text, "ERROR 1062") || b.Source != "web" {
		t.Errorf("%+v", b)
	}
}

func TestHistoryOffSaysHowToTurnItOn(t *testing.T) {
	f := newFake()
	f.histErr = errHistoryOff
	_, rec := start(t, f, nil, idHistory)
	eventually(t, func() bool { return rec.count(idHistory) >= 1 }, "explanation")
	time.Sleep(700 * time.Millisecond)
	if l := rec.last(idHistory).(module.LogLine); !strings.Contains(l.Text, "setup_consumers") || rec.count(idHistory) != 1 {
		t.Errorf("%+v (%d lines: said once)", l, rec.count(idHistory))
	}
}

func TestIdleQueriesTableSaysSo(t *testing.T) {
	_, rec := start(t, newFake(), nil, idQueries)
	eventually(t, func() bool { return rec.count(idQueries) >= 1 }, "table")
	if td := rec.last(idQueries).(module.TableData); len(td.Rows) != 1 || !strings.Contains(td.Rows[0][0].Text, "nothing is running") {
		t.Errorf("%+v", td.Rows)
	}
}
