//go:build integration

// Integration tests against real Redis servers, in throwaway containers this
// test starts and removes itself. Run with:
//
//	go test -tags integration -count=1 -timeout 15m ./modules/redis
//
// STACKTOP_REDIS_IMAGES overrides the versions (comma separated image names).
// Fakes only show what the code expects; these show what the servers do.
package redis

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
)

func images() []string {
	if v := os.Getenv("STACKTOP_REDIS_IMAGES"); v != "" {
		return strings.Split(v, ",")
	}
	return []string{"redis:5-bullseye", "redis:7-alpine", "redis:8.10.0-alpine3.23"}
}

// server starts a container (password "pw") and returns host:port once it answers.
func server(t *testing.T, image string) string {
	t.Helper()
	name := fmt.Sprintf("stacktop-it-%d", time.Now().UnixNano())
	out, err := exec.Command("docker", "run", "-d", "--rm", "--name", name, "-p", "127.0.0.1::6379", image,
		"redis-server", "--requirepass", "pw", "--slowlog-log-slower-than", "0", "--notify-keyspace-events", "").CombinedOutput()
	if err != nil {
		t.Skipf("cannot start %s: %v: %s", image, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	p, err := exec.Command("docker", "port", name, "6379/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	addr := strings.Fields(strings.TrimSpace(string(p)))[0]
	deadline := time.Now().Add(30 * time.Second)
	for {
		c, err := open(addr, "", "pw")
		if err == nil {
			c.Close()
			return addr
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not come up: %v", image, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func open(addr, user, pw string) (*conn, error) {
	c, err := dial(context.Background(), addr, false, 3*time.Second)
	if err != nil {
		return nil, err
	}
	if err := c.Auth(user, pw); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func do(t *testing.T, c *conn, args ...string) any {
	t.Helper()
	v, err := c.Do(args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return v
}

func major(image string) int {
	for _, p := range []string{"redis:5", "redis:6"} {
		if strings.HasPrefix(image, p) {
			return int(p[len(p)-1] - '0')
		}
	}
	return 7
}

// load fills the server: keys, a stream with a consumer group, a subscriber, a
// named client, a slow command, an error reply, and (6+) an ACL user.
func load(t *testing.T, image, addr string) {
	t.Helper()
	c, err := open(addr, "", "pw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	for i := 0; i < 200; i++ {
		do(t, c, "SET", fmt.Sprintf("user:%d", i), "secret@mail.lt")
		do(t, c, "GET", fmt.Sprintf("user:%d", i))
	}
	do(t, c, "GET", "missing")
	do(t, c, "SELECT", "1")
	do(t, c, "SET", "other", "1")
	do(t, c, "SELECT", "0")
	do(t, c, "XADD", "orders", "*", "sku", "1", "buyer", "secret@mail.lt")
	do(t, c, "XADD", "orders", "*", "sku", "2", "buyer", "secret@mail.lt")
	do(t, c, "XGROUP", "CREATE", "orders", "workers", "0")
	do(t, c, "XREADGROUP", "GROUP", "workers", "w1", "COUNT", "1", "STREAMS", "orders", ">")
	if _, err := c.Do("LPUSH", "user:1", "x"); err == nil { // WRONGTYPE: an error reply for the errors table
		t.Fatal("expected WRONGTYPE")
	}
	do(t, c, "CLIENT", "SETNAME", "shop-app")
	sub, err := open(addr, "", "pw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sub.Close)
	do(t, sub, "SUBSCRIBE", "events")
	if major(image) >= 6 {
		do(t, c, "ACL", "SETUSER", "monitor", "on", ">pw", "~*", "+info", "+client|list", "+slowlog", "+pubsub", "+scan", "+xinfo", "+client|setname")
		do(t, c, "ACL", "SETUSER", "narrow", "on", ">pw", "+ping") // may do nothing useful
	}
}

func runModule(t *testing.T, cfg module.Config) *recorder {
	t.Helper()
	svc := services.New(services.Options{})
	t.Cleanup(func() { _ = svc.Close() })
	rec := newRecorder()
	m := New()
	cfg["interval"] = "500ms"
	cfg["pubsub_patterns"] = []any{"*"}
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

func textOf(d module.WidgetData) string {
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

func (r *recorder) allText(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, d := range r.emits[id] {
		b.WriteString(textOf(d) + "\n")
	}
	return b.String()
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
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
		if s := textOf(l[len(l)-1]); strings.Contains(s, "cannot ") {
			out = append(out, id+": "+strings.TrimSpace(s))
		}
	}
	return out
}

func TestRealServers(t *testing.T) {
	for _, image := range images() {
		t.Run(image, func(t *testing.T) {
			t.Parallel()
			addr := server(t, image)
			load(t, image, addr)

			t.Run("full access", func(t *testing.T) {
				rec := runModule(t, module.Config{"addr": addr, "password": "pw"})
				waitFor(t, "every widget", func() bool {
					for _, id := range []string{idStats, idOps, idKeys, idCommands, idSlow, idClientList, idChannels, idStreams, idConsumers, idErrors, idFlow, idMemoryInfo, idPersistence, idReplication} {
						if rec.last(id) == nil {
							return false
						}
					}
					return true
				})
				waitFor(t, "stream and group", func() bool {
					return strings.Contains(textOf(rec.last(idStreams)), "orders") && strings.Contains(textOf(rec.last(idConsumers)), "workers")
				})
				waitFor(t, "channel", func() bool { return strings.Contains(textOf(rec.last(idChannels)), "events") })
				waitFor(t, "named client", func() bool { return strings.Contains(textOf(rec.last(idClientList)), "shop-app") })
				time.Sleep(time.Second)
				if p := problems(rec); len(p) > 0 {
					t.Errorf("widgets that cannot read their data:\n%s", strings.Join(p, "\n"))
				}
				if s := rec.allText(idSlow); strings.Contains(s, "secret@mail.lt") {
					t.Errorf("a value leaked into the slow log:\n%s", s)
				}
				if s := textOf(rec.last(idKeys)); !strings.Contains(s, "db0") && !strings.Contains(s, "0") {
					t.Errorf("keyspace:\n%s", s)
				}
				if s := textOf(rec.last(idErrors)); major(image) >= 6 && !strings.Contains(s, "WRONGTYPE") || major(image) < 6 && !strings.Contains(s, "needs Redis 6") {
					t.Errorf("error replies:\n%s", s)
				}
				if s := textOf(rec.last(idStats)); !strings.Contains(s, "server: redis") {
					t.Errorf("stats:\n%s", s)
				}
			})

			if major(image) >= 6 {
				t.Run("acl user", func(t *testing.T) {
					rec := runModule(t, module.Config{"addr": addr, "username": "monitor", "password": "pw"})
					waitFor(t, "stats and slow log", func() bool { return rec.last(idStats) != nil && rec.last(idSlow) != nil && rec.last(idStreams) != nil })
					time.Sleep(time.Second)
					for _, p := range problems(rec) {
						t.Errorf("acl user: %s", p)
					}
				})
				t.Run("narrow acl user", func(t *testing.T) {
					rec := runModule(t, module.Config{"addr": addr, "username": "narrow", "password": "pw"})
					waitFor(t, "a status or stats", func() bool { return rec.status().Message != "(none)" || rec.last(idStats) != nil })
					time.Sleep(time.Second)
					if st := rec.status(); st.State == module.OK && rec.last(idStats) == nil {
						t.Errorf("a user that cannot run INFO should be told so: %+v", st)
					}
					checks := New().Diagnose(context.Background(), module.Config{"addr": addr, "username": "narrow", "password": "pw"})
					warned := false
					for _, c := range checks {
						warned = warned || c.State == module.CheckWarn || c.State == module.CheckFail
					}
					if !warned {
						t.Errorf("diagnose of a narrow user found nothing wrong: %+v", checks)
					}
				})
			}

			t.Run("diagnose", func(t *testing.T) {
				checks := New().Diagnose(context.Background(), module.Config{"addr": addr, "password": "pw"})
				for _, c := range checks {
					if c.State == module.CheckFail {
						t.Errorf("%s: %s", c.Name, c.Detail)
					}
					if strings.Contains(c.Detail, "secret@mail.lt") || strings.Contains(c.Detail, "user:1") {
						t.Errorf("data in the report: %s: %s", c.Name, c.Detail)
					}
				}
				if len(checks) < 8 {
					t.Errorf("only %d checks", len(checks))
				}
			})

			t.Run("wrong password", func(t *testing.T) {
				checks := New().Diagnose(context.Background(), module.Config{"addr": addr, "password": "nope"})
				last := checks[len(checks)-1]
				if last.State != module.CheckFail || !strings.Contains(last.Detail, "password") {
					t.Errorf("%+v", last)
				}
			})
		})
	}
}
