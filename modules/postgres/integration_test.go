//go:build integration

// Integration tests against real PostgreSQL servers, in throwaway containers
// this test starts and removes itself. Run with:
//
//	go test -tags integration -count=1 -timeout 15m ./modules/postgres
//
// STACKTOP_PG_IMAGES overrides the versions (comma separated image names).
// Fakes only show what the code expects; these show what the servers do.
package postgres

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
	"github.com/jackc/pgx/v5"
)

func images() []string {
	if v := os.Getenv("STACKTOP_PG_IMAGES"); v != "" {
		return strings.Split(v, ",")
	}
	return []string{"postgres:13-alpine", "postgres:15-alpine", "postgres:17-alpine", "postgres:18.4-alpine3.24"}
}

// server starts a container and returns host:port once it accepts logins.
func server(t *testing.T, image string) (host, port string) {
	t.Helper()
	name := fmt.Sprintf("stacktop-it-%d", time.Now().UnixNano())
	out, err := exec.Command("docker", "run", "-d", "--rm", "--name", name, "-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD=pw",
		image, "-c", "shared_preload_libraries=pg_stat_statements", "-c", "track_activity_query_size=2048").CombinedOutput()
	if err != nil {
		t.Skipf("cannot start %s: %v: %s", image, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	p, err := exec.Command("docker", "port", name, "5432/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	addr := strings.Fields(strings.TrimSpace(string(p)))[0]
	i := strings.LastIndexByte(addr, ':')
	host, port = addr[:i], addr[i+1:]
	deadline := time.Now().Add(60 * time.Second)
	for {
		c, err := pgx.Connect(context.Background(), dsn(host, port, "postgres", "pw", "postgres"))
		if err == nil {
			// the entrypoint restarts the server once after initdb: make sure this is the final one
			time.Sleep(500 * time.Millisecond)
			_ = c.Close(context.Background())
			if c, err = pgx.Connect(context.Background(), dsn(host, port, "postgres", "pw", "postgres")); err == nil {
				_ = c.Close(context.Background())
				return host, port
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not come up: %v", image, err)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func dsn(host, port, user, pw, db string) string {
	return fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable", host, port, user, pw, db)
}

func exec1(t *testing.T, c *pgx.Conn, sql string) {
	t.Helper()
	if _, err := c.Exec(context.Background(), sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// load builds a small, busy database: data, an extension, a lock wait, a
// session idle in a transaction and a statement that runs for a while.
func load(t *testing.T, host, port string) {
	t.Helper()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn(host, port, "postgres", "pw", "postgres"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(ctx) })
	exec1(t, admin, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements")
	exec1(t, admin, "CREATE DATABASE plain")
	exec1(t, admin, "CREATE ROLE limited LOGIN PASSWORD 'pw'")
	exec1(t, admin, "CREATE TABLE orders AS SELECT g AS id, md5(g::text) AS token, g % 50 AS customer FROM generate_series(1, 50000) g")
	exec1(t, admin, "ALTER TABLE orders ADD PRIMARY KEY (id)")
	exec1(t, admin, "DELETE FROM orders WHERE id % 3 = 0") // dead rows for the tables widget
	exec1(t, admin, "GRANT SELECT ON orders TO limited")
	for i := 0; i < 20; i++ {
		exec1(t, admin, fmt.Sprintf("SELECT count(*) FROM orders WHERE customer = %d AND token <> 'x@y.lt'", i))
	}

	holder, err := pgx.Connect(ctx, dsn(host, port, "postgres", "pw", "postgres"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Close(ctx) })
	exec1(t, holder, "BEGIN")
	exec1(t, holder, "UPDATE orders SET customer = 1 WHERE id = 1") // idle in transaction, holds the row
	waiter, err := pgx.Connect(ctx, dsn(host, port, "postgres", "pw", "postgres"))
	if err != nil {
		t.Fatal(err)
	}
	slow, err := pgx.Connect(ctx, dsn(host, port, "postgres", "pw", "postgres"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = waiter.Close(context.Background()); _ = slow.Close(context.Background()) })
	go func() { _, _ = waiter.Exec(ctx, "UPDATE orders SET customer = 2 WHERE id = 1") }() // waits for the holder
	go func() { _, _ = slow.Exec(ctx, "SELECT pg_sleep(40), 'secret@mail.lt'") }()
}

func runModule(t *testing.T, cfg module.Config) *recorder {
	t.Helper()
	svc := services.New(services.Options{})
	t.Cleanup(func() { _ = svc.Close() })
	rec := newRecorder()
	m := New()
	cfg["interval"] = "500ms"
	var ids []string
	for _, w := range m.Widgets() {
		ids = append(ids, w.ID)
	}
	if err := m.Start(context.Background(), module.Runtime{Config: cfg, Widgets: ids, Emit: rec, Services: svc, Log: module.NopLogger{}}); err != nil {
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

// problems lists widgets that say they could not read their data.
func problems(rec *recorder) []string {
	var out []string
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for id, l := range rec.emits {
		if s := text(l[len(l)-1]); strings.Contains(s, "cannot read") {
			out = append(out, id+": "+strings.TrimSpace(s))
		}
	}
	return out
}

func TestRealServers(t *testing.T) {
	for _, image := range images() {
		t.Run(image, func(t *testing.T) {
			t.Parallel()
			host, port := server(t, image)
			load(t, host, port)

			t.Run("superuser", func(t *testing.T) {
				rec := runModule(t, module.Config{"host": host, "port": port, "user": "postgres", "password": "pw", "sslmode": "disable"})
				waitFor(t, "lock wait", func() bool {
					d := rec.last(idLocks)
					return d != nil && strings.Contains(text(d), "UPDATE orders")
				})
				waitFor(t, "every widget", func() bool {
					for _, id := range []string{idStats, idQueries, idDatabases, idLocks, idStatements, idTables, idRepl, idTPS, idConns, idFlow} {
						if rec.last(id) == nil {
							return false
						}
					}
					return true
				})
				if p := problems(rec); len(p) > 0 {
					t.Errorf("widgets that cannot read their data:\n%s", strings.Join(p, "\n"))
				}
				q := text(rec.last(idQueries))
				if !strings.Contains(q, "pg_sleep") || strings.Contains(q, "secret@mail.lt") {
					t.Errorf("running queries should show the slow statement without its literal:\n%s", q)
				}
				if !strings.Contains(q, "idle in tx") {
					t.Errorf("the idle-in-transaction session is missing:\n%s", q)
				}
				if s := text(rec.last(idStatements)); !strings.Contains(s, "orders") {
					t.Errorf("top statements:\n%s", s)
				}
				if s := text(rec.last(idTables)); !strings.Contains(s, "orders") {
					t.Errorf("tables:\n%s", s)
				}
				if s := text(rec.last(idStats)); !strings.Contains(s, "idle in transaction") || !strings.Contains(s, "PostgreSQL") {
					t.Errorf("stats:\n%s", s)
				}
				if s := text(rec.last(idRepl)); !strings.Contains(s, "primary") {
					t.Errorf("replication:\n%s", s)
				}
			})

			t.Run("limited role", func(t *testing.T) {
				rec := runModule(t, module.Config{"host": host, "port": port, "user": "limited", "password": "pw", "dbname": "postgres", "sslmode": "disable"})
				waitFor(t, "stats", func() bool {
					return rec.last(idStats) != nil && rec.last(idDatabases) != nil && rec.last(idQueries) != nil
				})
				time.Sleep(time.Second)
				if s := text(rec.last(idStats)); !strings.Contains(s, "pg_monitor") {
					t.Errorf("a role without pg_monitor should be told to get it:\n%s", s)
				}
				if s := text(rec.last(idStats)); strings.Contains(s, "connections: 1 of") {
					t.Errorf("a limited role should still count the other roles' sessions:\n%s", s)
				}
				if q := text(rec.last(idQueries)); !strings.Contains(q, "hidden") {
					t.Errorf("hidden statements should be reported as hidden:\n%s", q)
				}
				if q := text(rec.last(idQueries)); strings.Contains(q, "pg_sleep") {
					t.Errorf("a limited role must not see other roles' statements:\n%s", q)
				}
				for _, p := range problems(rec) {
					t.Errorf("limited role: %s", p)
				}
			})

			t.Run("no extension", func(t *testing.T) {
				rec := runModule(t, module.Config{"host": host, "port": port, "user": "postgres", "password": "pw", "dbname": "plain", "sslmode": "disable"})
				waitFor(t, "statements and tables", func() bool { return rec.last(idStatements) != nil && rec.last(idTables) != nil })
				if s := text(rec.last(idStatements)); !strings.Contains(s, "CREATE EXTENSION") {
					t.Errorf("a database without the extension should say how to get it:\n%s", s)
				}
				if s := text(rec.last(idTables)); !strings.Contains(s, "no user tables") {
					t.Errorf("tables of an empty database:\n%s", s)
				}
			})

			t.Run("diagnose", func(t *testing.T) {
				for _, user := range []string{"postgres", "limited"} {
					checks := New().Diagnose(context.Background(), module.Config{"host": host, "port": port, "user": user, "password": "pw", "dbname": "postgres", "sslmode": "disable"})
					for _, c := range checks {
						if c.State == module.CheckFail {
							t.Errorf("%s: %s: %s", user, c.Name, c.Detail)
						}
					}
					if len(checks) < 10 {
						t.Errorf("%s: only %d checks", user, len(checks))
					}
				}
			})

			t.Run("wrong password", func(t *testing.T) {
				checks := New().Diagnose(context.Background(), module.Config{"host": host, "port": port, "user": "postgres", "password": "nope", "sslmode": "disable"})
				last := checks[len(checks)-1]
				if last.State != module.CheckFail || !strings.Contains(last.Detail, "CREATE ROLE stacktop") {
					t.Errorf("%+v", last)
				}
			})
		})
	}
}
