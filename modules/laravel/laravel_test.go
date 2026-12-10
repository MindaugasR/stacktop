package laravel

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func TestParseEnv(t *testing.T) {
	env := parseEnv("# comment\nAPP_NAME=\"My Shop\"\nAPP_ENV=production # prod\nexport QUEUE_CONNECTION=redis\nREDIS_PASSWORD=null\nEMPTY=\nQ='single quoted'\nbroken line\n")
	if env["APP_NAME"] != "My Shop" || env["APP_ENV"] != "production" || env["QUEUE_CONNECTION"] != "redis" || env["Q"] != "single quoted" {
		t.Errorf("%v", env)
	}
	if get(env, "x", "REDIS_PASSWORD") != "x" || get(env, "d", "MISSING") != "d" || get(env, "d", "MISSING", "APP_ENV") != "production" {
		t.Error("get")
	}
}

func TestComposer(t *testing.T) {
	dir := t.TempDir()
	lock := `{"packages":[{"name":"laravel/framework","version":"v11.31.0"},{"name":"laravel/horizon","version":"v5.0"},{"name":"livewire/livewire","version":"3.0"},{"name":"x/y","version":"1"}],"platform-overrides":{"php":"8.3"}}`
	if err := os.WriteFile(filepath.Join(dir, "composer.lock"), []byte(lock), 0o600); err != nil {
		t.Fatal(err)
	}
	c := readComposer(dir)
	if c.Framework != "11.31.0" || strings.Join(c.Packages, ",") != "horizon,livewire" || c.PHP != "8.3" {
		t.Errorf("%+v", c)
	}
	if readComposer(t.TempDir()).Framework != "" {
		t.Error("no lock file, no data")
	}
}

func readSample(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("testdata/laravel.log")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func TestAssembler(t *testing.T) {
	a := &assembler{loc: time.UTC}
	var got []*entry
	for _, l := range readSample(t) {
		if e := a.feed(l); e != nil {
			got = append(got, e)
		}
	}
	if e := a.flush(); e != nil {
		got = append(got, e)
	}
	if len(got) != 7 {
		t.Fatalf("%d entries", len(got))
	}
	if e := got[0]; e.Level != "info" || e.Env != "production" || e.Message != "Order 8123 paid" || e.Time.Hour() != 10 || e.Lines != 0 {
		t.Errorf("%+v", e)
	}
	e := got[1]
	if e.Class != `Illuminate\Database\UniqueConstraintViolationException` || !strings.HasSuffix(e.Where, "Connection.php:822") || e.Lines != 4 {
		t.Errorf("%+v", e)
	}
	if want := "UniqueConstraintViolationException: SQLSTATE[23000]"; !strings.HasPrefix(e.text(), want) || !strings.HasSuffix(e.text(), "(+4 trace lines)") {
		t.Errorf("%q", e.text())
	}
	if got[3].Message != "Cache miss storm for products:17" { // the JSON context is cut off
		t.Errorf("%q", got[3].Message)
	}
	if got[6].Level != "critical" {
		t.Errorf("%+v", got[6])
	}
	// a continuation before any header is ignored
	if (&assembler{loc: time.UTC}).feed("#0 {main}") != nil {
		t.Error("stray line")
	}
}

func TestStatsGroupingAndWindow(t *testing.T) {
	a := &assembler{loc: time.UTC}
	st := &stats{window: time.Hour}
	for _, l := range readSample(t) {
		if e := a.feed(l); e != nil {
			st.add(e)
		}
	}
	if e := a.flush(); e != nil {
		st.add(e)
	}
	now := time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC)

	ex := st.exceptions(now, 10, levelRank("warning"))
	if len(ex.Rows) != 4 { // duplicate-entry x2, user not found x2, warning, critical
		t.Fatalf("%+v", ex.Rows)
	}
	if ex.Rows[0][1].Text != "2" || ex.Rows[1][1].Text != "2" || ex.Rows[0][0].Severity != module.SevError {
		t.Errorf("%+v", ex.Rows)
	}
	if ex.Rows[0][2].Text == "" {
		t.Error("last seen missing")
	}
	// info is below the threshold
	for _, r := range ex.Rows {
		if r[0].Text == "info" {
			t.Error("info listed")
		}
	}
	lv := st.levels(now)
	got := map[string]module.KV{}
	for _, kv := range lv.Items {
		got[kv.Key] = kv
	}
	if got["error"].Value != "4" || got["error"].Severity != module.SevError || got["critical"].Value != "1" || got["warning"].Severity != module.SevWarn || got["info"].Value != "1" {
		t.Errorf("%+v", got)
	}
	if _, ok := got["emergency"]; ok {
		t.Error("empty severe levels are not listed")
	}
	if n := st.errorsSince(now.Add(-15 * time.Minute)); n != 3 {
		t.Errorf("errors in the last 15 min: %d", n)
	}
	// an hour later everything has left the window
	if ex := st.exceptions(now.Add(2*time.Hour), 10, 0); len(ex.Rows) != 0 {
		t.Errorf("%+v", ex.Rows)
	}
}

func TestGroupKey(t *testing.T) {
	a := &entry{Level: "error", Message: "User 12 not found: 7f3a9c1e-0000-4000-8000-000000000000"}
	b := &entry{Level: "error", Message: "User 98 not found: 11111111-2222-4333-8444-555555555555"}
	if groupKey(a) != groupKey(b) {
		t.Errorf("%q != %q", groupKey(a), groupKey(b))
	}
	if groupKey(a) == groupKey(&entry{Level: "warning", Message: a.Message}) {
		t.Error("levels stay separate")
	}
}

func TestSlugAndTarget(t *testing.T) {
	if defaultPrefix("My Shop!") != "my_shop_database_" || defaultPrefix("") != "laravel_database_" {
		t.Errorf("%q %q", defaultPrefix("My Shop!"), defaultPrefix(""))
	}
	tg := targetFromEnv(map[string]string{"APP_NAME": "Shop", "REDIS_HOST": "10.0.0.2", "REDIS_PASSWORD": "pw", "REDIS_DB": "2"})
	if tg.Addr != "10.0.0.2:6379" || tg.Pass != "pw" || tg.DB != 2 || tg.Prefix != "shop_database_" {
		t.Errorf("%+v", tg)
	}
	if targetFromEnv(map[string]string{"REDIS_PREFIX": "x:"}).Prefix != "x:" {
		t.Error("explicit prefix wins")
	}
}

// fakeRedis answers SCAN, LLEN, ZCARD, AUTH and SELECT.
func fakeRedis(t *testing.T, password string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	lens := map[string]int{"shop_database_queues:default": 7, "shop_database_queues:mail": 1500}
	zs := map[string]int{"shop_database_queues:default:delayed": 3, "shop_database_queues:default:reserved": 2}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				authed := password == ""
				for {
					line, err := r.ReadString('\n')
					if err != nil || !strings.HasPrefix(line, "*") {
						return
					}
					var n int
					fmt.Sscanf(line, "*%d", &n)
					args := make([]string, n)
					for i := range args {
						r.ReadString('\n') // $len
						a, _ := r.ReadString('\n')
						args[i] = strings.TrimRight(a, "\r\n")
					}
					switch strings.ToUpper(args[0]) {
					case "AUTH":
						if args[len(args)-1] == password {
							authed = true
							fmt.Fprint(c, "+OK\r\n")
						} else {
							fmt.Fprint(c, "-WRONGPASS invalid username-password pair\r\n")
						}
					case "SELECT":
						fmt.Fprint(c, "+OK\r\n")
					case "SCAN":
						if !authed {
							fmt.Fprint(c, "-NOAUTH Authentication required.\r\n")
							continue
						}
						keys := []string{"shop_database_queues:default", "shop_database_queues:default:delayed", "shop_database_queues:default:reserved", "shop_database_queues:mail", "shop_database_queues:default:notify"}
						fmt.Fprintf(c, "*2\r\n$1\r\n0\r\n*%d\r\n", len(keys))
						for _, k := range keys {
							fmt.Fprintf(c, "$%d\r\n%s\r\n", len(k), k)
						}
					case "LLEN":
						fmt.Fprintf(c, ":%d\r\n", lens[args[1]])
					case "ZCARD":
						fmt.Fprintf(c, ":%d\r\n", zs[args[1]])
					default:
						fmt.Fprint(c, "-ERR unknown command\r\n")
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func TestReadQueues(t *testing.T) {
	addr := fakeRedis(t, "")
	qs, err := readQueues(context.Background(), redisTarget{Addr: addr, Prefix: "shop_database_"}, nil, 10)
	if err != nil || len(qs) != 2 {
		t.Fatalf("%v %+v", err, qs)
	}
	if qs[0].Name != "default" || qs[0].Ready != 7 || qs[0].Delayed != 3 || qs[0].Reserved != 2 || qs[1].Name != "mail" || qs[1].Ready != 1500 {
		t.Errorf("%+v", qs)
	}
	if qs, _ := readQueues(context.Background(), redisTarget{Addr: addr, Prefix: "shop_database_"}, []string{"mail"}, 10); len(qs) != 1 {
		t.Errorf("filter: %+v", qs)
	}
	if qs, _ := readQueues(context.Background(), redisTarget{Addr: addr, Prefix: "shop_database_"}, nil, 1); len(qs) != 1 {
		t.Errorf("limit: %+v", qs)
	}
	addr = fakeRedis(t, "secret")
	if _, err := readQueues(context.Background(), redisTarget{Addr: addr, Prefix: "shop_database_", Pass: "wrong"}, nil, 10); err == nil || !strings.Contains(describeRedis(redisTarget{Addr: addr}, err), "refused the password") {
		t.Errorf("%v", err)
	}
	if qs, err := readQueues(context.Background(), redisTarget{Addr: addr, Prefix: "shop_database_", Pass: "secret"}, nil, 10); err != nil || len(qs) != 2 {
		t.Errorf("%v %+v", err, qs)
	}
}

func TestWorkers(t *testing.T) {
	cmd, ok := artisanCommand([]string{"php", "/var/www/shop/artisan", "queue:work", "redis", "--queue=emails,default", "--tries=3"})
	if !ok || cmd != "queue:work --queue=emails,default" {
		t.Errorf("%q %v", cmd, ok)
	}
	if cmd, ok := artisanCommand([]string{"php", "artisan", "horizon"}); !ok || cmd != "horizon" {
		t.Errorf("%q %v", cmd, ok)
	}
	if _, ok := artisanCommand([]string{"php", "artisan", "migrate"}); ok {
		t.Error("migrate is not a long-running command")
	}
	if _, ok := artisanCommand([]string{"php", "script.php"}); ok {
		t.Error("not artisan")
	}
	if !belongs("/var/www/shop", nil, "/var/www/shop") || !belongs("", []string{"/var/www/shop/artisan"}, "/var/www/shop") || belongs("/var/www/other", []string{"artisan"}, "/var/www/shop") {
		t.Error("belongs")
	}
	if workerSummary(nil) != "none running" || workerSummary([]workerGroup{{"horizon", 1, 0}, {"queue:work", 4, 0}}) != "horizon ×1, queue:work ×4" {
		t.Error("summary")
	}
}

func fakeProject(t *testing.T, env string) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"bootstrap", "storage/logs", "storage/framework", "bootstrap/cache"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for f, c := range map[string]string{"artisan": "#!/usr/bin/env php\n", "bootstrap/app.php": "<?php\n", ".env": env, "bootstrap/cache/config.php": "<?php\n",
		"composer.lock": `{"packages":[{"name":"laravel/framework","version":"v11.31.0"}]}`, "storage/framework/down": "{}"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile("testdata/laravel.log")
	if err := os.WriteFile(filepath.Join(dir, "storage/logs/laravel-2026-12-09.log"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDetect(t *testing.T) {
	env := services.FakeEnv{Files: map[string]string{
		"/var/www/shop/artisan": "", "/var/www/shop/bootstrap/app.php": "",
		"/var/www/legacy/artisan": "", // no bootstrap/app.php: not Laravel
	}, Vars: map[string]string{"PWD": "/home/me/work/blog"}}
	env.Files["/home/me/work/blog/artisan"] = ""
	env.Files["/home/me/work/blog/bootstrap/app.php"] = ""
	d := New().Detect(context.Background(), env)
	if !d.Found || d.Details["projects"] != "/home/me/work/blog|/var/www/shop" {
		t.Errorf("%+v", d)
	}
	if New().Detect(context.Background(), services.FakeEnv{}).Found {
		t.Error("nothing to find")
	}
}

type rec struct {
	module.NopControls
	mu   sync.Mutex
	last map[string]module.WidgetData
	n    map[string]int
	ctl  map[string]module.ControlState
	stat []module.ModuleStatus
}

func newRec() *rec {
	return &rec{last: map[string]module.WidgetData{}, n: map[string]int{}, ctl: map[string]module.ControlState{}}
}
func (r *rec) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last[id] = d
	r.n[id]++
}
func (r *rec) Control(w, c string, s module.ControlState) {
	r.mu.Lock()
	r.ctl[w+"/"+c] = s
	r.mu.Unlock()
}
func (r *rec) Status(s module.ModuleStatus) { r.mu.Lock(); r.stat = append(r.stat, s); r.mu.Unlock() }
func (r *rec) get(id string) (module.WidgetData, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last[id], r.n[id]
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestStartEndToEnd(t *testing.T) {
	addr := fakeRedis(t, "")
	host, port, _ := net.SplitHostPort(addr)
	dir := fakeProject(t, "APP_NAME=Shop\nAPP_ENV=production\nAPP_DEBUG=true\nAPP_URL=https://shop.test\nQUEUE_CONNECTION=redis\nREDIS_HOST="+host+"\nREDIS_PORT="+port+"\nDB_CONNECTION=mysql\nDB_HOST=db\nDB_PORT=3306\nDB_DATABASE=shop\nDB_PASSWORD=topsecret\n")
	svc := services.New(services.Options{Clock: &services.FakeClock{T: time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC)}})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{
		Config:  module.Config{"path": dir, "interval": "1s"},
		Widgets: []string{idApp, idLog, idExceptions, idLevels, idErrors, idQueues, idQueue, idWorkers},
		Emit:    r, Services: svc, Log: module.NopLogger{},
	}
	m := New()
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	eventually(t, "queues", func() bool { _, n := r.get(idQueues); return n > 0 })
	eventually(t, "exceptions", func() bool { _, n := r.get(idExceptions); return n > 0 })

	d, _ := r.get(idApp)
	kv := map[string]module.KV{}
	for _, it := range d.(module.StatData).Items {
		kv[it.Key] = it
	}
	if kv["app"].Value != "Shop" || kv["debug"].Severity != module.SevError || kv["laravel"].Value != "11.31.0" || kv["maintenance"].Severity != module.SevWarn ||
		kv["database"].Value != "mysql @ db:3306/shop" || kv["queue"].Value != "redis" || kv["cached"].Value != "config" || kv["workers"].Severity != module.SevWarn {
		t.Errorf("%+v", kv)
	}
	for _, it := range d.(module.StatData).Items {
		if strings.Contains(it.Value, "topsecret") {
			t.Error("a password leaked into the app widget")
		}
	}
	q, _ := r.get(idQueues)
	if rows := q.(module.TableData).Rows; len(rows) != 2 || rows[0][0].Text != "mail" || rows[0][1].Text != "1500" || rows[0][1].Severity != module.SevWarn {
		t.Errorf("%+v", rows)
	}
	if ex, _ := r.get(idExceptions); len(ex.(module.TableData).Rows) != 4 {
		t.Errorf("%+v", ex)
	}
	if lg, _ := r.get(idLog); lg.(module.LogLine).Text != "Payment gateway down" || lg.(module.LogLine).Level != module.LevelError {
		t.Errorf("%+v", lg)
	}
	if c := r.ctl[idApp+"/"+ctlProject]; c.Value != filepath.Base(dir) || len(c.Options) != 1 {
		t.Errorf("%+v", c)
	}

	// a new entry in the log arrives live
	f, _ := os.OpenFile(filepath.Join(dir, "storage/logs/laravel-2026-12-09.log"), os.O_APPEND|os.O_WRONLY, 0o600)
	fmt.Fprintln(f, "[2026-12-09 10:29:59] production.ERROR: Boom live")
	f.Close()
	eventually(t, "live entry", func() bool {
		d, _ := r.get(idLog)
		l, ok := d.(module.LogLine)
		return ok && l.Text == "Boom live"
	})
}

func TestNoProjectWarns(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	if err := m.Start(context.Background(), module.Runtime{Widgets: []string{idApp}, Emit: r, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	if len(r.stat) != 1 || r.stat[0].State != module.Warn || !strings.Contains(r.stat[0].Message, "modules.laravel.path") {
		t.Errorf("%+v", r.stat)
	}
}

func TestNonRedisQueueIsExplained(t *testing.T) {
	dir := fakeProject(t, "QUEUE_CONNECTION=beanstalkd\n")
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{Config: module.Config{"path": dir}, Widgets: []string{idQueues}, Emit: r, Services: svc, Log: module.NopLogger{}}
	m := New()
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	eventually(t, "queues", func() bool { _, n := r.get(idQueues); return n > 0 })
	d, _ := r.get(idQueues)
	if txt := d.(module.TableData).Rows[0][0].Text; !strings.Contains(txt, `"beanstalkd"`) {
		t.Errorf("%q", txt)
	}
}

// A plain message keeps its JSON context in the log widget, but exceptions
// still group by the message alone.
func TestContextStaysInTheLogLineButNotInTheGroupKey(t *testing.T) {
	a := &assembler{loc: time.UTC}
	a.feed(`[2026-12-10 08:29:01] testing.DEBUG: Request {"url":"https://x.test/api","method":"GET"} {"uid":"abc"}`)
	e := a.flush()
	if e.Message != "Request" || !strings.Contains(e.text(), `Request {"url":"https://x.test/api","method":"GET"} {"uid":"abc"}`) {
		t.Errorf("%q / %q", e.Message, e.text())
	}
	a.feed(`[2026-12-10 08:29:02] testing.WARNING: Skipping wins {"id":1}`)
	e2 := a.flush()
	a.feed(`[2026-12-10 08:29:03] testing.WARNING: Skipping wins {"id":2}`)
	e3 := a.flush()
	if e2.Message != e3.Message {
		t.Errorf("different contexts must not split a group: %q vs %q", e2.Message, e3.Message)
	}
}
