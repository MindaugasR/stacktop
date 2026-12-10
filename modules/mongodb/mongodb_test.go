package mongodb

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

type fakeDB struct {
	info    info
	st      status
	ops     []op
	own     bool
	opsErr  error
	dbs     []database
	colls   []collection
	prof    []profileEntry
	level   int
	profErr error
	repl    replication
	replErr error
}

func (f *fakeDB) Info(context.Context) (info, error)     { return f.info, nil }
func (f *fakeDB) Status(context.Context) (status, error) { return f.st, nil }
func (f *fakeDB) Ops(context.Context) ([]op, bool, error) {
	return f.ops, f.own, f.opsErr
}
func (f *fakeDB) Databases(context.Context) ([]database, error) { return f.dbs, nil }
func (f *fakeDB) Collections(context.Context, string, int) ([]collection, error) {
	return f.colls, nil
}
func (f *fakeDB) Profile(context.Context, string, int) ([]profileEntry, int, error) {
	return f.prof, f.level, f.profErr
}
func (f *fakeDB) Replication(context.Context) (replication, error) { return f.repl, f.replErr }
func (f *fakeDB) Close() error                                     { return nil }

func newFake() *fakeDB {
	return &fakeDB{
		info: info{Version: "7.0.5", Role: "standalone"},
		st: status{Uptime: 93720, ConnCurrent: 12, ConnAvl: 800, CacheUsed: 1 << 30, CacheMax: 4 << 30, ResidentMB: 900,
			Ops: map[string]float64{"query": 100, "insert": 10}},
		dbs: []database{{Name: "admin", Size: 1000}, {Name: "shop", Size: 5 << 20}, {Name: "local", Size: 10}},
	}
}

func start(t *testing.T, f *fakeDB, cfg module.Config, widgets ...string) *recorder {
	t.Helper()
	svc := services.New(services.Options{})
	t.Cleanup(func() { _ = svc.Close() })
	rec := newRecorder()
	m := New()
	m.open = func(context.Context, conn) (db, error) { return f, nil }
	if cfg == nil {
		cfg = module.Config{}
	}
	cfg["interval"] = "500ms"
	if err := m.Start(context.Background(), module.Runtime{Config: cfg, Widgets: widgets, Emit: rec, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop() })
	return rec
}

func text(d module.WidgetData) string {
	var b strings.Builder
	switch v := d.(type) {
	case module.TableData:
		for _, r := range v.Rows {
			for _, c := range r {
				b.WriteString(c.Text + " | ")
			}
			b.WriteString("\n")
		}
	case module.StatData:
		for _, i := range v.Items {
			b.WriteString(i.Key + ": " + i.Value + "\n")
		}
	}
	return b.String()
}

func TestStatsShowTheBasics(t *testing.T) {
	rec := start(t, newFake(), nil, idStats)
	waitFor(t, "stats", func() bool { return rec.last(idStats) != nil })
	got := text(rec.last(idStats))
	for _, want := range []string{"MongoDB 7.0.5 (standalone)", "1d 2h 2m", "12 open, 800 available", "25%"} {
		if !strings.Contains(got, want) {
			t.Errorf("stats lack %q:\n%s", want, got)
		}
	}
}

func TestShapeKeepsStructureNotValues(t *testing.T) {
	cmd := bson.D{{Key: "find", Value: "users"}, {Key: "filter", Value: bson.D{{Key: "email", Value: "a@b.lt"}, {Key: "age", Value: bson.D{{Key: "$gt", Value: 30}}},
		{Key: "tag", Value: bson.D{{Key: "$in", Value: bson.A{"x", "y"}}}}}}, {Key: "limit", Value: 5}, {Key: "lsid", Value: bson.D{{Key: "id", Value: "u"}}}, {Key: "$db", Value: "shop"}}
	got := shape(cmd, false)
	want := "{find: users, filter: {email: ?, age: {$gt: ?}, tag: {$in: [?]}}, limit: ?}"
	if got != want {
		t.Errorf("shape = %s\nwant    %s", got, want)
	}
	if lit := shape(cmd, true); !strings.Contains(lit, "a@b.lt") || !strings.Contains(lit, "$gt: 30") {
		t.Errorf("with literals: %s", lit)
	}
	// the name that follows a nested key is data, not a collection
	if got := shape(bson.D{{Key: "update", Value: "c"}, {Key: "q", Value: bson.D{{Key: "secret", Value: "tok"}}}}, false); strings.Contains(got, "tok") {
		t.Errorf("leaked: %s", got)
	}
	pipe := bson.D{{Key: "aggregate", Value: "orders"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$match", Value: bson.D{{Key: "who", Value: "me"}}}}}}}
	if got := shape(pipe, false); strings.Contains(got, "me}") || !strings.Contains(got, "$match: {who: ?}") {
		t.Errorf("pipeline: %s", got)
	}
}

func TestOperationsHideHeartbeatsAndOwnSession(t *testing.T) {
	f := newFake()
	f.ops = []op{
		{ID: "1", Type: "query", NS: "shop.orders", Secs: 40, Plan: "COLLSCAN", Command: bson.D{{Key: "find", Value: "orders"}, {Key: "filter", Value: bson.D{{Key: "x", Value: "secret"}}}}},
		{ID: "2", Type: "command", NS: "admin.$cmd", Secs: 5, Command: bson.D{{Key: "hello", Value: 1}, {Key: "maxAwaitTimeMS", Value: 10000}}},
		{ID: "3", Type: "command", NS: "admin", App: "stacktop", Secs: 0.1},
		{ID: "4", Type: "none", Desc: "WTJournalFlusher", Secs: 9},
	}
	rec := start(t, f, nil, idStats, idOps)
	waitFor(t, "ops", func() bool { return rec.last(idOps) != nil })
	td := rec.last(idOps).(module.TableData)
	if len(td.Rows) != 1 {
		t.Fatalf("rows = %d: %s", len(td.Rows), text(td))
	}
	if strings.Contains(text(td), "secret") || td.Rows[0][5].Severity != module.SevError {
		t.Errorf("row: %s severity %v", text(td), td.Rows[0][5].Severity)
	}
}

func TestOperationsWithoutInprogSayWhatToGrant(t *testing.T) {
	f := newFake()
	f.own = true
	rec := start(t, f, nil, idStats, idOps)
	waitFor(t, "ops", func() bool { return rec.last(idOps) != nil })
	if got := text(rec.last(idOps)); !strings.Contains(got, "clusterMonitor") {
		t.Errorf("%s", got)
	}
}

func TestSlowOperationsExplainTheProfiler(t *testing.T) {
	f := newFake()
	rec := start(t, f, nil, idStats, idSlow)
	waitFor(t, "slow", func() bool { return rec.last(idSlow) != nil })
	if got := text(rec.last(idSlow)); !strings.Contains(got, "profiling is off for shop") || !strings.Contains(got, "setProfilingLevel") {
		t.Errorf("%s", got)
	}
	f2 := newFake()
	f2.level = 1
	f2.prof = []profileEntry{{Time: time.Now(), Op: "query", NS: "shop.orders", Millis: 2500, Plan: "COLLSCAN", Examined: 50000, Returned: 2,
		Command: bson.D{{Key: "find", Value: "orders"}, {Key: "filter", Value: bson.D{{Key: "e", Value: "a@b.lt"}}}}}}
	rec = start(t, f2, nil, idStats, idSlow)
	waitFor(t, "slow", func() bool { return rec.last(idSlow) != nil })
	td := rec.last(idSlow).(module.TableData)
	if strings.Contains(text(td), "a@b.lt") || td.Rows[0][4].Severity != module.SevWarn || td.Rows[0][5].Severity != module.SevWarn {
		t.Errorf("%s", text(td))
	}
}

func TestTargetIsConfiguredOrBiggestUserDatabase(t *testing.T) {
	dbs := newFake().dbs
	if got := pickTarget("", dbs); got != "shop" {
		t.Errorf("auto = %q", got)
	}
	if got := pickTarget("other", dbs); got != "other" {
		t.Errorf("configured = %q", got)
	}
	if got := pickTarget("", []database{{Name: "admin", Size: 1}, {Name: "local", Size: 1}}); got != "" {
		t.Errorf("only system databases = %q", got)
	}
}

func TestReplicationStates(t *testing.T) {
	got := text(replicationStat(info{Role: "standalone"}, replication{}, ErrNotReplica))
	if !strings.Contains(got, "standalone") {
		t.Errorf("%s", got)
	}
	r := replication{Set: "rs0", OplogSecs: 600, Members: []replMember{
		{Name: "a:27017", State: "PRIMARY", Health: 1, Self: true}, {Name: "b:27017", State: "SECONDARY", Health: 1, LagSecs: 90}, {Name: "c:27017", State: "(not reachable/healthy)", Health: 0}}}
	s := replicationStat(info{}, r, nil)
	if s.Items[2].Severity != module.SevWarn || s.Items[3].Severity != module.SevError || s.Items[4].Severity != module.SevWarn {
		t.Errorf("%+v", s.Items)
	}
}

func TestBuildConnKeepsPasswordOutOfDisplay(t *testing.T) {
	c := buildConn("db.local", "", "mon", "p@ss/w:rd", "admin", true)
	if strings.Contains(c.Display, "p%40ss") || strings.Contains(c.Display, "w%3Ard") || !strings.Contains(c.URI, "p%40ss%2Fw%3Ard") {
		t.Errorf("%+v", c)
	}
	if !strings.Contains(c.URI, "db.local:27017") || !strings.Contains(c.URI, "tls=true") || !c.Direct {
		t.Errorf("%+v", c)
	}
	if got := hide("mongodb+srv://u:secret@cluster0.x.net/db"); strings.Contains(got, "secret") {
		t.Errorf("hide = %q", got)
	}
}

func TestDescribe(t *testing.T) {
	c := conn{Display: "mongodb://127.0.0.1:27017/"}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{mongo.CommandError{Code: 18, Message: "Authentication failed."}, "createUser"},
		{errors.New("dial tcp 127.0.0.1:27017: connect: connection refused"), "connection refused"},
		{errors.New("server selection error: server selection timeout"), "timeout"},
	} {
		if got := describe(c, tc.err); !strings.Contains(got, tc.want) {
			t.Errorf("%v -> %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestOldServerIsRefused(t *testing.T) {
	f := newFake()
	f.info.Version = "3.6.23"
	rec := start(t, f, nil, idStats)
	waitFor(t, "status", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.statuses) > 0
	})
	if got := rec.statuses[0].Message; !strings.Contains(got, "older than the 4.x") {
		t.Errorf("status = %q", got)
	}
}

func TestDiagnoseReportsEachProbe(t *testing.T) {
	f := newFake()
	f.replErr = ErrNotReplica
	m := New()
	m.open = func(context.Context, conn) (db, error) { return f, nil }
	checks := m.Diagnose(context.Background(), module.Config{"host": "db"})
	by := map[string]module.Check{}
	for _, c := range checks {
		by[c.Name] = c
	}
	if by["connect"].State != module.CheckPass || by["version"].Detail != "7.0.5" || by["replication"].State != module.CheckInfo {
		t.Errorf("%+v", checks)
	}
	if !strings.Contains(by["database"].Detail, "shop") {
		t.Errorf("%+v", by["database"])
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

func TestMessagesKeepTheColumnLayout(t *testing.T) {
	for _, td := range []module.TableData{note(opCols, 7, "x", module.SevNone), note(slowCols, 7, "x", module.SevNone), note(collCols, 0, "x", module.SevNone)} {
		if len(td.Rows[0]) != len(td.Columns) {
			t.Errorf("a message row must have every column: %+v", td)
		}
	}
}
