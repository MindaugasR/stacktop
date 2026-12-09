package supervisor

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func member(name, typ, val string) string {
	return fmt.Sprintf("<member><name>%s</name><value><%s>%s</%s></value></member>", name, typ, val, typ)
}

func procXML(name, group, state string, code int, pid int, start, now int, spawnerr, exit string, out, errf string) string {
	return "<value><struct>" + member("name", "string", name) + member("group", "string", group) +
		member("statename", "string", state) + member("state", "int", fmt.Sprint(code)) + member("pid", "int", fmt.Sprint(pid)) +
		member("start", "int", fmt.Sprint(start)) + member("now", "int", fmt.Sprint(now)) +
		member("spawnerr", "string", spawnerr) + member("exitstatus", "int", exit) +
		"<member><name>description</name><value>pid 1, uptime 0:00:05</value></member>" + // untyped string
		member("stdout_logfile", "string", out) + member("stderr_logfile", "string", errf) + "</struct></value>"
}

func response(inner string) string {
	return `<?xml version='1.0'?><methodResponse><params><param>` + inner + `</param></params></methodResponse>`
}

func TestParseResponse(t *testing.T) {
	body := response("<value><array><data>" +
		procXML("web", "web", "RUNNING", 20, 100, 1000, 1065, "", "0", "/x/out.log", "") +
		procXML("job", "job", "FATAL", 200, 0, 0, 1065, "can't find command", "0", "", "") +
		"</data></array></value>")
	v, err := parseResponse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	progs := toPrograms(v)
	if len(progs) != 2 || progs[0].Name != "job" || progs[1].Name != "web" { // sorted
		t.Fatalf("%+v", progs)
	}
	w := progs[1]
	if w.State != "RUNNING" || w.PID != 100 || w.Now-w.Start != 65 || w.Stdout != "/x/out.log" || !strings.HasPrefix(w.Desc, "pid 1") {
		t.Errorf("%+v", w)
	}
	if progs[0].SpawnErr != "can't find command" {
		t.Errorf("%+v", progs[0])
	}

	// scalars, struct, string
	v, err = parseResponse([]byte(response(`<value><struct>` + member("statecode", "int", "1") + member("statename", "string", "RUNNING") + `</struct></value>`)))
	if m, _ := v.(map[string]any); err != nil || m["statename"] != "RUNNING" || m["statecode"] != int64(1) {
		t.Errorf("%v %v", v, err)
	}
	if v, err := parseResponse([]byte(response("<value><string>4.2.5</string></value>"))); err != nil || v != "4.2.5" {
		t.Errorf("%v %v", v, err)
	}
	if v, err := parseResponse([]byte(response("<value><i4>812</i4></value>"))); err != nil || v != int64(812) {
		t.Errorf("%v %v", v, err)
	}

	_, err = parseResponse([]byte(`<methodResponse><fault><value><struct>` + member("faultCode", "int", "6") + member("faultString", "string", "SHUTDOWN_STATE") + `</struct></value></fault></methodResponse>`))
	if err == nil || !strings.Contains(err.Error(), "SHUTDOWN_STATE") {
		t.Errorf("%v", err)
	}
	if _, err := parseResponse([]byte("<html>")); err == nil {
		t.Error("garbage must fail")
	}
}

func TestParseConf(t *testing.T) {
	var c conf
	parseConf(`
[unix_http_server]
file=/var/run/supervisor.sock   ; the path to the socket file
chmod=0700
username = admin
password = s3cret

[supervisord]
logfile=/var/log/supervisor/supervisord.log ; main log
[include]
files = /etc/supervisor/conf.d/*.conf
`, &c)
	if c.target() != "unix:///var/run/supervisor.sock" || c.user != "admin" || c.pass != "s3cret" ||
		c.logfile != "/var/log/supervisor/supervisord.log" || len(c.includes) != 1 {
		t.Errorf("%+v", c)
	}
	c = conf{}
	parseConf("[inet_http_server]\nport=*:9001\n", &c)
	if c.target() != "127.0.0.1:9001" {
		t.Errorf("%q", c.target())
	}
	if (conf{}).target() != "" {
		t.Error("no server section means no target")
	}
}

func detect(env services.FakeEnv) module.Detection {
	return New().Detect(context.Background(), env)
}

func TestDetect(t *testing.T) {
	d := detect(services.FakeEnv{Procs: []string{"supervisord"}, Files: map[string]string{
		"/etc/supervisor/supervisord.conf": "[unix_http_server]\nfile=/run/sv.sock\nusername=u\npassword=p\n[include]\nfiles=conf.d/*.conf\n",
		"/etc/supervisor/conf.d/x.conf":    "[supervisord]\nlogfile=/srv/sv.log\n",
	}})
	if !d.Found || d.Confidence != 1 || d.Details["url"] != "unix:///run/sv.sock" || d.Details["username"] != "u" ||
		d.Details["supervisord_log"] != "/srv/sv.log" || d.Hint != "" {
		t.Errorf("%+v", d)
	}
	if _, leaked := d.Details["password"]; leaked {
		t.Error("the password must not be put in the detection details")
	}
	d = detect(services.FakeEnv{Procs: []string{"supervisord"}, Files: map[string]string{"/etc/supervisord.conf": "[supervisord]\n"}})
	if !strings.Contains(d.Hint, "RPC interface is off") || d.Details["url"] != defaultSocket {
		t.Errorf("%+v", d)
	}
	if d := detect(services.FakeEnv{Procs: []string{"sshd"}}); d.Found {
		t.Error("supervisor is not installed")
	}
	if d := detect(services.FakeEnv{Files: map[string]string{"/etc/supervisord.conf": ""}}); d.Confidence != 0.7 {
		t.Errorf("%+v", d)
	}
}

func TestEventLines(t *testing.T) {
	read := time.Unix(1, 0)
	for _, c := range []struct {
		line string
		lvl  module.Level
		text string
	}{
		{"2026-12-09 10:14:02,123 INFO spawned: 'web' with pid 12", module.LevelInfo, "spawned: 'web' with pid 12"},
		{"2026-12-09 10:14:02,123 INFO gave up: web entered FATAL state, too many start retries too quickly", module.LevelError, "gave up: web entered FATAL state, too many start retries too quickly"},
		{"2026-12-09 10:14:02,123 WARN received SIGTERM", module.LevelWarn, "received SIGTERM"},
		{"2026-12-09 10:14:02,123 CRIT Server 'x' running without any HTTP authentication", module.LevelError, "Server 'x' running without any HTTP authentication"},
	} {
		l := parseEventLine(c.line, read)
		if l.Level != c.lvl || l.Text != c.text || l.Time.Year() != 2026 {
			t.Errorf("%q -> %+v", c.line, l)
		}
	}
	if l := parseEventLine("odd", read); l.Text != "odd" || !l.Time.Equal(read) {
		t.Errorf("%+v", l)
	}
}

func TestProblemsAndSeverities(t *testing.T) {
	progs := []program{
		{Name: "a", Group: "a", State: "RUNNING"},
		{Name: "b", Group: "b", State: "FATAL", SpawnErr: "nope", Start: 10, Now: 70},
		{Name: "c", Group: "c", State: "EXITED", Exit: 0},
		{Name: "d", Group: "d", State: "EXITED", Exit: 2},
		{Name: "e", Group: "grp", State: "BACKOFF"},
	}
	tb := problemsTable(progs)
	var names []string
	for _, r := range tb.Rows {
		names = append(names, r[0].Text)
	}
	if strings.Join(names, ",") != "b,d,grp:e" {
		t.Errorf("%v", names)
	}
	if tb.Rows[0][1].Severity != module.SevError || tb.Rows[0][3].Text != "nope" || tb.Rows[0][2].Text != "1m0s ago" {
		t.Errorf("%+v", tb.Rows[0])
	}
}

// ---- module against a fake supervisord ----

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

type fake struct {
	mu    sync.Mutex
	pid   int
	calls []string
	out   string
}

func (f *fake) handler(w http.ResponseWriter, r *http.Request) {
	if u, p, ok := r.BasicAuth(); !ok || u != "u" || p != "p" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	buf := make([]byte, 4096)
	n, _ := r.Body.Read(buf)
	req := string(buf[:n])
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case strings.Contains(req, "getAllProcessInfo"):
		f.calls = append(f.calls, "all")
		fmt.Fprint(w, response("<value><array><data>"+
			procXML("web", "web", "RUNNING", 20, f.pid, 1000, 1125, "", "0", f.out, "")+
			procXML("job", "job", "FATAL", 200, 0, 0, 1125, "can't find command", "0", "", "")+
			"</data></array></value>"))
	case strings.Contains(req, "getSupervisorVersion"):
		fmt.Fprint(w, response("<value><string>4.2.5</string></value>"))
	case strings.Contains(req, "getState"):
		fmt.Fprint(w, response("<value><struct>"+member("statecode", "int", "1")+member("statename", "string", "RUNNING")+"</struct></value>"))
	case strings.Contains(req, "getPID"):
		fmt.Fprint(w, response("<value><int>812</int></value>"))
	default:
		f.calls = append(f.calls, "?"+req)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func TestStartOverHTTP(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "web-out.log")
	if err := os.WriteFile(out, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fake{pid: 100, out: out}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()

	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{
		Config:  module.Config{"url": srv.URL, "username": "u", "password": "p", "interval": "500ms"},
		Widgets: []string{idStats, idProcesses, idHealth, idProblems, idLogs},
		Emit:    r, Services: svc, Log: module.NopLogger{},
	}
	m := New()
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()

	eventually(t, "processes", func() bool { _, n := r.get(idProcesses); return n > 0 })
	d, _ := r.get(idProcesses)
	tb := d.(module.TableData)
	if len(tb.Rows) != 2 || tb.Rows[0][0].Text != "job" || tb.Rows[0][1].Severity != module.SevError || tb.Rows[0][5].Text != "can't find command" {
		t.Fatalf("%+v", tb.Rows)
	}
	if row := tb.Rows[1]; row[0].Text != "web" || row[2].Text != "100" || row[3].Text != "2m5s" || row[1].Severity != module.SevOK {
		t.Errorf("%+v", row)
	}
	if g, _ := r.get(idHealth); g.(module.GaugeData).Label != "1 / 2 running" || g.(module.GaugeData).Severity != module.SevWarn {
		t.Errorf("%+v", g)
	}
	st, _ := r.get(idStats)
	got := map[string]string{}
	for _, kv := range st.(module.StatData).Items {
		got[kv.Key] = kv.Value
	}
	if got["version"] != "4.2.5" || got["state"] != "RUNNING" || got["pid"] != "812" || got["running"] != "1" || got["fatal"] != "1" {
		t.Errorf("%v", got)
	}
	if p, _ := r.get(idProblems); len(p.(module.TableData).Rows) != 1 {
		t.Errorf("%+v", p)
	}

	// program logs are followed from the file the program reports
	eventually(t, "log tail", func() bool {
		fh, _ := os.OpenFile(out, os.O_APPEND|os.O_WRONLY, 0o600)
		fmt.Fprintln(fh, "hello from web")
		fh.Close()
		d, _ := r.get(idLogs)
		l, ok := d.(module.LogLine)
		return ok && l.Text == "hello from web" && l.Source == "web.out"
	})

	// a new pid means a restart
	f.mu.Lock()
	f.pid = 200
	f.mu.Unlock()
	eventually(t, "restart counted", func() bool {
		d, _ := r.get(idProcesses)
		rows := d.(module.TableData).Rows
		return len(rows) == 2 && rows[1][4].Text == "1"
	})
	if s := r.lastStatus(); s.State != module.OK {
		t.Errorf("%+v", s)
	}
}

func TestUnixSocketAndErrors(t *testing.T) {
	dir, err := os.MkdirTemp("", "svsock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("unix sockets unavailable:", err)
	}
	f := &fake{pid: 1}
	srv := &http.Server{Handler: http.HandlerFunc(f.handler)}
	go srv.Serve(l) //nolint:errcheck
	defer srv.Close()

	c := newRPCClient("unix://"+sock, "u", "p")
	v, err := c.call(context.Background(), "supervisor.getSupervisorVersion")
	if err != nil || v != "4.2.5" {
		t.Errorf("%v %v", v, err)
	}
	if _, err := newRPCClient("unix://"+sock, "u", "wrong").call(context.Background(), "supervisor.getState"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("%v", err)
	}

	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	p := &poller{rt: module.Runtime{Emit: r, Services: svc, Log: module.NopLogger{}}, c: newRPCClient("unix://"+dir+"/missing.sock", "", ""),
		show: map[string]bool{idProcesses: true}, tails: map[string]context.CancelFunc{}, restarts: map[string]int{}, pids: map[string]int64{}}
	p.tick(context.Background())
	if s := r.lastStatus(); s.State != module.Warn || !strings.Contains(s.Message, "cannot connect to supervisord") {
		t.Errorf("%+v", s)
	}
}

func TestPasswordFromConf(t *testing.T) {
	p := filepath.Join(t.TempDir(), "supervisord.conf")
	if err := os.WriteFile(p, []byte("[unix_http_server]\nfile=/x\nusername=u\npassword=pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := passwordFromConf(p, "u"); got != "pw" {
		t.Errorf("%q", got)
	}
	if passwordFromConf(p, "other") != "" || passwordFromConf("/nonexistent", "u") != "" || passwordFromConf("", "u") != "" {
		t.Error("only the matching user's password is read")
	}
}

func TestEventsLogWarnsWhenMissing(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{Config: module.Config{"supervisord_log": "/nonexistent/sv.log"}, Widgets: []string{idEvents}, Emit: r, Services: svc, Log: module.NopLogger{}}
	m := New()
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	if s := r.lastStatus(); s.State != module.Warn || !strings.Contains(s.Message, "not found") {
		t.Errorf("%+v", s)
	}
}
