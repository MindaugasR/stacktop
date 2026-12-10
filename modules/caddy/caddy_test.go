package caddy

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

const accessLine1 = `{"level":"info","ts":1700000000.5,"logger":"http.log.access.log0","msg":"handled request","request":{"remote_ip":"10.0.0.1","client_ip":"203.0.113.7","method":"GET","host":"shop.test","uri":"/products/42?x=1"},"bytes_read":0,"duration":0.0123,"size":5120,"status":404}`

func TestParseAccess(t *testing.T) {
	e, ok := parseAccess(accessLine1)
	if !ok || e.Status != 404 || e.Method != "GET" || e.Path != "/products/42" || e.Remote != "203.0.113.7" || e.Bytes != 5120 ||
		!e.HasDur || e.Duration != 12300*time.Microsecond || e.Time.Unix() != 1700000000 {
		t.Errorf("%+v %v", e, ok)
	}
	for _, bad := range []string{"", "plain text", `{"level":"error","msg":"boom"}`, `{broken`} {
		if _, ok := parseAccess(bad); ok {
			t.Errorf("%q should not parse", bad)
		}
	}
	// no client_ip: fall back to remote_ip; no duration
	e, ok = parseAccess(`{"ts":1,"request":{"remote_ip":"10.0.0.1","method":"POST","uri":"/"},"size":0,"status":200}`)
	if !ok || e.Remote != "10.0.0.1" || e.HasDur {
		t.Errorf("%+v", e)
	}
}

func TestAccessLine(t *testing.T) {
	l := accessLine(accessLine1, time.Unix(1, 0))
	if l.Level != module.LevelWarn || !strings.Contains(l.Text, "203.0.113.7 GET shop.test/products/42?x=1 404") || !strings.HasSuffix(l.Text, "12ms") {
		t.Errorf("%+v", l)
	}
	if l := accessLine("odd", time.Unix(1, 0)); l.Text != "odd" {
		t.Errorf("%+v", l)
	}
}

func TestRuntimeLine(t *testing.T) {
	read := time.Unix(1, 0)
	l, skip := parseRuntimeLine(`{"level":"error","ts":1700000000,"logger":"http.log.error","msg":"dial failed","host":"api.test","status":502}`, read)
	if skip || l.Level != module.LevelError || l.Time.Unix() != 1700000000 ||
		l.Text != `http.log.error: dial failed host="api.test" status=502` {
		t.Errorf("%+v skip=%v", l, skip)
	}
	if _, skip := parseRuntimeLine(accessLine1, read); !skip {
		t.Error("access records belong to the access widgets")
	}
	if l, skip := parseRuntimeLine("2026/12/09 10:00:00.000 ERROR boom", read); skip || l.Text != "2026/12/09 10:00:00.000 ERROR boom" || !l.Time.Equal(read) {
		t.Errorf("%+v", l)
	}
}

func TestMetrics(t *testing.T) {
	body := `# HELP caddy_http_requests_in_flight x
# TYPE caddy_http_requests_in_flight gauge
caddy_http_requests_in_flight{handler="reverse_proxy",server="srv0"} 3
caddy_http_requests_in_flight{handler="file_server",server="srv0"} 1
caddy_http_request_duration_seconds_count{code="200",handler="x",method="GET",server="srv0"} 90
caddy_http_request_duration_seconds_count{code="502",handler="x",method="GET",server="srv0"} 10
caddy_http_request_duration_seconds_sum{code="200",handler="x",method="GET",server="srv0"} 4.5
caddy_http_request_duration_seconds_sum{code="502",handler="x",method="GET",server="srv0"} 0.5
process_resident_memory_bytes 6.4e+07
process_cpu_seconds_total 12.5
go_goroutines 140
process_open_fds 211
`
	m := summarize(parseMetrics(body))
	if !m.HasHTTP || m.Requests != 100 || m.DurSum != 5 || m.InFlight != 4 || m.RSS != 64e6 || m.CPUSeconds != 12.5 || m.Goroutines != 140 || m.OpenFDs != 211 {
		t.Errorf("%+v", m)
	}
	if m := summarize(parseMetrics("go_goroutines 5\n")); m.HasHTTP || m.HasProcess {
		t.Errorf("no http metrics expected: %+v", m)
	}
}

func TestParseSites(t *testing.T) {
	cfg := `{"srv0":{"listen":[":443"],"routes":[
	 {"match":[{"host":["shop.test"]}],"handle":[{"handler":"subroute","routes":[{"handle":[{"handler":"encode"},{"handler":"reverse_proxy"}]}]}]},
	 {"match":[{"host":["a.test","b.test"],"path":["/api/*"]}],"handle":[{"handler":"file_server"}]}]},
	 "srv1":{"listen":[":80"]}}`
	s, err := parseSites([]byte(cfg))
	if err != nil || len(s) != 4 {
		t.Fatalf("%v %+v", err, s)
	}
	if s[0].Host != "shop.test" || strings.Join(s[0].Handlers, ",") != "encode,reverse_proxy" || s[0].Listen != ":443" {
		t.Errorf("%+v", s[0])
	}
	if s[1].Host != "a.test" || s[1].Path != "/api/*" || s[0].Path != "" {
		t.Errorf("%+v", s[1])
	}
	if s[3].Server != "srv1" || s[3].Host != "-" {
		t.Errorf("%+v", s[3])
	}
}

func TestScanCaddyfile(t *testing.T) {
	i := scanCaddyfile("{\n\tadmin localhost:2020\n}\nexample.com {\n\tlog {\n\t\toutput file /var/log/caddy/a.log {\n\t\t\troll_size 10mb\n\t\t}\n\t}\n}\n")
	if i.admin != "http://localhost:2020" || i.logFile != "/var/log/caddy/a.log" || i.adminOff {
		t.Errorf("%+v", i)
	}
	if !scanCaddyfile("{\n admin off\n}").adminOff {
		t.Error("admin off")
	}
}

func TestDetect(t *testing.T) {
	d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"caddy"}})
	if !d.Found || d.Confidence != 0.9 || !strings.Contains(d.Hint, "stderr") || d.Details["admin"] != defaultAdmin {
		t.Errorf("%+v", d)
	}
	d = New().Detect(context.Background(), services.FakeEnv{Procs: []string{"caddy"}, Files: map[string]string{
		"/etc/caddy/Caddyfile": "x.test {\n log {\n output file /var/log/caddy/x.log\n }\n}\n"}})
	if d.Confidence != 1 || d.Details["access_log"] != "/var/log/caddy/x.log" || d.Hint != "" {
		t.Errorf("%+v", d)
	}
	if New().Detect(context.Background(), services.FakeEnv{Procs: []string{"sshd"}}).Found {
		t.Error("caddy is not installed")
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

func adminServer(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	hits := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/metrics":
			mu.Lock()
			hits++
			n := hits
			mu.Unlock()
			fmt.Fprintf(w, "caddy_http_request_duration_seconds_count{code=\"200\"} %d\ncaddy_http_request_duration_seconds_sum{code=\"200\"} %d\ncaddy_http_requests_in_flight 2\nprocess_resident_memory_bytes 6.4e+07\nprocess_cpu_seconds_total %d\ngo_goroutines 100\n", 100*n, n, n)
		case "/config/apps/http/servers":
			fmt.Fprint(w, `{"srv0":{"listen":[":443"],"routes":[{"match":[{"host":["shop.test"]}],"handle":[{"handler":"reverse_proxy"}]}]}}`)
		case "/reverse_proxy/upstreams":
			fmt.Fprint(w, `[{"address":"127.0.0.1:8000","num_requests":2,"fails":1}]`)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestPollerRates(t *testing.T) {
	srv := adminServer(t)
	defer srv.Close()
	clk := &services.FakeClock{T: time.Unix(1_700_000_000, 0)}
	svc := services.New(services.Options{Clock: clk})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{Emit: r, Services: svc, Log: module.NopLogger{}}
	p := &poller{rt: rt, c: newAdminClient(srv.URL), show: map[string]bool{}}
	for _, id := range adminWidgets {
		p.show[id] = true
	}
	p.tick(context.Background())
	clk.T = clk.T.Add(2 * time.Second)
	p.tick(context.Background())

	if d, _ := r.get(idRate); d.(module.SparklineData).Point != 50 {
		t.Errorf("rate %+v", d)
	}
	if d, _ := r.get(idLatency); d.(module.SparklineData).Point != 10 { // 1s per 100 requests
		t.Errorf("latency %+v", d)
	}
	if d, _ := r.get(idCPU); d.(module.SparklineData).Point != 50 { // 1 cpu-second in 2s
		t.Errorf("cpu %+v", d)
	}
	up, _ := r.get(idUpstreams)
	if row := up.(module.TableData).Rows[0]; row[0].Text != "127.0.0.1:8000" || row[2].Severity != module.SevWarn {
		t.Errorf("%+v", row)
	}
	st, _ := r.get(idStats)
	got := map[string]string{}
	for _, kv := range st.(module.StatData).Items {
		got[kv.Key] = kv.Value
	}
	if got["servers"] != "1" || got["sites"] != "1" || got["upstreams"] != "1 (1 failing)" || got["in flight"] != "2" {
		t.Errorf("%v", got)
	}
}

func TestAdminUnreachableWarns(t *testing.T) {
	srv := adminServer(t)
	url := srv.URL
	srv.Close()
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{Emit: r, Services: svc, Log: module.NopLogger{}}
	p := &poller{rt: rt, c: newAdminClient(url), show: map[string]bool{idStats: true}}
	p.tick(context.Background())
	if s := r.lastStatus(); s.State != module.Warn || !strings.Contains(s.Message, "not reachable") {
		t.Errorf("%+v", s)
	}
}

func TestStartFollowsLog(t *testing.T) {
	srv := adminServer(t)
	defer srv.Close()
	dir := t.TempDir()
	logp := dir + "/caddy.log"
	if err := os.WriteFile(logp, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{
		Config:  module.Config{"admin": srv.URL, "access_log": logp, "interval": "500ms"},
		Widgets: []string{idStats, "caddy.requests", idAccess, idErrors},
		Emit:    r, Services: svc, Log: module.NopLogger{},
	}
	m := New()
	m.tickEvery = 20 * time.Millisecond
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	f, err := os.OpenFile(logp, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprintln(f, accessLine1)
	fmt.Fprintln(f, `{"level":"error","ts":1700000001,"logger":"http.log.error","msg":"boom"}`)
	eventually(t, "requests table", func() bool {
		d, _ := r.get("caddy.requests")
		tb, ok := d.(module.TableData)
		return ok && len(tb.Rows) == 1 && tb.Rows[0][3].Text == "/products/42"
	})
	eventually(t, "access line", func() bool { _, n := r.get(idAccess); return n == 1 })
	eventually(t, "error line", func() bool {
		d, _ := r.get(idErrors)
		l, ok := d.(module.LogLine)
		return ok && l.Text == "http.log.error: boom"
	})
	eventually(t, "stats", func() bool { _, n := r.get(idStats); return n > 0 })
	if _, n := r.get(idErrors); n != 1 {
		t.Errorf("access record leaked into errors (%d)", n)
	}
}

func TestStartWithoutLogFileWarns(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{Widgets: []string{"caddy.requests"}, Emit: r, Services: svc, Log: module.NopLogger{}}
	m := New()
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	if s := r.lastStatus(); s.State != module.Warn || !strings.Contains(s.Message, "log file") {
		t.Errorf("%+v", s)
	}
}

func TestUpstreamsFromCaddyfile(t *testing.T) {
	info := scanCaddyfile(`
example.com {
	root * /var/www/public
	php_fastcgi unix//run/php/php8.2-fpm.sock
	reverse_proxy /api/* localhost:3000 localhost:3001
	reverse_proxy {$BACKEND}
	file_server
}
other.com {
	php_fastcgi 127.0.0.1:9000 {
		root /app
	}
}
`)
	var got []string
	for _, u := range info.upstream {
		got = append(got, u.Kind+" "+u.Target)
	}
	want := []string{"fastcgi unix:/run/php/php8.2-fpm.sock", "proxy localhost:3000", "proxy localhost:3001", "fastcgi 127.0.0.1:9000"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %v\nwant %v", got, want)
	}
}
