package phpfpm

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type recorder struct {
	mu       sync.Mutex
	emits    map[string][]module.WidgetData
	statuses []module.ModuleStatus
	controls map[string]module.ControlState
	cleared  int
}

func newRecorder() *recorder {
	return &recorder{emits: map[string][]module.WidgetData{}, controls: map[string]module.ControlState{}}
}
func (r *recorder) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.emits[id] = append(r.emits[id], d)
}
func (r *recorder) Status(s module.ModuleStatus) {
	r.mu.Lock()
	r.statuses = append(r.statuses, s)
	r.mu.Unlock()
}
func (r *recorder) Control(w, c string, st module.ControlState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.controls[w+"/"+c] = st
}
func (r *recorder) Clear(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleared++
	delete(r.emits, id)
}
func (r *recorder) last(id string) module.WidgetData {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.emits[id]; len(l) > 0 {
		return l[len(l)-1]
	}
	return nil
}
func (r *recorder) count(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.emits[id])
}
func (r *recorder) control(w, c string) module.ControlState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.controls[w+"/"+c]
}
func (r *recorder) status() module.ModuleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.statuses) == 0 {
		return module.ModuleStatus{Message: "(none)"}
	}
	return r.statuses[len(r.statuses)-1]
}

func eventually(t *testing.T, cond func() bool, what string) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

func fixture(t *testing.T, name string) []byte {
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "phpfpm", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// ---- a fake FPM: speaks just enough FastCGI to answer one status request ----

type fakeFPM struct {
	listen   string
	body     []byte
	status   string // CGI Status header, "" for 200
	stderr   string
	requests atomic.Int64
	mu       sync.Mutex
	params   map[string]string
}

func (f *fakeFPM) setBody(b []byte) {
	f.mu.Lock()
	f.body = b
	f.mu.Unlock()
}

func newFakeFPM(t *testing.T, body []byte) *fakeFPM {
	f := &fakeFPM{listen: filepath.Join(t.TempDir(), "fpm.sock"), body: body}
	ln, err := net.Listen("unix", f.listen)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func readRec(r io.Reader) (typ uint8, body []byte, err error) {
	var h [8]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	body = make([]byte, int(binary.BigEndian.Uint16(h[4:6]))+int(h[6]))
	_, err = io.ReadFull(r, body)
	return h[1], body[:binary.BigEndian.Uint16(h[4:6])], err
}

func decodeParams(b []byte) map[string]string {
	out := map[string]string{}
	rd := func() int {
		n := int(b[0])
		if n&0x80 == 0 {
			b = b[1:]
			return n
		}
		n = int(binary.BigEndian.Uint32(b) &^ (1 << 31))
		b = b[4:]
		return n
	}
	for len(b) > 0 {
		kl, vl := rd(), rd()
		out[string(b[:kl])] = string(b[kl : kl+vl])
		b = b[kl+vl:]
	}
	return out
}

func (f *fakeFPM) serve(c net.Conn) {
	defer c.Close()
	var params []byte
	for {
		typ, body, err := readRec(c)
		if err != nil {
			return
		}
		switch typ {
		case fcgiParams:
			params = append(params, body...)
		case fcgiStdin:
			if len(body) == 0 {
				f.requests.Add(1)
				f.mu.Lock()
				f.params = decodeParams(params)
				f.mu.Unlock()
				head := "Content-type: application/json\r\n"
				if f.status != "" {
					head = "Status: " + f.status + "\r\n" + head
				}
				f.mu.Lock()
				out := append([]byte(head+"\r\n"), f.body...)
				f.mu.Unlock()
				if f.stderr != "" {
					writeRecord(c, fcgiStderr, []byte(f.stderr))
				}
				writeRecord(c, fcgiStdout, out)
				writeRecord(c, fcgiEndRequest, make([]byte, 8))
				return
			}
		}
	}
}

func (f *fakeFPM) param(k string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.params[k]
}

func start(t *testing.T, cfg module.Config, widgets ...string) (*Module, *recorder) {
	svc := services.New(services.Options{})
	t.Cleanup(func() { svc.Close() })
	rec := newRecorder()
	m := New()
	cfg["interval"] = "500ms"
	if err := m.Start(context.Background(), module.Runtime{Config: cfg, Widgets: widgets, Emit: rec, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Stop() })
	return m, rec
}

// ---- pool files and detection ----

func TestParsePools(t *testing.T) {
	ps := parsePools("/etc/php/8.1/fpm/pool.d/www.conf", fixture(t, "www.conf"))
	if len(ps) != 1 {
		t.Fatalf("%+v", ps)
	}
	p := ps[0]
	if p.Name != "www" || p.Label != "php8.1/www" || p.Listen != "/run/php/php8.1-fpm.sock" || p.StatusPath != "/status" ||
		p.MaxChildren != 12 || p.SlowLog != "/var/log/php8.1-fpm-www.slow.log" {
		t.Errorf("%+v", p)
	}
	ps = parsePools("/usr/local/etc/php-fpm.d/pools.conf", fixture(t, "pools.conf"))
	if len(ps) != 2 || ps[0].Name != "app" || ps[0].Listen != "127.0.0.1:9001" || ps[0].StatusPath != "" ||
		ps[1].Listen != "[::1]:9002" || ps[1].StatusPath != "/fpm-status" || ps[1].MaxChildren != 20 || ps[1].Label != "api" {
		t.Errorf("%+v", ps)
	}
}

func TestDetect(t *testing.T) {
	files := map[string]string{"/etc/php/8.1/fpm/pool.d/www.conf": string(fixture(t, "www.conf"))}
	d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"nginx", "php-fpm8.1"}, Files: files})
	if !d.Found || d.Hint != "" {
		t.Fatalf("%+v", d)
	}
	pools, err := decodePools(d.Details["pools"])
	if err != nil || len(pools) != 1 || pools[0].Label != "php8.1/www" {
		t.Errorf("%+v %v", pools, err)
	}

	// running, but the status page is off: found, with a hint that names the file
	files = map[string]string{"/etc/php/8.1/fpm/pool.d/www.conf": "[www]\nlisten = /run/php/x.sock\n"}
	d = New().Detect(context.Background(), services.FakeEnv{Procs: []string{"php-fpm8.1"}, Files: files})
	if !d.Found || !strings.Contains(d.Hint, "pm.status_path") || !strings.Contains(d.Hint, "www.conf") || d.Details["pools"] != "" || d.Details["hint"] != d.Hint {
		t.Errorf("%+v", d)
	}

	if d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"nginx"}, Files: files}); d.Found {
		t.Errorf("no php-fpm process: %+v", d)
	}
	if d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"php-fpm"}}); !d.Found || !strings.Contains(d.Hint, "status page") {
		t.Errorf("no pool files at all: %+v", d)
	}
}

// ---- FastCGI ----

func TestEncodeParamsAndSplitListen(t *testing.T) {
	long := strings.Repeat("x", 300)
	got := decodeParams(encodeParams([][2]string{{"A", "1"}, {"LONG", long}, {"EMPTY", ""}}))
	if got["A"] != "1" || got["LONG"] != long || got["EMPTY"] != "" || len(got) != 3 {
		t.Errorf("%v", got)
	}
	for in, want := range map[string][2]string{
		"/run/php/x.sock": {"unix", "/run/php/x.sock"}, "127.0.0.1:9000": {"tcp", "127.0.0.1:9000"}, "9000": {"tcp", "127.0.0.1:9000"},
		":9000": {"tcp", "127.0.0.1:9000"}, "[::]:9000": {"tcp", "[::1]:9000"}, "[::1]:9002": {"tcp", "[::1]:9002"},
		"*:9000": {"tcp", "127.0.0.1:9000"}, "0.0.0.0:9000": {"tcp", "127.0.0.1:9000"},
	} {
		if n, a := splitListen(in); n != want[0] || a != want[1] {
			t.Errorf("%q -> %s %s, want %v", in, n, a, want)
		}
	}
}

func TestSplitResponse(t *testing.T) {
	body, err := splitResponse([]byte("Content-type: text/plain\r\n\r\nhello"), "")
	if err != nil || string(body) != "hello" {
		t.Errorf("%q %v", body, err)
	}
	if _, err := splitResponse([]byte("Status: 404 Not Found\r\nContent-type: text/plain\r\n\r\nFile not found.\n"), "Primary script unknown"); err == nil ||
		!strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "File not found") || !strings.Contains(err.Error(), "Primary script unknown") {
		t.Errorf("%v", err)
	}
	if body, err := splitResponse([]byte("no headers"), ""); err != nil || string(body) != "no headers" {
		t.Errorf("%q %v", body, err)
	}
}

func TestLargeRecordsAreSplit(t *testing.T) {
	var buf bytes.Buffer
	if err := writeRecord(&buf, fcgiParams, make([]byte, 70000)); err != nil {
		t.Fatal(err)
	}
	n := 0
	for buf.Len() > 0 {
		_, body, err := readRec(&buf)
		if err != nil {
			t.Fatal(err)
		}
		n += len(body)
	}
	if n != 70000 {
		t.Errorf("%d bytes survived", n)
	}
}

// ---- the module ----

func poolCfg(f *fakeFPM) module.Config {
	return module.Config{"pools": encodePools([]pool{{Name: "www", Label: "php8.1/www", Listen: f.listen, StatusPath: "/status", MaxChildren: 5}})}
}

func kv(d module.WidgetData) map[string]module.KV {
	m := map[string]module.KV{}
	for _, i := range d.(module.StatData).Items {
		m[i.Key] = i
	}
	return m
}

func TestPoolAndWorkers(t *testing.T) {
	f := newFakeFPM(t, fixture(t, "status_full.json"))
	_, rec := start(t, poolCfg(f), idPool, idWorkers)
	eventually(t, func() bool { return rec.count(idPool) >= 2 && rec.count(idWorkers) >= 1 }, "two polls")
	if q := f.param("QUERY_STRING"); q != "json&full" || f.param("SCRIPT_NAME") != "/status" || f.param("REQUEST_METHOD") != "GET" {
		t.Errorf("request: %q %q", q, f.param("SCRIPT_NAME"))
	}
	s := kv(rec.last(idPool))
	if s["pool"].Value != "www (dynamic)" || s["uptime"].Value != "1d 2h 2m" || !strings.HasPrefix(s["requests"].Value, "15421  (") ||
		s["workers"].Value != "2 active, 3 idle, 5 total of 5" || s["workers"].Severity != module.SevNone {
		t.Errorf("%+v", s)
	}
	// 3 idle + 2 active = 5 total; active (2) < max (5): not saturated. The fixture queues requests though:
	if s["listen queue"].Value != "2 (max 9)" || s["listen queue"].Severity != module.SevError || s["children limit hit"].Severity != module.SevWarn {
		t.Errorf("%+v", s)
	}
	td := rec.last(idWorkers).(module.TableData)
	if len(td.Rows) != 3 || td.Rows[0][0].Text != "4242" || td.Rows[0][1].Text != "Running" || td.Rows[0][3].Text != "2.4s" ||
		td.Rows[0][6].Text != "GET /report?id=7" || td.Rows[0][5].Text != "4.0M" {
		t.Errorf("%+v", td.Rows)
	}
	if td.Rows[1][0].Text == "4244" && td.Rows[2][0].Text == "4243" {
		t.Error("equal durations/idle workers: the slower last request first")
	}
}

func TestWorkersTableOnlyEmittedWhenVisible(t *testing.T) {
	f := newFakeFPM(t, fixture(t, "status_full.json"))
	_, rec := start(t, poolCfg(f), idPool)
	eventually(t, func() bool { return rec.count(idPool) >= 1 }, "poll")
	if rec.count(idWorkers) != 0 {
		t.Error("the workers table is only emitted while its widget is visible")
	}
}

func TestSaturationAndRates(t *testing.T) {
	body := `{"pool":"www","process manager":"static","start since":5,"accepted conn":100,"listen queue":0,"max listen queue":0,"idle processes":0,"active processes":5,"total processes":5,"max active processes":5,"max children reached":0,"slow requests":0}`
	f := newFakeFPM(t, []byte(body))
	_, rec := start(t, poolCfg(f), idPool)
	eventually(t, func() bool { return rec.count(idPool) >= 1 }, "poll")
	s := kv(rec.last(idPool))
	if s["workers"].Severity != module.SevError {
		t.Errorf("all workers busy = at the limit: %+v", s["workers"])
	}
	f.setBody([]byte(strings.Replace(body, `"accepted conn":100`, `"accepted conn":600`, 1)))
	eventually(t, func() bool {
		v := kv(rec.last(idPool))["requests"].Value
		return strings.HasPrefix(v, "600") && !strings.HasSuffix(v, "(0.0/s)")
	}, "rate computed from the counter delta")
}

func TestSelectPool(t *testing.T) {
	a := newFakeFPM(t, []byte(`{"pool":"alpha","process manager":"dynamic","accepted conn":1}`))
	b := newFakeFPM(t, []byte(`{"pool":"beta","process manager":"ondemand","accepted conn":2}`))
	cfg := module.Config{"pools": encodePools([]pool{
		{Name: "alpha", Label: "php8.1/alpha", Listen: a.listen, StatusPath: "/status"},
		{Name: "beta", Label: "php8.2/beta", Listen: b.listen, StatusPath: "/status"},
	})}
	m, rec := start(t, cfg, idPool)
	eventually(t, func() bool { return rec.count(idPool) >= 1 }, "first pool")
	if st := rec.control(idPool, ctlPool); st.Value != "php8.1/alpha" || !slices.Equal(st.Options, []string{"php8.1/alpha", "php8.2/beta"}) {
		t.Errorf("%+v", st)
	}
	m.Control(module.ControlEvent{Widget: idPool, Control: ctlPool, Value: "php8.2/beta"})
	eventually(t, func() bool { return kv(rec.last(idPool))["pool"].Value == "beta (ondemand)" }, "second pool")
	if rec.control(idPool, ctlPool).Value != "php8.2/beta" {
		t.Errorf("%+v", rec.control(idPool, ctlPool))
	}
}

func TestErrorsBecomeHints(t *testing.T) {
	// status page disabled: the pool answers 404
	f := newFakeFPM(t, []byte("File not found.\n"))
	f.status, f.stderr = "404 Not Found", "Primary script unknown"
	_, rec := start(t, poolCfg(f), idPool)
	eventually(t, func() bool { return rec.status().State == module.Warn }, "warn")
	if msg := rec.status().Message; !strings.Contains(msg, "pm.status_path = /status") || !strings.Contains(msg, "reloaded") {
		t.Errorf("%q", msg)
	}

	// nothing listens
	cfg := module.Config{"pools": encodePools([]pool{{Name: "www", Label: "www", Listen: "/nonexistent/fpm.sock", StatusPath: "/status"}})}
	_, rec = start(t, cfg, idPool)
	eventually(t, func() bool { return rec.status().State == module.Warn }, "warn")
	if msg := rec.status().Message; !strings.Contains(msg, "not found") {
		t.Errorf("%q", msg)
	}
	if msg := describe(pool{Listen: "/run/php/x.sock"}, &net.OpError{Err: fs.ErrPermission}); !strings.Contains(msg, "www-data") || !strings.Contains(msg, "permission denied") {
		t.Errorf("permission hint: %q", msg)
	}
	if msg := describe(pool{Listen: "x"}, errors.New("other")); !strings.Contains(msg, "other") {
		t.Errorf("%q", msg)
	}
}

func TestNoPoolShowsDetectionHint(t *testing.T) {
	rec := newRecorder()
	m := New()
	err := m.Start(context.Background(), module.Runtime{Config: module.Config{"hint": "enable pm.status_path in /etc/x.conf"}, Widgets: []string{idPool}, Emit: rec, Log: module.NopLogger{}})
	if err != nil {
		t.Fatal(err)
	}
	if st := rec.status(); st.State != module.Warn || !strings.Contains(st.Message, "pm.status_path") {
		t.Errorf("%+v", st)
	}
	m.Stop()
}

func TestUserCanPointAtAPool(t *testing.T) {
	f := newFakeFPM(t, []byte(`{"pool":"mine","process manager":"static","accepted conn":3}`))
	_, rec := start(t, module.Config{"listen": f.listen, "status_path": "/fpm-status", "max_children": 8}, idPool)
	eventually(t, func() bool { return rec.count(idPool) >= 1 }, "poll")
	if f.param("SCRIPT_NAME") != "/fpm-status" {
		t.Errorf("status_path ignored: %q", f.param("SCRIPT_NAME"))
	}
	if st := rec.control(idPool, ctlPool); st.Value != "custom" {
		t.Errorf("%+v", st)
	}
}

// ---- slow log ----

func TestSlowEntryAssembly(t *testing.T) {
	var e slowEntry
	var got []module.LogLine
	for _, l := range strings.Split(string(fixture(t, "slow.log")), "\n") {
		if line, ok := e.feed(l, "www"); ok {
			got = append(got, line)
		}
	}
	if len(got) != 2 {
		t.Fatalf("%d entries: %+v", len(got), got)
	}
	l := got[0]
	if l.Source != "www" || l.Level != module.LevelWarn || l.Time.Year() != 2026 || l.Time.Minute() != 11 ||
		!strings.HasPrefix(l.Text, "/var/www/app/public/index.php (pid 4242): sleep() /var/www/app/src/Report.php:88  <-  build()") ||
		!strings.HasSuffix(l.Text, "handle() /var/www/app/public/index.php:12") {
		t.Errorf("%+v", l)
	}
	if !strings.Contains(got[1].Text, "curl_exec()") {
		t.Errorf("%+v", got[1])
	}
	// the tail of a log starts mid-record: lines before the first header are ignored
	var e2 slowEntry
	if _, ok := e2.feed("[0x00007f] foo() /x.php:1", "www"); ok {
		t.Error("an orphan frame is not an entry")
	}
}

func TestSlowLogFollowedWhileVisible(t *testing.T) {
	f := newFakeFPM(t, []byte(`{"pool":"www","process manager":"dynamic","accepted conn":1}`))
	slow := filepath.Join(t.TempDir(), "slow.log")
	if err := os.WriteFile(slow, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := module.Config{"pools": encodePools([]pool{{Name: "www", Label: "www", Listen: f.listen, StatusPath: "/status", SlowLog: slow}})}
	_, rec := start(t, cfg, idPool, idSlow)
	eventually(t, func() bool { return rec.count(idPool) >= 1 }, "poll")
	time.Sleep(200 * time.Millisecond) // let the tailer settle at the end of the empty file
	fh, _ := os.OpenFile(slow, os.O_APPEND|os.O_WRONLY, 0)
	fh.Write(fixture(t, "slow.log"))
	fh.Close()
	eventually(t, func() bool { return rec.count(idSlow) >= 2 }, "slow log entries")
	if l := rec.last(idSlow).(module.LogLine); !strings.Contains(l.Text, "curl_exec()") {
		t.Errorf("%+v", l)
	}
}

func TestPoolWithoutSlowlogSaysSo(t *testing.T) {
	f := newFakeFPM(t, []byte(`{"pool":"www","process manager":"dynamic","accepted conn":1}`))
	_, rec := start(t, poolCfg(f), idPool, idSlow)
	eventually(t, func() bool { return rec.count(idSlow) >= 1 }, "explanation")
	if l := rec.last(idSlow).(module.LogLine); !strings.Contains(l.Text, "request_slowlog_timeout") {
		t.Errorf("%+v", l)
	}
}

func TestStopDoesNotLeakOrHang(t *testing.T) {
	f := newFakeFPM(t, fixture(t, "status_full.json"))
	m, rec := start(t, poolCfg(f), idPool, idWorkers, idSlow)
	eventually(t, func() bool { return rec.count(idPool) >= 2 }, "polls")
	done := make(chan struct{})
	go func() { m.Stop(); m.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop hangs")
	}
}

func TestMicrosAndHumanSeconds(t *testing.T) {
	if micros(900) != "900µs" || micros(12_000) != "12ms" || micros(2_400_000) != "2.4s" {
		t.Error("micros")
	}
	if humanSeconds(93720) != "1d 2h 2m" || humanSeconds(3700) != "1h 1m" || humanSeconds(75) != "1m 15s" {
		t.Error("humanSeconds")
	}
}

// ---- access and error logs ----

func TestParseAccess(t *testing.T) {
	l := parseAccess(`10.0.0.1 -  09/Dec/2026:18:21:14 +0000 "GET /index.php" 502`, "www")
	if l.Level != module.LevelError || l.Source != "www" {
		t.Errorf("%+v", l)
	}
	l = parseAccess(`127.0.0.1 - [09/Dec/2026:18:21:14 +0000] "GET /x.php" 404 12ms`, "www")
	if l.Level != module.LevelWarn || l.Time.Year() != 2026 || strings.Contains(l.Text, "[09/Dec") {
		t.Errorf("%+v", l)
	}
	if l := parseAccess(`127.0.0.1 - [09/Dec/2026:18:21:14 +0000] "GET /x.php" 200`, "w"); l.Level != module.LevelInfo {
		t.Errorf("%+v", l)
	}
	if l := parseAccess(`custom format line`, "w"); l.Level != module.LevelInfo || l.Text != "custom format line" {
		t.Errorf("%+v", l)
	}
}

func TestParseError(t *testing.T) {
	cases := []struct {
		in    string
		level module.Level
	}{
		{"[09-Dec-2026 18:21:14] WARNING: [pool www] server reached pm.max_children setting (4)", module.LevelWarn},
		{"[09-Dec-2026 18:21:14] ERROR: unable to bind listening socket", module.LevelError},
		{"[09-Dec-2026 18:21:14] NOTICE: ready to handle connections", module.LevelInfo},
		{"[09-Dec-2026 18:21:14 UTC] PHP Fatal error:  Uncaught Exception in /x.php:3", module.LevelError},
		{"[09-Dec-2026 18:21:14 UTC] PHP Warning:  Undefined variable $a", module.LevelWarn},
		{"[09-Dec-2026 18:21:14 UTC] PHP Deprecated:  foo", module.LevelInfo},
	}
	for _, c := range cases {
		l := parseError(c.in, "www")
		if l.Level != c.level || l.Time.Year() != 2026 || strings.HasPrefix(l.Text, "[") {
			t.Errorf("%q -> %+v", c.in, l)
		}
	}
}

func TestPoolLogPathsAndGlobalErrorLog(t *testing.T) {
	conf := "[www]\nlisten = /x.sock\npm.status_path = /status\naccess.log = /var/log/$pool.access.log\n"
	ps := parsePools("/etc/php/8.1/fpm/pool.d/www.conf", []byte(conf))
	if ps[0].AccessLog != "/var/log/www.access.log" || ps[0].ErrorLog != "" {
		t.Errorf("%+v", ps[0])
	}
	if got := parseGlobalErrorLog([]byte("[global]\npid = /run/x.pid\nerror_log = /var/log/php8.1-fpm.log ; c\n")); got != "/var/log/php8.1-fpm.log" {
		t.Errorf("%q", got)
	}
	if parseGlobalErrorLog([]byte("[global]\nerror_log = syslog\n")) != "" || parseGlobalErrorLog([]byte("error_log = /x\n")) != "" {
		t.Error("syslog and non-global are not files")
	}
	files := map[string]string{"/etc/php/8.1/fpm/pool.d/www.conf": conf, "/etc/php/8.1/fpm/php-fpm.conf": "[global]\nerror_log = /var/log/php8.1-fpm.log\n"}
	d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"php-fpm8.1"}, Files: files})
	pools, _ := decodePools(d.Details["pools"])
	if len(pools) != 1 || pools[0].ErrorLog != "/var/log/php8.1-fpm.log" {
		t.Errorf("%+v", pools)
	}
}

func TestAccessAndErrorLogsFollowed(t *testing.T) {
	f := newFakeFPM(t, []byte(`{"pool":"www","process manager":"dynamic","accepted conn":1}`))
	dir := t.TempDir()
	acc, errl := filepath.Join(dir, "access.log"), filepath.Join(dir, "error.log")
	os.WriteFile(acc, nil, 0o644)
	os.WriteFile(errl, nil, 0o644)
	cfg := module.Config{"pools": encodePools([]pool{{Name: "www", Label: "www", Listen: f.listen, StatusPath: "/status", AccessLog: acc, ErrorLog: errl}})}
	_, rec := start(t, cfg, idPool, idAccess, idErrors)
	eventually(t, func() bool { return rec.count(idPool) >= 1 }, "poll")
	time.Sleep(200 * time.Millisecond)
	os.WriteFile(acc, []byte("1.2.3.4 - [09/Dec/2026:18:21:14 +0000] \"GET /a\" 500\n"), 0o644)
	os.WriteFile(errl, []byte("[09-Dec-2026 18:21:14] ERROR: boom\n"), 0o644)
	eventually(t, func() bool { return rec.count(idAccess) >= 1 && rec.count(idErrors) >= 1 }, "log lines")
	if l := rec.last(idAccess).(module.LogLine); l.Level != module.LevelError {
		t.Errorf("%+v", l)
	}
	if l := rec.last(idErrors).(module.LogLine); l.Level != module.LevelError || l.Text != "ERROR: boom" {
		t.Errorf("%+v", l)
	}
}

func TestMissingLogsSaySo(t *testing.T) {
	f := newFakeFPM(t, []byte(`{"pool":"www","process manager":"dynamic","accepted conn":1}`))
	_, rec := start(t, poolCfg(f), idPool, idAccess, idErrors)
	eventually(t, func() bool { return rec.count(idAccess) >= 1 && rec.count(idErrors) >= 1 }, "explanations")
	if l := rec.last(idAccess).(module.LogLine); !strings.Contains(l.Text, "access.log") {
		t.Errorf("%+v", l)
	}
}

func TestStatusPollFilter(t *testing.T) {
	skip := statusPoll("/status")
	for _, l := range []string{`1 - "GET /status" 200`, `1 - "GET /status?json&full" 200`} {
		if !skip(l) {
			t.Errorf("%q should be skipped", l)
		}
	}
	for _, l := range []string{`1 - "GET /statusx" 200`, `1 - "GET /app?u=/status" 200`, `1 - "GET /slow.php" 200`} {
		if skip(l) {
			t.Errorf("%q should be kept", l)
		}
	}
}

// ---- graphs, pools table, top ----

func TestGraphsAndPoolsTable(t *testing.T) {
	body := `{"pool":"alpha","process manager":"dynamic","accepted conn":10,"active processes":2,"idle processes":1,"total processes":3,"listen queue":4}`
	a := newFakeFPM(t, []byte(body))
	b := newFakeFPM(t, []byte(`{"pool":"beta","process manager":"static","accepted conn":5,"active processes":5,"total processes":5}`))
	cfg := module.Config{"pools": encodePools([]pool{
		{Name: "alpha", Label: "alpha", Listen: a.listen, StatusPath: "/status", MaxChildren: 5},
		{Name: "beta", Label: "beta", Listen: b.listen, StatusPath: "/status", MaxChildren: 5},
		{Name: "dead", Label: "dead", Listen: filepath.Join(t.TempDir(), "none.sock"), StatusPath: "/status"},
	})}
	_, rec := start(t, cfg, idPool, idPools, idActiveG, idQueueG, idRateG)
	n := 10
	eventually(t, func() bool { // the counter keeps growing, so every delta is positive
		n += 100
		a.setBody([]byte(strings.Replace(body, `"accepted conn":10`, fmt.Sprintf(`"accepted conn":%d`, n), 1)))
		g, ok := rec.last(idRateG).(module.SparklineData)
		return ok && g.Point > 0 && rec.count(idPools) >= 2
	}, "rate and table")
	if g := rec.last(idActiveG).(module.SparklineData); g.Point != 2 {
		t.Errorf("%+v", g)
	}
	if g := rec.last(idQueueG).(module.SparklineData); g.Point != 4 {
		t.Errorf("%+v", g)
	}
	td := rec.last(idPools).(module.TableData)
	if len(td.Rows) != 3 || td.Rows[0][0].Text != "alpha" || td.Rows[0][2].Text != "2/3 of 5" || td.Rows[0][3].Severity != module.SevError ||
		td.Rows[1][2].Severity != module.SevError || !strings.HasPrefix(td.Rows[2][1].Text, "unreachable") {
		t.Errorf("%+v", td.Rows)
	}
}

func TestNormalizePath(t *testing.T) {
	cases := map[string]string{
		"/users/42/edit?x=1":                      "/users/{id}/edit",
		"/o/550e8400-e29b-41d4-a716-446655440000": "/o/{id}",
		"/api/v1/items":                           "/api/v1/items",
		"/":                                       "/",
		"/files/0123456789abcdef0123456789abcdef.json": "/files/0123456789abcdef0123456789abcdef.json",
	}
	for in, want := range cases {
		if got := normalizePath(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestTopAggregation(t *testing.T) {
	var a topAgg
	for _, l := range []string{
		`1.1.1.1 - [09/Dec/2026:18:21:14 +0000] "GET /users/1?a=b" 200 100.5 ms`,
		`1.1.1.1 - [09/Dec/2026:18:21:14 +0000] "GET /users/2" 500 300 ms`,
		`1.1.1.1 - [09/Dec/2026:18:21:14 +0000] "POST /login" 200 10 ms`,
		`not a request`,
	} {
		a.add(l)
	}
	td := a.table(time.Now())
	if len(td.Rows) != 2 || td.Rows[0][0].Text != "GET /users/{id}" || td.Rows[0][1].Text != "2" || td.Rows[0][2].Text != "200ms" ||
		td.Rows[0][3].Text != "300ms" || td.Rows[0][4].Text != "1" || td.Rows[0][4].Severity != module.SevError {
		t.Errorf("%+v", td.Rows)
	}
	// without durations: ordered by count, "-" for time
	var b topAgg
	b.add(`x "GET /a" 200`)
	b.add(`x "GET /b" 200`)
	b.add(`x "GET /b" 200`)
	td = b.table(time.Now())
	if td.Rows[0][0].Text != "GET /b" || td.Rows[0][2].Text != "-" {
		t.Errorf("%+v", td.Rows)
	}
	// entries older than the window are dropped
	if got := b.table(time.Now().Add(10 * time.Minute)); len(got.Rows) != 0 {
		t.Errorf("%+v", got.Rows)
	}
}

func TestTopFedFromAccessLog(t *testing.T) {
	f := newFakeFPM(t, []byte(`{"pool":"www","process manager":"dynamic","accepted conn":1}`))
	acc := filepath.Join(t.TempDir(), "access.log")
	os.WriteFile(acc, nil, 0o644)
	cfg := module.Config{"pools": encodePools([]pool{{Name: "www", Label: "www", Listen: f.listen, StatusPath: "/status", AccessLog: acc}})}
	_, rec := start(t, cfg, idPool, idTop) // the access log widget itself is not shown
	eventually(t, func() bool { return rec.count(idTop) >= 1 }, "first table")
	time.Sleep(200 * time.Millisecond)
	os.WriteFile(acc, []byte("1 - [09/Dec/2026:18:21:14 +0000] \"GET /a/7\" 200 50 ms\n1 - [09/Dec/2026:18:21:14 +0000] \"GET /status\" 200 1 ms\n"), 0o644)
	eventually(t, func() bool {
		td, ok := rec.last(idTop).(module.TableData)
		return ok && len(td.Rows) == 1 && td.Rows[0][0].Text == "GET /a/{id}"
	}, "own status polls hidden, ids folded")
}

func TestCPUPercent(t *testing.T) {
	now := time.Now()
	st := &state{m: &Module{rt: module.Runtime{Services: fakeClockServices{now: &now}}}}
	procs := map[int]module.Process{1: {PID: 1, UTime: 100, STime: 0}, 2: {PID: 2, UTime: 50}}
	if _, ok := st.cpuPercent(procs); ok {
		t.Error("the first sample has nothing to compare with")
	}
	now = now.Add(2 * time.Second)
	// pid 1 used 1s of CPU in 2s (50% of a core), pid 2 exited, pid 3 is new: only pid 1 counts
	procs = map[int]module.Process{1: {PID: 1, UTime: 150, STime: 50}, 3: {PID: 3, UTime: 999}}
	v, ok := st.cpuPercent(procs)
	if !ok || v < 49.9 || v > 50.1 {
		t.Errorf("want 50%%, got %v (%v)", v, ok)
	}
}

type fakeClockServices struct {
	module.Services
	now *time.Time
}

func (f fakeClockServices) Clock() module.Clock { return clockFunc(func() time.Time { return *f.now }) }

type clockFunc func() time.Time

func (c clockFunc) Now() time.Time { return c() }
