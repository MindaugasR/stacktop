package apache

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func TestCombinedFormat(t *testing.T) {
	f, err := compileFormat(combinedTemplate)
	if err != nil {
		t.Fatal(err)
	}
	line := `203.0.113.7 - bob [09/Dec/2026:10:14:02 +0200] "GET /search?q=a%20b HTTP/1.1" 404 512 "https://x.test/" "Mozilla/5.0 (X11; Linux)"`
	e, ok := f.Parse(line)
	if !ok {
		t.Fatal("no match")
	}
	if e.Remote != "203.0.113.7" || e.Method != "GET" || e.Path != "/search" || e.Status != 404 || e.Bytes != 512 {
		t.Errorf("%+v", e)
	}
	if want := time.Date(2026, 12, 9, 8, 14, 2, 0, time.UTC); !e.Time.Equal(want) {
		t.Errorf("time %v", e.Time)
	}
	if e.HasDur {
		t.Error("combined has no duration")
	}
	if _, ok := f.Parse("garbage"); ok {
		t.Error("garbage matched")
	}
	// "-" bytes
	if e, ok := f.Parse(`1.2.3.4 - - [09/Dec/2026:10:14:02 +0000] "GET / HTTP/1.1" 304 - "-" "curl"`); !ok || e.Bytes != 0 || e.Status != 304 {
		t.Errorf("%+v %v", e, ok)
	}
}

func TestDurationFormats(t *testing.T) {
	for _, c := range []struct {
		tmpl, line string
		want       time.Duration
	}{
		{`%h %t "%r" %>s %b %D`, `1.1.1.1 [09/Dec/2026:10:14:02 +0000] "GET / HTTP/1.1" 200 5 1500`, 1500 * time.Microsecond},
		{`%h %t "%r" %>s %b %T`, `1.1.1.1 [09/Dec/2026:10:14:02 +0000] "GET / HTTP/1.1" 200 5 2`, 2 * time.Second},
		{`%h %t "%r" %>s %b %{ms}T`, `1.1.1.1 [09/Dec/2026:10:14:02 +0000] "GET / HTTP/1.1" 200 5 37`, 37 * time.Millisecond},
	} {
		f, err := compileFormat(c.tmpl)
		if err != nil {
			t.Fatal(err)
		}
		if !f.HasDuration {
			t.Errorf("%q: no duration", c.tmpl)
		}
		e, ok := f.Parse(c.line)
		if !ok || !e.HasDur || e.Duration != c.want {
			t.Errorf("%q: %+v %v", c.tmpl, e, ok)
		}
	}
	if _, err := compileFormat("plain text"); err == nil {
		t.Error("a template without directives must be rejected")
	}
	// %% and %{VAR}e are tolerated
	if f, err := compileFormat(`%h 100%% %{X}e %>s`); err != nil {
		t.Error(err)
	} else if e, ok := f.Parse("1.1.1.1 100% foo 200"); !ok || e.Status != 200 {
		t.Errorf("%+v %v", e, ok)
	}
}

func TestErrorLines(t *testing.T) {
	read := time.Unix(1, 0)
	for _, c := range []struct {
		line string
		lvl  module.Level
		text string
	}{
		{`[Wed Dec 09 10:14:02.123456 2026] [core:error] [pid 1:tid 2] [client 1.2.3.4:5] AH00126: Invalid URI`, module.LevelError, "[pid 1:tid 2] [client 1.2.3.4:5] AH00126: Invalid URI"},
		{`[Wed Dec 09 10:14:02.1 2026] [mpm_event:notice] [pid 1] AH00489: Apache configured`, module.LevelInfo, "[pid 1] AH00489: Apache configured"},
		{`[Wed Dec 09 10:14:02 2026] [warn] [client 1.2.3.4] something`, module.LevelWarn, "[client 1.2.3.4] something"},
		{`[Wed Dec 09 10:14:02.000001 2026] [rewrite:trace3] [pid 1] mod_rewrite.c: x`, module.LevelDebug, "[pid 1] mod_rewrite.c: x"},
	} {
		l := parseErrorLine(c.line, read)
		if l.Level != c.lvl || l.Text != c.text || l.Time.Equal(read) || l.Time.Year() != 2026 {
			t.Errorf("%q -> %+v", c.line, l)
		}
	}
	if l := parseErrorLine("  continuation", read); l.Level != module.LevelUnknown || !l.Time.Equal(read) || l.Text != "  continuation" {
		t.Errorf("%+v", l)
	}
}

const statusPage = `localhost
ServerVersion: Apache/2.4.58 (Ubuntu)
ServerMPM: event
Server Built: 2024-01-01T00:00:00
CurrentTime: Wednesday, 09-Dec-2026 10:14:02 UTC
ParentServerConfigGeneration: 3
ServerUptimeSeconds: %d
Uptime: %d
Load1: 0.50
Load5: 0.40
Load15: 0.30
Total Accesses: %d
Total kBytes: %d
CPULoad: 12.5
ReqPerSec: 1
BusyWorkers: 3
IdleWorkers: 7
Scoreboard: __W_K___..
`

func TestParseStatus(t *testing.T) {
	s, ok := parseStatus(fmt.Sprintf(statusPage, 100, 100, 5000, 2048))
	if !ok || s.Version != "Apache/2.4.58 (Ubuntu)" || s.MPM != "event" || s.TotalAccesses != 5000 || s.TotalKBytes != 2048 ||
		s.Busy != 3 || s.Idle != 7 || s.Scoreboard != "__W_K___.." || !s.HasLoad || s.Load1 != 0.5 || s.CPULoad != 12.5 || s.Restart != 3 {
		t.Errorf("%+v", s)
	}
	if _, ok := parseStatus("<html>Not found</html>"); ok {
		t.Error("html is not a status page")
	}
	// Apache 2.2 names
	if s, ok := parseStatus("Total Accesses: 1\nBusyServers: 2\nIdleServers: 3\n"); !ok || s.Busy != 2 || s.Idle != 3 {
		t.Errorf("%+v", s)
	}
}

func TestScoreboardTable(t *testing.T) {
	tb := scoreboardTable("__W_K___..")
	got := map[string]string{}
	for _, r := range tb.Rows {
		got[r[0].Text] = r[1].Text
	}
	if got["_ waiting"] != "6" && got["_ waiting"] != "5" || got["W sending"] != "1" || got[". open slot"] != "2" {
		t.Errorf("%v", got)
	}
}

// ---- detection ----

func detect(env services.FakeEnv) module.Detection {
	return New().Detect(context.Background(), env)
}

const debianConf = `
ServerRoot "/etc/apache2"
Listen 8080
ErrorLog ${APACHE_LOG_DIR}/error.log
LogFormat "%h %l %u %t \"%r\" %>s %O \"%{Referer}i\" \"%{User-Agent}i\" %D" timed
IncludeOptional sites-enabled/*.conf
`

func TestDetectFromConfig(t *testing.T) {
	d := detect(services.FakeEnv{
		Procs: []string{"apache2"},
		Vars:  map[string]string{"APACHE_LOG_DIR": "/srv/logs"},
		Files: map[string]string{
			"/etc/apache2/apache2.conf": debianConf,
			"/etc/apache2/sites-enabled/shop.conf": `<VirtualHost *:8080>
  CustomLog ${APACHE_LOG_DIR}/shop.log timed
</VirtualHost>
<Location "/status">
  SetHandler server-status
</Location>`,
		},
	})
	if !d.Found || d.Confidence != 1 {
		t.Fatalf("%+v", d)
	}
	if d.Details["access_log"] != "/srv/logs/shop.log" || d.Details["error_log"] != "/srv/logs/error.log" ||
		!strings.HasSuffix(d.Details["log_format"], "%D") || d.Details["status_url"] != "http://127.0.0.1:8080/status?auto" {
		t.Errorf("%+v", d.Details)
	}
	if d.Hint != "" {
		t.Errorf("unexpected hint %q", d.Hint)
	}
}

func TestDetectHints(t *testing.T) {
	d := detect(services.FakeEnv{Procs: []string{"httpd"}, Files: map[string]string{
		"/etc/httpd/conf/httpd.conf": "ServerRoot \"/etc/httpd\"\nCustomLog \"logs/access_log\" combined\n",
		"/var/log/httpd/access_log":  "",
	}})
	if !d.Found || d.Details["access_log"] != "/etc/httpd/logs/access_log" {
		t.Errorf("%+v", d)
	}
	if !strings.Contains(d.Hint, "mod_status") || !strings.Contains(d.Hint, "%D") {
		t.Errorf("hint %q", d.Hint)
	}
	if d := detect(services.FakeEnv{Procs: []string{"sshd"}}); d.Found {
		t.Error("apache is not installed")
	}
	if d := detect(services.FakeEnv{Files: map[string]string{"/etc/apache2/apache2.conf": ""}}); !d.Found || d.Confidence != 0.7 {
		t.Errorf("%+v", d)
	}
	// piped and syslog logs cannot be followed
	d = detect(services.FakeEnv{Procs: []string{"apache2"}, Files: map[string]string{
		"/etc/apache2/apache2.conf": "CustomLog \"|/usr/bin/rotatelogs x\" combined\nErrorLog syslog:local1\n",
	}})
	if d.Details["access_log"] != "/var/log/apache2/access.log" {
		t.Errorf("%+v", d.Details)
	}
}

// ---- module ----

type rec struct {
	module.NopControls
	mu   sync.Mutex
	last map[string]module.WidgetData
	n    map[string]int
	stat []module.ModuleStatus
}

func newRec() *rec { return &rec{last: map[string]module.WidgetData{}, n: map[string]int{}} }
func (r *rec) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last[id] = d
	r.n[id]++
}
func (r *rec) Status(s module.ModuleStatus) { r.mu.Lock(); r.stat = append(r.stat, s); r.mu.Unlock() }
func (r *rec) get(id string) (module.WidgetData, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last[id], r.n[id]
}
func (r *rec) lastStatus() module.ModuleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.stat) == 0 {
		return module.ModuleStatus{}
	}
	return r.stat[len(r.stat)-1]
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

func TestPollerRatesAndWidgets(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		n := hits
		mu.Unlock()
		if u, p, ok := r.BasicAuth(); !ok || u != "u" || p != "p" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, statusPage, 100*n, 100*n, 1000*n, 1024*n) // +10 req/s... per 1s clock step
	}))
	defer srv.Close()

	clk := &services.FakeClock{T: time.Unix(1_700_000_000, 0)}
	svc := services.New(services.Options{Clock: clk})
	defer svc.Close()
	r := newRec()
	cfg := module.Config{"username": "u", "password": "p"}
	rt := module.Runtime{Config: cfg, Emit: r, Services: svc, Log: module.NopLogger{}}
	c, err := newStatusClient(cfg, srv.URL+"/server-status?auto")
	if err != nil {
		t.Fatal(err)
	}
	p := &poller{rt: rt, c: c, show: map[string]bool{}}
	for _, id := range statusWidgets {
		p.show[id] = true
	}
	ctx := context.Background()
	p.tick(ctx)
	clk.T = clk.T.Add(2 * time.Second)
	p.tick(ctx)

	rate, _ := r.get(idRate)
	if s := rate.(module.SparklineData); s.Point != 500 { // 1000 requests in 2s
		t.Errorf("rate %+v", s)
	}
	tp, _ := r.get(idThroughput)
	if s := tp.(module.SparklineData); s.Point != 512*1024 {
		t.Errorf("throughput %+v", s)
	}
	g, _ := r.get(idWorkers)
	if gd := g.(module.GaugeData); gd.Value != 3 || gd.Max != 10 || gd.Label != "3 / 10 busy" {
		t.Errorf("gauge %+v", gd)
	}
	st, _ := r.get(idStats)
	var haveVersion bool
	for _, kv := range st.(module.StatData).Items {
		if kv.Key == "version" && kv.Value == "Apache/2.4.58 (Ubuntu)" {
			haveVersion = true
		}
	}
	if !haveVersion {
		t.Errorf("stats %+v", st)
	}
	if sb, _ := r.get(idScoreboard); len(sb.(module.TableData).Rows) == 0 {
		t.Error("empty scoreboard")
	}
}

func TestStatusErrorsAreExplained(t *testing.T) {
	for code, want := range map[int]string{403: "403", 401: "username", 404: "mod_status", 500: "HTTP 500"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		c, _ := newStatusClient(nil, srv.URL+"/server-status?auto")
		_, err := c.fetch(context.Background())
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: %v, want %q", code, err, want)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html></html>") }))
	defer srv.Close()
	c, _ := newStatusClient(nil, srv.URL)
	if _, err := c.fetch(context.Background()); err == nil || !strings.Contains(err.Error(), "?auto") {
		t.Errorf("%v", err)
	}
}

func TestStartFollowsLogsAndStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, statusPage, 100, 100, 1000, 1024)
	}))
	defer srv.Close()

	dir := t.TempDir()
	access, errLog := dir+"/access.log", dir+"/error.log"
	writeFile(t, access, "")
	writeFile(t, errLog, "")

	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{
		Config:  module.Config{"access_log": access, "error_log": errLog, "status_url": srv.URL + "/server-status?auto", "interval": "500ms"},
		Widgets: []string{idStats, idWorkers, "apache.status", "apache.requests", idAccess, idErrors},
		Emit:    r, Services: svc, Log: module.NopLogger{},
	}
	m := New()
	m.tickEvery = 20 * time.Millisecond
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	eventually(t, "status widgets", func() bool { _, n := r.get(idWorkers); return n > 0 })
	appendFile(t, access, `1.2.3.4 - - [09/Dec/2026:10:14:02 +0000] "GET /x HTTP/1.1" 500 10 "-" "curl"`+"\n")
	appendFile(t, errLog, `[Wed Dec 09 10:14:02.000001 2026] [core:error] [pid 1] boom`+"\n")
	eventually(t, "access line", func() bool {
		d, _ := r.get(idAccess)
		l, ok := d.(module.LogLine)
		return ok && l.Level == module.LevelError
	})
	eventually(t, "error line", func() bool {
		d, _ := r.get(idErrors)
		l, ok := d.(module.LogLine)
		return ok && l.Text == "[pid 1] boom"
	})
	eventually(t, "requests table", func() bool {
		d, _ := r.get("apache.requests")
		tb, ok := d.(module.TableData)
		return ok && len(tb.Rows) == 1 && tb.Rows[0][3].Text == "/x"
	})
	if s := r.lastStatus(); s.State != module.OK {
		t.Errorf("%+v", s)
	}
}

func TestStartWithoutReadableLogsWarns(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{Config: module.Config{"access_log": "/nonexistent/a.log", "error_log": "/nonexistent/e.log"},
		Widgets: []string{"apache.requests", idErrors}, Emit: r, Services: svc, Log: module.NopLogger{}}
	m := New()
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	if s := r.lastStatus(); s.State != module.Warn || !strings.Contains(s.Message, "not found") {
		t.Errorf("%+v", s)
	}
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendFile(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func TestUpstreamsFromConfig(t *testing.T) {
	d := detect(services.FakeEnv{Procs: []string{"apache2"}, Files: map[string]string{"/etc/apache2/apache2.conf": `
CustomLog /var/log/apache2/access.log combined
<FilesMatch \.php$>
    SetHandler "proxy:unix:/run/php/php8.2-fpm.sock|fcgi://localhost"
</FilesMatch>
ProxyPass "/api" "http://127.0.0.1:8080/"
ProxyPass "/static" "!"
ProxyPassMatch "^/legacy/(.*)$" "fcgi://127.0.0.1:9000/var/www/$1"
ProxyPass "/lb" "balancer://pool"
ProxyPass "/again" "http://127.0.0.1:8080/again"
`}})
	got := d.Details["upstreams"]
	want := "fastcgi unix:/run/php/php8.2-fpm.sock; proxy http://127.0.0.1:8080; fastcgi 127.0.0.1:9000"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
