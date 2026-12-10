//go:build integration

// Integration tests against real MySQL servers, in throwaway containers this
// test starts and removes itself. Run with:
//
//	go test -tags integration -count=1 -timeout 15m ./modules/mysql
//
// STACKTOP_MYSQL_IMAGES overrides the versions (comma separated image names).
// Fakes only show what the code expects; these show what the servers do.
package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func images() []string {
	if v := os.Getenv("STACKTOP_MYSQL_IMAGES"); v != "" {
		return strings.Split(v, ",")
	}
	return []string{"mysql:8.4", "percona/percona-server:8.0"}
}

func dsnFor(host, user, pw, db string) string {
	return fmt.Sprintf("%s:%s@tcp(%s)/%s?timeout=3s&multiStatements=false", user, pw, host, db)
}

// server starts a container and returns host:port once it accepts logins.
func server(t *testing.T, image string) string {
	t.Helper()
	name := fmt.Sprintf("stacktop-it-%d", time.Now().UnixNano())
	out, err := exec.Command("docker", "run", "-d", "--rm", "--name", name, "-p", "127.0.0.1::3306", "-e", "MYSQL_ROOT_PASSWORD=pw",
		image, "--slow_query_log=ON", "--long_query_time=0.5", "--log-output=TABLE").CombinedOutput()
	if err != nil {
		t.Skipf("cannot start %s: %v: %s", image, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	p, err := exec.Command("docker", "port", name, "3306/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	host := strings.Fields(strings.TrimSpace(string(p)))[0]
	deadline := time.Now().Add(120 * time.Second)
	stable := 0
	for {
		d, err := sql.Open("mysql", dsnFor(host, "root", "pw", ""))
		if err == nil {
			err = d.Ping()
			_ = d.Close()
		}
		if err == nil {
			// the entrypoint restarts the server once after initialising: wait for the final one
			if stable++; stable >= 4 {
				return host
			}
		} else {
			stable = 0
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not come up: %v", image, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func openAs(t *testing.T, host, user, pw, db string) *sql.DB {
	t.Helper()
	d, err := sql.Open("mysql", dsnFor(host, user, pw, db))
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func run(t *testing.T, d *sql.DB, q string) {
	t.Helper()
	if _, err := d.Exec(q); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// load builds a small, busy database: data, roles, a lock wait, a slow
// statement and a few statements for the digest.
func load(t *testing.T, host string) {
	t.Helper()
	root := openAs(t, host, "root", "pw", "")
	run(t, root, "CREATE DATABASE shop")
	run(t, root, "CREATE USER 'monitor'@'%' IDENTIFIED BY 'pw'")
	run(t, root, "GRANT PROCESS, REPLICATION CLIENT ON *.* TO 'monitor'@'%'")
	run(t, root, "GRANT SELECT ON performance_schema.* TO 'monitor'@'%'")
	run(t, root, "GRANT SELECT ON mysql.slow_log TO 'monitor'@'%'")
	run(t, root, "GRANT SELECT ON shop.* TO 'monitor'@'%'")
	run(t, root, "CREATE USER 'limited'@'%' IDENTIFIED BY 'pw'")
	run(t, root, "GRANT SELECT ON shop.* TO 'limited'@'%'")
	run(t, root, "CREATE TABLE shop.orders (id INT PRIMARY KEY, token VARCHAR(40), customer INT, KEY(customer))")
	run(t, root, "SET SESSION cte_max_recursion_depth = 50000")
	run(t, root, "INSERT INTO shop.orders WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 30000) SELECT i, MD5(i), i % 50 FROM n")
	for i := 0; i < 20; i++ {
		run(t, root, fmt.Sprintf("SELECT COUNT(*) FROM shop.orders WHERE customer = %d AND token <> 'x@y.lt'", i))
	}
	// a lock wait: one transaction holds a row, another waits for it
	holder, err := root.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Close() })
	if _, err := holder.ExecContext(context.Background(), "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.ExecContext(context.Background(), "UPDATE shop.orders SET customer = 1 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	waiter := openAs(t, host, "root", "pw", "shop")
	go func() { _, _ = waiter.Exec("UPDATE orders SET customer = 2 WHERE id = 1") }()
	slow := openAs(t, host, "root", "pw", "shop")
	go func() { _, _ = slow.Exec("SELECT SLEEP(40), 'secret@mail.lt'") }()
	go func() { _, _ = openAs(t, host, "root", "pw", "shop").Exec("SELECT SLEEP(1), 'slow@log.lt'") }() // lands in the slow log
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
	case module.LogLine:
		b.WriteString(v.Text)
	}
	return b.String()
}

func (r *recorder) all(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, d := range r.emits[id] {
		b.WriteString(text(d) + "\n")
	}
	return b.String()
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// problems lists widgets that say they could not read their data.
func problems(rec *recorder) []string {
	var out []string
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for id, l := range rec.emits {
		if s := text(l[len(l)-1]); strings.Contains(s, "cannot read") || strings.Contains(s, "cannot list") {
			out = append(out, id+": "+strings.TrimSpace(s))
		}
	}
	return out
}

func TestRealServers(t *testing.T) {
	for _, image := range images() {
		t.Run(image, func(t *testing.T) {
			t.Parallel()
			host := server(t, image)
			load(t, host)

			t.Run("monitor role", func(t *testing.T) {
				rec := runModule(t, module.Config{"host": host, "user": "monitor", "password": "pw"})
				waitFor(t, "lock wait and slow query", func() bool {
					return strings.Contains(text(rec.last(idLocks)), "UPDATE") && strings.Contains(text(rec.last(idQueries)), "SLEEP")
				})
				waitFor(t, "every widget", func() bool {
					for _, id := range []string{idStats, idQueries, idDigest, idLocks, idSizes, idRepl, idQPS, idFlow} {
						if rec.last(id) == nil {
							return false
						}
					}
					return true
				})
				time.Sleep(2 * time.Second)
				if p := problems(rec); len(p) > 0 {
					t.Errorf("widgets that cannot read their data:\n%s", strings.Join(p, "\n"))
				}
				if q := rec.all(idQueries); strings.Contains(q, "secret@mail.lt") {
					t.Errorf("a literal leaked into the running queries:\n%s", q)
				}
				if s := text(rec.last(idStats)); !strings.Contains(s, "queries") || !strings.Contains(s, "threads") {
					t.Errorf("stats:\n%s", s)
				}
				if s := text(rec.last(idSizes)); !strings.Contains(s, "orders") {
					t.Errorf("tables:\n%s", s)
				}
				if s := text(rec.last(idDigest)); !strings.Contains(s, "orders") {
					t.Errorf("top statements:\n%s", s)
				}
				waitFor(t, "slow log entry", func() bool { return strings.Contains(rec.all(idSlow), "SLEEP") })
				if s := rec.all(idSlow); strings.Contains(s, "slow@log.lt") {
					t.Errorf("a literal leaked into the slow log:\n%s", s)
				}
				waitFor(t, "history", func() bool { return rec.count(idHistory) > 0 })
				if s := rec.all(idHistory); strings.Contains(s, "x@y.lt") || strings.Contains(s, "secret@mail.lt") {
					t.Errorf("a literal leaked into the history:\n%s", s)
				}
			})

			t.Run("limited user", func(t *testing.T) {
				rec := runModule(t, module.Config{"host": host, "user": "limited", "password": "pw"})
				waitFor(t, "stats and queries", func() bool {
					return rec.last(idStats) != nil && rec.last(idQueries) != nil && rec.last(idDigest) != nil
				})
				time.Sleep(time.Second)
				if st := rec.status(); st.State == module.Warn {
					t.Errorf("a limited user should still get status: %s", st.Message)
				}
				if q := text(rec.last(idQueries)); strings.Contains(q, "SLEEP") {
					t.Errorf("a user without PROCESS must not see other users' statements:\n%s", q)
				}
			})

			t.Run("diagnose", func(t *testing.T) {
				for _, user := range []string{"root", "monitor", "limited"} {
					checks := New().Diagnose(context.Background(), module.Config{"host": host, "user": user, "password": "pw"})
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
				checks := New().Diagnose(context.Background(), module.Config{"host": host, "user": "root", "password": "nope"})
				last := checks[len(checks)-1]
				if last.State != module.CheckFail || !strings.Contains(last.Detail, "CREATE USER 'stacktop'") {
					t.Errorf("%+v", last)
				}
			})
		})
	}
}
