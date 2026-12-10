package laravel

import (
	"context"
	"errors"

	gosql "github.com/go-sql-driver/mysql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type fakeDB struct {
	tables  map[string]bool
	queues  []queueInfo
	failed  []failedJob
	total   int64
	entries map[string][]teleEntry
	closed  bool
	ran     []string
	sess    sessionStats
	batches []batch
	err     error // returned by the table reads
}

func (f *fakeDB) HasTable(_ context.Context, n string) (bool, error) { return f.tables[n], nil }
func (f *fakeDB) JobQueues(context.Context, string, time.Time) ([]queueInfo, error) {
	return f.queues, nil
}
func (f *fakeDB) FailedJobs(context.Context, string, int) (int64, []failedJob, error) {
	return f.total, f.failed, f.err
}
func (f *fakeDB) Telescope(_ context.Context, _, typ string, _ int) ([]teleEntry, error) {
	return f.entries[typ], nil
}
func (f *fakeDB) Migrations(context.Context, string) ([]migRow, error) {
	var out []migRow
	for i, n := range f.ran {
		out = append(out, migRow{Name: n, Batch: int64(len(f.ran) - i)})
	}
	return out, f.err
}
func (f *fakeDB) Sessions(context.Context, string, int64) (sessionStats, error) {
	return f.sess, f.err
}
func (f *fakeDB) Batches(context.Context, string, int) ([]batch, error) { return f.batches, f.err }
func (f *fakeDB) Close() error                                          { f.closed = true; return nil }

func TestDBDSN(t *testing.T) {
	env := parseEnv("DB_CONNECTION=mysql\nDB_HOST=db\nDB_PORT=3307\nDB_DATABASE=shop\nDB_USERNAME=app\nDB_PASSWORD=s3cret\n")
	none := func(string) string { return "" }
	dsn, shown, err := dbDSN(env, none)
	if err != nil || !strings.Contains(dsn, "app:s3cret@tcp(db:3307)/shop") || shown != "db:3307/shop" || strings.Contains(shown, "s3cret") {
		t.Fatalf("%q %q %v", dsn, shown, err)
	}
	if _, _, err := dbDSN(parseEnv("DB_CONNECTION=pgsql\nDB_DATABASE=x"), none); err == nil || !strings.Contains(err.Error(), "pgsql") {
		t.Errorf("pgsql should be refused, got %v", err)
	}
	if _, _, err := dbDSN(parseEnv("DB_CONNECTION=mysql"), none); err == nil {
		t.Error("no database name should be refused")
	}
	if _, _, err := dbDSN(env, func(k string) string {
		if k == "db_host" {
			return "other"
		}
		return ""
	}); err != nil {
		t.Error(err)
	}
	if _, err := ident("jobs; DROP TABLE x"); err == nil {
		t.Error("table names must be plain identifiers")
	}
}

func TestTelescopeTables(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	req := requestsTable([]teleEntry{
		{Created: "2026-12-10 11:59:58", Content: map[string]any{"method": "GET", "uri": "/api/games", "response_status": 200.0, "duration": 35.0}},
		{Created: "2026-12-10 11:59:50", Content: map[string]any{"method": "POST", "uri": "/api/bet", "response_status": 500.0, "duration": 1800.0}},
	}, loc, now)
	if len(req.Rows) != 2 || req.Rows[0][0].Text != "11:59:58" || req.Rows[1][3].Severity != module.SevError || req.Rows[1][4].Severity != module.SevWarn {
		t.Errorf("%+v", req.Rows)
	}
	q := queriesTable([]teleEntry{
		{Content: map[string]any{"hash": "a", "sql": "select * from games", "time": "10.00"}},
		{Content: map[string]any{"hash": "b", "sql": "select * from bets\nwhere id = 5", "time": "1500.50"}},
		{Content: map[string]any{"hash": "a", "sql": "select * from games", "time": "20.00"}},
	}, 5)
	if len(q.Rows) != 2 || q.Rows[0][3].Text != "select * from bets where id = 5" || q.Rows[1][1].Text != "2" || q.Rows[1][0].Text != "30" || q.Rows[0][2].Severity != module.SevWarn {
		t.Errorf("%+v", q.Rows)
	}
	j := jobsTable([]teleEntry{{Created: "2026-12-10 11:00:00", Content: map[string]any{"status": "failed", "queue": "mail", "name": `App\Jobs\SendReceipt`}}}, loc, now)
	if j.Rows[0][1].Severity != module.SevError || j.Rows[0][3].Text != "SendReceipt" {
		t.Errorf("%+v", j.Rows)
	}
	m := mailTable([]teleEntry{{Content: map[string]any{"to": map[string]any{"a@x.test": "A"}, "subject": "Hi", "mailable": `App\Mail\Welcome`}}}, loc, now)
	if m.Rows[0][1].Text != "a@x.test" || m.Rows[0][3].Text != "Welcome" {
		t.Errorf("%+v", m.Rows)
	}
	if clock("2026-12-01 08:00:00", loc, now) != "12-01 08:00" {
		t.Error("old rows should show the date")
	}
	if f := failedTable(nil, loc, now); len(f.Rows) != 1 {
		t.Errorf("%+v", f.Rows)
	}
}

func TestDatabaseQueueAndTelescopeEndToEnd(t *testing.T) {
	fake := &fakeDB{
		tables: map[string]bool{"telescope_entries": true},
		queues: []queueInfo{{Name: "default", Ready: 4, Delayed: 1, Reserved: 2}},
		total:  3,
		failed: []failedJob{{ID: "9", Queue: "mail", Job: `App\Jobs\Receipt`, Exception: "Swift_TransportException: refused", FailedAt: "2026-12-10 11:00:00"}},
		entries: map[string][]teleEntry{
			"request": {{Created: "2026-12-10 11:59:00", Content: map[string]any{"method": "GET", "uri": "/", "response_status": 200.0, "duration": 12.0}}},
		},
	}
	old := openDB
	var gotDSN string
	openDB = func(dsn string) (appDB, error) { gotDSN = dsn; return fake, nil }
	defer func() { openDB = old }()

	dir := fakeProject(t, "APP_NAME=Shop\nAPP_ENV=local\nQUEUE_CONNECTION=database\nDB_CONNECTION=mysql\nDB_HOST=db\nDB_DATABASE=shop\nDB_USERNAME=app\nDB_PASSWORD=topsecret\n")
	svc := services.New(services.Options{Clock: &services.FakeClock{T: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}})
	defer svc.Close()
	r := newRec()
	m := New()
	err := m.Start(context.Background(), module.Runtime{
		Config:  module.Config{"path": dir, "interval": "1s", "db_interval": "1s"},
		Widgets: []string{idApp, idQueues, idQueue, idFailed, idRequests, idQueries, idJobs},
		Emit:    r, Services: svc, Log: module.NopLogger{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	eventually(t, "requests", func() bool { _, n := r.get(idRequests); return n > 0 })
	eventually(t, "failed", func() bool { _, n := r.get(idFailed); return n > 0 })
	eventually(t, "queues", func() bool { _, n := r.get(idQueues); return n > 0 })

	if !strings.Contains(gotDSN, "app:topsecret@tcp(db:3306)/shop") {
		t.Errorf("dsn %q", gotDSN)
	}
	q, _ := r.get(idQueues)
	if rows := q.(module.TableData).Rows; len(rows) != 1 || rows[0][0].Text != "default" || rows[0][1].Text != "4" {
		t.Errorf("%+v", rows)
	}
	if f, _ := r.get(idFailed); f.(module.TableData).Rows[0][2].Text != "Receipt" {
		t.Errorf("%+v", f)
	}
	if rq, _ := r.get(idRequests); rq.(module.TableData).Rows[0][2].Text != "/" {
		t.Errorf("%+v", rq)
	}
	// jobs has no entries yet but the table is still drawn
	if j, _ := r.get(idJobs); len(j.(module.TableData).Rows) != 0 {
		t.Errorf("%+v", j)
	}
	eventually(t, "failed count in app", func() bool {
		d, _ := r.get(idApp)
		sd, ok := d.(module.StatData)
		if !ok {
			return false
		}
		for _, it := range sd.Items {
			if it.Key == "failed jobs" && it.Value == "3" && it.Severity == module.SevWarn {
				return true
			}
		}
		return false
	})
}

func TestTelescopeMissingAndDBDown(t *testing.T) {
	old := openDB
	defer func() { openDB = old }()
	openDB = func(string) (appDB, error) { return &fakeDB{tables: map[string]bool{}}, nil }
	dir := fakeProject(t, "APP_NAME=Shop\nQUEUE_CONNECTION=sync\nDB_CONNECTION=mysql\nDB_DATABASE=shop\n")
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	if err := m.Start(context.Background(), module.Runtime{Config: module.Config{"path": dir, "interval": "1s"}, Widgets: []string{idRequests},
		Emit: r, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "hint", func() bool { _, n := r.get(idRequests); return n > 0 })
	rq, _ := r.get(idRequests)
	if !strings.Contains(rq.(module.TableData).Rows[0][0].Text, "not installed") {
		t.Errorf("%+v", rq)
	}
	m.Stop()

	openDB = func(string) (appDB, error) { return nil, errors.New("dial tcp: refused") }
	r = newRec()
	m = New()
	if err := m.Start(context.Background(), module.Runtime{Config: module.Config{"path": dir, "interval": "1s"}, Widgets: []string{idFailed},
		Emit: r, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	eventually(t, "down hint", func() bool { _, n := r.get(idFailed); return n > 0 })
	f, _ := r.get(idFailed)
	if !strings.Contains(f.(module.TableData).Rows[0][0].Text, "refused") {
		t.Errorf("%+v", f)
	}
}

func TestPendingMigrations(t *testing.T) {
	dir := fakeProject(t, "")
	mk := filepath.Join(dir, "database", "migrations")
	_ = os.MkdirAll(mk, 0o755)
	for _, n := range []string{"2024_01_01_000000_create_users_table.php", "2024_02_01_000000_create_bets_table.php", "2024_03_01_000000_add_index.php"} {
		_ = os.WriteFile(filepath.Join(mk, n), []byte("<?php"), 0o644)
	}
	got := pendingMigrations(dir, []string{"2024_01_01_000000_create_users_table", "2024_02_01_000000_create_bets_table"})
	if len(got) != 1 || got[0] != "2024_03_01_000000_add_index" {
		t.Errorf("%v", got)
	}
}

func TestBatchesTable(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tb := batchesTable([]batch{
		{Name: "import", Total: 100, Pending: 40, Created: now.Add(-5 * time.Minute).Unix()},
		{Name: "export", Total: 10, Pending: 0, Failed: 2, Finished: true, Created: now.Add(-3 * time.Hour).Unix()},
		{Name: "old", Total: 5, Pending: 3, Cancelled: true, Created: now.Add(-48 * time.Hour).Unix()},
	}, now)
	r := tb.Rows
	if r[0][1].Text != "60/100 60%" || r[0][3].Text != "running" || r[0][4].Text != "5m" ||
		r[1][3].Severity != module.SevError || r[1][2].Severity != module.SevError || r[2][3].Text != "cancelled" {
		t.Errorf("%+v", r)
	}
}

func TestMigrationsAndSessionsEndToEnd(t *testing.T) {
	fake := &fakeDB{tables: map[string]bool{}, ran: []string{"a"}, sess: sessionStats{Total: 90, Active: 12, Users: 7},
		batches: []batch{{Name: "import", Total: 2, Pending: 1}}}
	old := openDB
	openDB = func(string) (appDB, error) { return fake, nil }
	defer func() { openDB = old }()
	dir := fakeProject(t, "APP_NAME=Shop\nSESSION_DRIVER=database\nDB_CONNECTION=mysql\nDB_DATABASE=shop\n")
	mk := filepath.Join(dir, "database", "migrations")
	_ = os.MkdirAll(mk, 0o755)
	for _, n := range []string{"a.php", "b.php"} {
		_ = os.WriteFile(filepath.Join(mk, n), []byte("<?php"), 0o644)
	}
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	if err := m.Start(context.Background(), module.Runtime{Config: module.Config{"path": dir, "interval": "1s", "db_interval": "1s"},
		Widgets: []string{idApp, idMigr, idSessions, idBatches}, Emit: r, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	eventually(t, "sessions", func() bool { _, n := r.get(idSessions); return n > 0 })
	eventually(t, "migrations", func() bool { _, n := r.get(idMigr); return n > 0 })
	eventually(t, "batches", func() bool { _, n := r.get(idBatches); return n > 0 })
	s, _ := r.get(idSessions)
	kv := s.(module.StatData).Items
	if kv[0].Value != "12" || kv[1].Value != "7" || kv[2].Value != "5" || kv[3].Value != "90" {
		t.Errorf("%+v", kv)
	}
	mg, _ := r.get(idMigr)
	if rows := mg.(module.TableData).Rows; len(rows) != 2 || rows[0][0].Text != "b" || rows[0][1].Severity != module.SevWarn || rows[1][0].Text != "a" || rows[1][1].Text != "ran" {
		t.Errorf("%+v", rows)
	}
	eventually(t, "pending in app", func() bool {
		d, _ := r.get(idApp)
		sd, ok := d.(module.StatData)
		if !ok {
			return false
		}
		for _, it := range sd.Items {
			if it.Key == "migrations" && it.Value == "1 pending" && it.Severity == module.SevWarn {
				return true
			}
		}
		return false
	})
}

func TestMissingTablesAreExplainedNotReportedAsErrors(t *testing.T) {
	fake := &fakeDB{tables: map[string]bool{}, err: &gosql.MySQLError{Number: 1146, Message: "Table 'shop.x' doesn't exist"}}
	if !noTable(fake.err) || noTable(errors.New("boom")) {
		t.Fatal("noTable")
	}
	old := openDB
	openDB = func(string) (appDB, error) { return fake, nil }
	defer func() { openDB = old }()
	dir := fakeProject(t, "APP_NAME=Shop\nSESSION_DRIVER=database\nDB_CONNECTION=mysql\nDB_DATABASE=shop\n")
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	if err := m.Start(context.Background(), module.Runtime{Config: module.Config{"path": dir, "interval": "1s", "db_interval": "1s"},
		Widgets: []string{idFailed, idBatches, idMigr, idSessions}, Emit: r, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	for _, id := range []string{idFailed, idBatches, idMigr, idSessions} {
		eventually(t, id, func() bool { _, n := r.get(id); return n > 0 })
		d, _ := r.get(id)
		var txt string
		switch v := d.(type) {
		case module.TableData:
			txt = v.Rows[0][0].Text
		case module.StatData:
			txt = v.Items[0].Value
		}
		if strings.Contains(txt, "1146") || strings.Contains(txt, "doesn't exist") || txt == "" {
			t.Errorf("%s shows a raw database error: %q", id, txt)
		}
	}
}

func TestFileSessions(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for n, age := range map[string]time.Duration{"a": time.Minute, "b": 2 * time.Minute, "c": time.Hour} {
		p := filepath.Join(dir, n)
		_ = os.WriteFile(p, []byte("x"), 0o600)
		_ = os.Chtimes(p, now.Add(-age), now.Add(-age))
	}
	_ = os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*"), 0o600)
	active, total, ok := fileSessions(dir, now.Add(-5*time.Minute))
	if !ok || active != 2 || total != 3 {
		t.Errorf("%d %d %v", active, total, ok)
	}
	if _, _, ok := fileSessions(filepath.Join(dir, "none"), now); ok {
		t.Error("a missing directory is not a session store")
	}
}

func TestMigrationsTable(t *testing.T) {
	ran := []migRow{{"2024_03_01_000000_add_index", 3}, {"2024_02_01_000000_create_bets_table", 2}, {"2024_01_01_000000_create_users_table", 1}}
	tb := migrationsTable([]string{"2024_04_01_000000_new_thing"}, ran, 3)
	r := tb.Rows
	if len(tb.Columns) != 4 || len(r) != 4 || r[0][1].Text != "pending" || r[0][1].Severity != module.SevWarn || r[0][3].Text != "2024-04-01" ||
		r[1][1].Text != "ran" || r[1][2].Text != "3" || r[2][2].Text != "2" || r[3][0].Text != "… and 1 older" {
		t.Errorf("%+v", r)
	}
	if migrationDate("not_a_date") != "" || migrationDate("2024_05_06_x") != "2024-05-06" {
		t.Error("migrationDate")
	}
	if tb := migrationsTable(nil, nil, 5); tb.Rows[0][0].Text != "no migrations" {
		t.Errorf("%+v", tb.Rows)
	}
}
