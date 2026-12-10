package postgres

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
	"github.com/jackc/pgx/v5/pgconn"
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

// waitFor polls until f is true.
func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if f() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type fakeDB struct {
	vars    map[string]string
	sess    sessionCounts
	acts    []backend
	dbs     []dbStat
	locks   []lockWait
	stmts   []statement
	stmtErr error
	tables  []tableStat
	repl    replication
	replErr error
}

func (f *fakeDB) Settings(context.Context, ...string) (map[string]string, error) { return f.vars, nil }
func (f *fakeDB) Uptime(context.Context) (time.Duration, error)                  { return 26 * time.Hour, nil }
func (f *fakeDB) Sessions(context.Context) (sessionCounts, error)                { return f.sess, nil }
func (f *fakeDB) Activity(context.Context, bool) ([]backend, error)              { return f.acts, nil }
func (f *fakeDB) Databases(context.Context) ([]dbStat, error)                    { return f.dbs, nil }
func (f *fakeDB) Locks(context.Context) ([]lockWait, error)                      { return f.locks, nil }
func (f *fakeDB) Statements(context.Context, int) ([]statement, error)           { return f.stmts, f.stmtErr }
func (f *fakeDB) Tables(context.Context, int) ([]tableStat, error)               { return f.tables, nil }
func (f *fakeDB) Replication(context.Context) (replication, error)               { return f.repl, f.replErr }
func (f *fakeDB) Close() error                                                   { return nil }

func newFake() *fakeDB {
	return &fakeDB{
		vars: map[string]string{"server_version": "16.3", "server_version_num": "160003", "max_connections": "100",
			"track_activities": "on", "track_counts": "on", "shared_preload_libraries": ""},
		sess: sessionCounts{Total: 12, Active: 2, IdleInTx: 1, Idle: 9},
		dbs:  []dbStat{{Name: "app", Backends: 12, Commit: 900, Rollback: 100, BlksHit: 9500, BlksRead: 500, Size: 5 << 20}},
	}
}

func start(t *testing.T, f *fakeDB, widgets ...string) *recorder {
	t.Helper()
	svc := services.New(services.Options{})
	t.Cleanup(func() { _ = svc.Close() })
	rec := newRecorder()
	m := New()
	m.open = func(context.Context, conn) (db, error) { return f, nil }
	cfg := module.Config{"interval": "500ms"}
	if err := m.Start(context.Background(), module.Runtime{Config: cfg, Widgets: widgets, Emit: rec, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop() })
	return rec
}

func kv(d module.WidgetData) map[string]module.KV {
	out := map[string]module.KV{}
	if d == nil {
		return out
	}
	for _, i := range d.(module.StatData).Items {
		out[i.Key] = i
	}
	return out
}

func TestStatsShowTheBasics(t *testing.T) {
	rec := start(t, newFake(), idStats)
	waitFor(t, "stats", func() bool { return rec.last(idStats) != nil })
	m := kv(rec.last(idStats))
	for k, want := range map[string]string{"server": "PostgreSQL 16.3", "uptime": "1d 2h 0m", "connections": "12 of 100"} {
		if !strings.Contains(m[k].Value, want) {
			t.Errorf("%s = %q, want it to contain %q", k, m[k].Value, want)
		}
	}
	if m["cache hit rate"].Value != "95.0%" {
		t.Errorf("cache hit rate = %q", m["cache hit rate"].Value)
	}
	if m["idle in transaction"].Severity != module.SevWarn {
		t.Errorf("idle in transaction should warn: %+v", m["idle in transaction"])
	}
}

func TestHiddenSessionsAreExplained(t *testing.T) {
	f := newFake()
	f.sess.Unknown = 3
	rec := start(t, f, idStats)
	waitFor(t, "stats", func() bool { return rec.last(idStats) != nil })
	if v := kv(rec.last(idStats))["privileges"].Value; !strings.Contains(v, "pg_monitor") {
		t.Errorf("privileges = %q", v)
	}
}

func TestQueriesRedactLiteralsAndHideForeignText(t *testing.T) {
	f := newFake()
	f.acts = []backend{
		{PID: 1, User: "app", DB: "app", State: "active", Secs: 7, Query: "SELECT * FROM users WHERE email = 'a@b.lt' AND id = 5"},
		{PID: 2, User: "other", DB: "app", State: "active", Secs: 1, Query: "<insufficient privilege>", Hidden: true},
		{PID: 3, User: "app", DB: "app", State: "idle in transaction", Secs: 40, Query: "UPDATE t SET x = 1"},
	}
	rec := start(t, f, idStats, idQueries)
	waitFor(t, "queries", func() bool { return rec.last(idQueries) != nil })
	td := rec.last(idQueries).(module.TableData)
	if len(td.Rows) != 4 { // 3 sessions + the privilege note
		t.Fatalf("rows = %d", len(td.Rows))
	}
	q := td.Rows[0][6].Text
	if strings.Contains(q, "a@b.lt") || !strings.Contains(q, "id = 5") {
		t.Errorf("query = %q", q)
	}
	if td.Rows[0][3].Severity != module.SevWarn || td.Rows[2][3].Severity != module.SevError {
		t.Errorf("severities: %v %v", td.Rows[0][3].Severity, td.Rows[2][3].Severity)
	}
	if !strings.Contains(td.Rows[1][6].Text, "hidden") {
		t.Errorf("foreign text not hidden: %q", td.Rows[1][6].Text)
	}
}

func TestStatementsErrorsSayWhatToDo(t *testing.T) {
	for code, want := range map[string]string{
		"42P01": "CREATE EXTENSION", "55000": "shared_preload_libraries", "42501": "pg_read_all_stats",
	} {
		f := newFake()
		f.stmtErr = &pgconn.PgError{Code: code, Message: "x"}
		rec := start(t, f, idStats, idStatements)
		waitFor(t, "statements "+code, func() bool { return rec.last(idStatements) != nil })
		got := rec.last(idStatements).(module.TableData).Rows[0][0].Text
		if !strings.Contains(got, want) {
			t.Errorf("%s: %q does not mention %q", code, got, want)
		}
	}
}

func TestStatementsRedactUtilityLiterals(t *testing.T) {
	f := newFake()
	f.stmts = []statement{{Query: "CREATE ROLE app LOGIN PASSWORD 'hunter2'", Calls: 1}}
	rec := start(t, f, idStats, idStatements)
	waitFor(t, "statements", func() bool { return rec.last(idStatements) != nil })
	if got := rec.last(idStatements).(module.TableData).Rows[0][0].Text; strings.Contains(got, "hunter2") {
		t.Errorf("password literal leaked: %q", got)
	}
}

// The UI keeps every column at the widest it has ever been, so a message must
// not make a narrow column wide: it goes in a column that is wide anyway.
func TestMessagesKeepTheColumnLayout(t *testing.T) {
	rec := start(t, newFake(), idStats, idQueries, idLocks)
	waitFor(t, "tables", func() bool { return rec.last(idQueries) != nil && rec.last(idLocks) != nil })
	for _, tc := range []struct {
		id   string
		wide int
	}{{idQueries, 6}, {idLocks, 2}} {
		td := rec.last(tc.id).(module.TableData)
		if len(td.Columns) < 6 {
			t.Fatalf("%s: an empty table lost its columns: %v", tc.id, td.Columns)
		}
		for i, c := range td.Rows[0] {
			if (i == tc.wide) != (c.Text != "") {
				t.Errorf("%s: the message is in column %d, want %d", tc.id, i, tc.wide)
			}
		}
	}
}

func TestOldServerIsRefused(t *testing.T) {
	f := newFake()
	f.vars["server_version_num"], f.vars["server_version"] = "110022", "11.22"
	rec := start(t, f, idStats)
	waitFor(t, "status", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.statuses) > 0
	})
	if got := rec.statuses[0].Message; !strings.Contains(got, "older than the 13") {
		t.Errorf("status = %q", got)
	}
}

func TestReplicationStates(t *testing.T) {
	if s := replicationStat(replication{Recovery: true, LagSecs: 62}, nil); s.Items[1].Severity != module.SevWarn {
		t.Errorf("lagging replica should warn: %+v", s)
	}
	if s := replicationStat(replication{}, nil); !strings.Contains(s.Items[1].Value, "no replica") {
		t.Errorf("%+v", s)
	}
	s := replicationStat(replication{Replicas: []replica{{Addr: "10.0.0.2", State: "streaming", Sync: "async", LagBytes: 100 << 20}}}, nil)
	if s.Items[1].Severity != module.SevWarn {
		t.Errorf("%+v", s)
	}
	if s := replicationStat(replication{}, errors.New("boom")); s.Items[0].Severity != module.SevWarn {
		t.Errorf("%+v", s)
	}
}

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		`SELECT 'it''s' , E'a\'b', 7`:                    `SELECT '?' , '?', 7`,
		`INSERT INTO t VALUES ($$secret$$, $tag$x$tag$)`: `INSERT INTO t VALUES ('?', '?')`,
	} {
		if got := redact(in); got != want {
			t.Errorf("redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildConnKeepsPasswordOutOfDisplay(t *testing.T) {
	c := buildConn("/var/run/postgresql", "", "mon", "it's secret", "", "")
	if strings.Contains(c.Display, "secret") || !strings.Contains(c.DSN, `password='it\'s secret'`) {
		t.Errorf("%+v", c)
	}
	if c := buildConn("", "", "", "", "", ""); c.DSN != "" || !strings.Contains(c.Display, "defaults") {
		t.Errorf("%+v", c)
	}
}

func TestDescribe(t *testing.T) {
	c := conn{Display: "host=db"}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&pgconn.PgError{Code: "28P01", Message: "password authentication failed"}, "CREATE ROLE stacktop"},
		{&pgconn.PgError{Code: "3D000", Message: "database \"x\" does not exist"}, "dbname"},
		{errors.New("dial tcp 127.0.0.1:5432: connect: connection refused"), "connection refused"},
		{errors.New("dial unix /run/postgresql/.s.PGSQL.5432: connect: no such file or directory"), "socket does not exist"},
	} {
		if got := describe(c, tc.err); !strings.Contains(got, tc.want) {
			t.Errorf("%v -> %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestDiagnoseReportsEachProbe(t *testing.T) {
	f := newFake()
	f.stmtErr = &pgconn.PgError{Code: "42P01", Message: "relation \"pg_stat_statements\" does not exist"}
	m := New()
	m.open = func(context.Context, conn) (db, error) { return f, nil }
	checks := m.Diagnose(context.Background(), module.Config{"host": "db"})
	by := map[string]module.Check{}
	for _, c := range checks {
		by[c.Name] = c
	}
	if by["connect"].State != module.CheckPass || by["version"].Detail != "16.3" {
		t.Errorf("%+v %+v", by["connect"], by["version"])
	}
	if c := by["pg_stat_statements"]; c.State != module.CheckWarn || !strings.Contains(c.Detail, "CREATE EXTENSION") {
		t.Errorf("%+v", c)
	}
	for _, c := range checks {
		if c.State == module.CheckFail {
			t.Errorf("unexpected failure: %+v", c)
		}
	}
}

func TestDiagnoseConnectFailure(t *testing.T) {
	m := New()
	m.open = func(context.Context, conn) (db, error) { return nil, errors.New("connection refused") }
	checks := m.Diagnose(context.Background(), module.Config{"host": "db"})
	if last := checks[len(checks)-1]; last.Name != "connect" || last.State != module.CheckFail {
		t.Errorf("%+v", checks)
	}
}

func TestModuleDeclaresValidWidgets(t *testing.T) {
	ids := map[string]bool{}
	for _, w := range New().Widgets() {
		if ids[w.ID] || !strings.HasPrefix(w.ID, "postgres.") {
			t.Errorf("bad or duplicate widget id %q", w.ID)
		}
		ids[w.ID] = true
	}
}
