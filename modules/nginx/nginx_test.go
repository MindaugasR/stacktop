package nginx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func detect(env module.DetectEnv) module.Detection {
	return New().Detect(context.Background(), env)
}

func TestDetectLEMP(t *testing.T) {
	env := envWith(envFor("lemp"), []string{"nginx", "php-fpm8.3"})
	d := detect(env)
	if !d.Found || d.Confidence != 1 {
		t.Fatalf("%+v", d)
	}
	want := map[string]string{"access_log": "/var/log/nginx/access.log", "error_log": "/var/log/nginx/error.log",
		"format_name": "timed", "config": "/etc/nginx/nginx.conf", "escape": "default"}
	for k, v := range want {
		if d.Details[k] != v {
			t.Errorf("Details[%s] = %q, want %q", k, d.Details[k], v)
		}
	}
	if d.Hint != "" {
		t.Errorf("timed format has $request_time, no hint expected, got %q", d.Hint)
	}
}

func TestDetectHintWhenRequestTimeMissing(t *testing.T) {
	d := detect(envWith(envFor("plain"), []string{"nginx"}))
	if !d.Found || d.Hint != HintRequestTime || d.Details["hint"] != HintRequestTime {
		t.Errorf("%+v", d)
	}
	if d.Details["log_format"] != combinedTemplate {
		t.Errorf("combined template expected, got %q", d.Details["log_format"])
	}
}

func TestDetectConfidenceAndMissing(t *testing.T) {
	// installed, not running
	if d := detect(envFor("plain")); !d.Found || d.Confidence != 0.7 {
		t.Errorf("%+v", d)
	}
	// running, but no readable config: defaults plus an explanation
	d := detect(services.FakeEnv{Procs: []string{"nginx"}})
	if !d.Found || d.Confidence != 0.9 || d.Details["access_log"] != defaultAccessLog || d.Details["error_log"] != defaultErrorLog ||
		!strings.Contains(d.Hint, "nginx.conf not found") {
		t.Errorf("%+v", d)
	}
	// not installed
	if d := detect(services.FakeEnv{Procs: []string{"sshd"}}); d.Found {
		t.Errorf("%+v", d)
	}
}

func TestDetectBareConfigUsesDefaults(t *testing.T) {
	d := detect(envFor("bare"))
	if !d.Found || d.Details["access_log"] != defaultAccessLog || d.Details["format_name"] != "combined" || d.Hint != HintRequestTime {
		t.Errorf("%+v", d)
	}
}

func TestDetectJSONFormatHint(t *testing.T) {
	d := detect(envFor("json"))
	if !strings.Contains(d.Hint, "escape=json") || d.Details["access_log"] != "/var/log/nginx/access.json" {
		t.Errorf("%+v", d)
	}
}

func TestDetectUnknownFormatName(t *testing.T) {
	env := services.FakeEnv{Files: map[string]string{
		"/etc/nginx/nginx.conf": "http { access_log /var/log/nginx/a.log nosuchformat; }",
	}}
	d := detect(env)
	if !strings.Contains(d.Hint, `"nosuchformat" not found`) || d.Details["log_format"] != combinedTemplate {
		t.Errorf("%+v", d)
	}
}

func TestDetectBrokenConfigStillFound(t *testing.T) {
	env := services.FakeEnv{Files: map[string]string{"/etc/nginx/nginx.conf": "http { server {"}}
	d := detect(env)
	if !d.Found || !strings.Contains(d.Hint, "cannot read /etc/nginx/nginx.conf") || d.Details["access_log"] != defaultAccessLog {
		t.Errorf("%+v", d)
	}
}

// envWith overlays a process list on another environment.
type envWithProcs struct {
	module.DetectEnv
	procs []string
}

func (e envWithProcs) Processes() []string { return e.procs }

func envWith(e module.DetectEnv, procs []string) module.DetectEnv { return envWithProcs{e, procs} }

func TestWidgetSpecs(t *testing.T) {
	seen := map[string]bool{}
	for _, w := range New().Widgets() {
		if !strings.HasPrefix(w.ID, "nginx.") || w.Title == "" || w.Type == 0 || seen[w.ID] {
			t.Errorf("%+v", w)
		}
		seen[w.ID] = true
	}
	if len(seen) != 6 {
		t.Errorf("widgets: %v", seen)
	}
}

// ---- error log ----

func TestParseErrorLines(t *testing.T) {
	read := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	lines := fixtureLines(t, "error.log")
	e := parseErrorLine(lines[0], read)
	if e.Level != module.LevelError || e.Source != "nginx.error" || !strings.HasPrefix(e.Text, "*5 connect() failed") || e.Time.Year() != 2026 || e.Time.Second() != 5 {
		t.Errorf("%+v", e)
	}
	for i, want := range []module.Level{module.LevelError, module.LevelWarn, module.LevelInfo, module.LevelError} {
		if got := parseErrorLine(lines[i], read).Level; got != want {
			t.Errorf("line %d: %v want %v", i, got, want)
		}
	}
	c := parseErrorLine(lines[4], read)
	if c.Level != module.LevelUnknown || c.Text != lines[4] || !c.Time.Equal(read) {
		t.Errorf("continuation line: %+v", c)
	}
}

// ---- aggregator ----

type rec struct {
	module.NopControls
	mu    sync.Mutex
	last  map[string]module.WidgetData
	count map[string]int
	stat  []module.ModuleStatus
}

func newRec() *rec { return &rec{last: map[string]module.WidgetData{}, count: map[string]int{}} }

func (r *rec) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last[id] = d
	r.count[id]++
}
func (r *rec) Status(s module.ModuleStatus) { r.mu.Lock(); r.stat = append(r.stat, s); r.mu.Unlock() }
func (r *rec) get(id string) (module.WidgetData, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last[id], r.count[id]
}

func newAgg(t *testing.T, tmpl string, cfg module.Config) (*aggregator, *rec) {
	t.Helper()
	f, err := compileFormat(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	svc := services.New(services.Options{Clock: &services.FakeClock{T: time.Unix(1_700_000_000, 0)}})
	t.Cleanup(func() { svc.Close() })
	r := newRec()
	rt := module.Runtime{Config: cfg, Emit: r, Services: svc, Log: module.NopLogger{}}
	return newAggregator(rt, f, []string{"nginx.requests", "nginx.traffic", "nginx.status", "nginx.slowest"}), r
}

func kv(d module.StatData) map[string]module.KV {
	m := map[string]module.KV{}
	for _, i := range d.Items {
		m[i.Key] = i
	}
	return m
}

func TestAggregatorTimed(t *testing.T) {
	a, r := newAgg(t, loadedTemplate(t), module.Config{"ignore_paths": []any{"/health"}})
	now := time.Unix(1_700_000_000, 0)
	for _, l := range fixtureLines(t, "access_timed.log") {
		a.add(l, now)
	}
	a.tick(now.Add(2 * time.Second))

	tr, _ := r.get("nginx.traffic")
	if s := tr.(module.SparklineData); s.Point != 2.5 || s.Label != "2.5 req/s" || s.Unit != "req/s" { // 5 requests (one ignored) in 2s
		t.Errorf("traffic %+v", s)
	}
	st, _ := r.get("nginx.status")
	m := kv(st.(module.StatData))
	if m["requests"].Value != "5" || m["2xx"].Value != "2" || m["3xx"].Value != "1" || m["4xx"].Value != "1" || m["5xx"].Value != "1" {
		t.Errorf("status %+v", m)
	}
	if m["4xx"].Severity != module.SevWarn || m["5xx"].Severity != module.SevError || m["2xx"].Severity != module.SevNone {
		t.Errorf("severities %+v", m)
	}
	if m["max"].Value != "2345 ms" || m["max"].Severity != module.SevWarn || m["avg"].Value != "821 ms" {
		t.Errorf("timing %+v %+v", m["max"], m["avg"])
	}

	rq, _ := r.get("nginx.requests")
	tbl := rq.(module.TableData)
	if len(tbl.Columns) != 5 || tbl.Columns[4].Title != "ms" || len(tbl.Rows) != 5 {
		t.Fatalf("%+v", tbl)
	}
	if top := tbl.Rows[0]; top[3].Text != "/report.csv" || top[4].Text != "1500" || top[4].Severity != module.SevWarn { // newest first
		t.Errorf("top row %+v", top)
	}
	if row := tbl.Rows[1]; row[1].Text != "500" || row[1].Severity != module.SevError {
		t.Errorf("500 row %+v", row)
	}
	for _, row := range tbl.Rows {
		if row[3].Text == "/health" {
			t.Error("ignored path leaked into the table")
		}
	}

	sl, _ := r.get("nginx.slowest")
	slow := sl.(module.TableData)
	if len(slow.Rows) != 5 || slow.Rows[0][3].Text != "/api/orders/17" || slow.Rows[1][3].Text != "/report.csv" {
		t.Errorf("slowest %+v", slow.Rows)
	}
}

func TestAggregatorCombinedHasNoDurations(t *testing.T) {
	a, r := newAgg(t, combinedTemplate, nil)
	now := time.Unix(1_700_000_000, 0)
	for _, l := range fixtureLines(t, "access_combined.log") {
		a.add(l, now)
	}
	a.tick(now.Add(time.Second))
	rq, _ := r.get("nginx.requests")
	if tbl := rq.(module.TableData); len(tbl.Columns) != 4 || len(tbl.Rows) != 6 {
		t.Errorf("%+v", tbl.Columns)
	}
	st, _ := r.get("nginx.status")
	if m := kv(st.(module.StatData)); m["avg"].Key != "" || m["max"].Key != "" {
		t.Errorf("no timing items without request_time: %+v", m)
	}
}

func TestAggregatorTablesOnlyEmittedWhenChanged(t *testing.T) {
	a, r := newAgg(t, combinedTemplate, nil)
	now := time.Unix(1_700_000_000, 0)
	a.add(fixtureLines(t, "access_combined.log")[0], now)
	a.tick(now.Add(time.Second))
	a.tick(now.Add(2 * time.Second))
	if _, n := r.get("nginx.requests"); n != 1 {
		t.Errorf("requests emitted %d times, want 1", n)
	}
	if _, n := r.get("nginx.traffic"); n != 2 {
		t.Errorf("traffic emitted %d times, want 2", n)
	}
}

func TestAggregatorBoundedAndWindowed(t *testing.T) {
	a, _ := newAgg(t, combinedTemplate, nil)
	line := fixtureLines(t, "access_combined.log")[0]
	now := time.Unix(1_700_000_000, 0)
	for i := 0; i < 5000; i++ {
		a.add(line, now)
	}
	if len(a.recent) != recentCap {
		t.Errorf("recent grew to %d", len(a.recent))
	}
	for i := 0; i < statWindow+10; i++ { // old buckets fall out of the window
		a.tick(now.Add(time.Duration(i+1) * time.Second))
	}
	if st := kv(a.statusData()); st["requests"].Value != "0" {
		t.Errorf("window must forget old traffic: %+v", st)
	}
}

func TestAggregatorWarnsOnWrongLogFormat(t *testing.T) {
	a, r := newAgg(t, combinedTemplate, nil)
	for i := 0; i < parseProbeMax; i++ {
		a.add(`{"json":"line"}`, time.Now())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.stat) != 1 || r.stat[0].State != module.Warn || !strings.Contains(r.stat[0].Message, "log_format") {
		t.Errorf("%+v", r.stat)
	}
}

func TestIgnoredPatterns(t *testing.T) {
	a := &aggregator{ignore: []string{"/health", "/static/*", "/api/v?/ping"}}
	for p, want := range map[string]bool{"/health": true, "/healthz": false, "/static/a/b.css": true, "/api/v1/ping": true, "/api/v10/ping": false, "/": false} {
		if a.ignored(p) != want {
			t.Errorf("%s -> %v", p, !want)
		}
	}
}

// ---- Start / Stop with real files ----

func appendTo(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(s)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStartFollowsAccessAndErrorLogs(t *testing.T) {
	dir := t.TempDir()
	acc, errp := filepath.Join(dir, "access.log"), filepath.Join(dir, "error.log")
	appendTo(t, acc, "")
	appendTo(t, errp, "")
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	m.tickEvery = 30 * time.Millisecond
	rt := module.Runtime{
		Config:  module.Config{"access_log": acc, "error_log": errp, "log_format": loadedTemplate(t), "hint": "", "ignore_paths": []any{"/health"}},
		Widgets: []string{"nginx.requests", "nginx.traffic", "nginx.status", "nginx.errors"},
		Emit:    r, Services: svc, Log: module.NopLogger{},
	}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), rt); err == nil {
		t.Error("double Start must fail")
	}
	for _, l := range fixtureLines(t, "access_timed.log") {
		appendTo(t, acc, l+"\n")
	}
	appendTo(t, errp, fixtureLines(t, "error.log")[0]+"\n")

	waitFor(t, "requests table", func() bool {
		d, _ := r.get("nginx.requests")
		tb, ok := d.(module.TableData)
		return ok && len(tb.Rows) == 5
	})
	waitFor(t, "error line", func() bool {
		d, _ := r.get("nginx.errors")
		l, ok := d.(module.LogLine)
		return ok && l.Level == module.LevelError
	})
	if _, n := r.get("nginx.slowest"); n != 0 {
		t.Error("slowest is not visible and must not be emitted")
	}
	r.mu.Lock()
	if len(r.stat) == 0 || r.stat[len(r.stat)-1].State != module.OK {
		t.Errorf("status %+v", r.stat)
	}
	r.mu.Unlock()

	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	_, n := r.get("nginx.traffic")
	time.Sleep(150 * time.Millisecond)
	if _, n2 := r.get("nginx.traffic"); n2 != n {
		t.Error("emits continued after Stop")
	}
	if err := m.Start(context.Background(), rt); err != nil { // restartable
		t.Fatal(err)
	}
	m.Stop()
}

func TestStartOnlyErrorsDoesNotTouchAccessLog(t *testing.T) {
	dir := t.TempDir()
	errp := filepath.Join(dir, "error.log")
	appendTo(t, errp, "")
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	rt := module.Runtime{
		Config:  module.Config{"access_log": "/nonexistent-dir-xyz/access.log", "error_log": errp},
		Widgets: []string{"nginx.errors"}, Emit: r, Services: svc,
	}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.stat) != 1 || r.stat[0].State != module.OK {
		t.Errorf("an unreadable access log must not matter when it is not needed: %+v", r.stat)
	}
}

func TestStartReportsHintAsWarn(t *testing.T) {
	dir := t.TempDir()
	acc := filepath.Join(dir, "access.log")
	appendTo(t, acc, "")
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	rt := module.Runtime{Config: module.Config{"access_log": acc, "hint": HintRequestTime}, Widgets: []string{"nginx.requests"}, Emit: r, Services: svc}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.stat) != 1 || r.stat[0].State != module.Warn || r.stat[0].Message != HintRequestTime {
		t.Errorf("%+v", r.stat)
	}
}

func TestStartUnreadableLogIsWarnNotFailure(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	rt := module.Runtime{Config: module.Config{"access_log": "/nonexistent-dir-xyz/access.log"}, Widgets: []string{"nginx.requests"}, Emit: r, Services: svc}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatalf("Start must not fail: %v", err)
	}
	r.mu.Lock()
	if len(r.stat) != 1 || r.stat[0].State != module.Warn || !strings.Contains(r.stat[0].Message, "cannot read") {
		t.Errorf("%+v", r.stat)
	}
	r.mu.Unlock()
	if err := m.Stop(); err != nil { // nothing running: harmless
		t.Fatal(err)
	}
}

func TestStartAutoValuesFallBackToDefaults(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	rt := module.Runtime{Config: module.Config{"access_log": "auto"}, Widgets: []string{"nginx.requests"}, Emit: r, Services: svc}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	m.Stop()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.stat) != 1 { // either following (if the default log exists here) or a Warn naming the default path
		t.Fatalf("%+v", r.stat)
	}
	if r.stat[0].State == module.Warn && !strings.Contains(r.stat[0].Message, defaultAccessLog) {
		t.Errorf("%+v", r.stat)
	}
}

// In a container the logs are links to stdout: the widgets must say so
// instead of waiting for data forever.
func TestStdoutLogsAreExplained(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	rt := module.Runtime{
		Config:  module.Config{"access_log": "/dev/null", "error_log": "/dev/null", "log_format": loadedTemplate(t)},
		Widgets: []string{"nginx.requests", "nginx.traffic", "nginx.status", "nginx.errors"},
		Emit:    r, Services: svc, Log: module.NopLogger{},
	}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	if tr, _ := r.get("nginx.traffic"); tr == nil || !strings.Contains(tr.(module.SparklineData).Label, "stdout") {
		t.Errorf("%+v", tr)
	}
	req, _ := r.get("nginx.requests")
	if tb, ok := req.(module.TableData); !ok || !strings.Contains(tb.Rows[0][0].Text, "not a regular file") || !strings.Contains(tb.Rows[0][0].Text, "modules.nginx.access_log") {
		t.Errorf("%+v", req)
	}
	st, _ := r.get("nginx.status")
	if sd, ok := st.(module.StatData); !ok || sd.Items[0].Severity != module.SevWarn {
		t.Errorf("%+v", st)
	}
	le, _ := r.get("nginx.errors")
	if ll, ok := le.(module.LogLine); !ok || !strings.Contains(ll.Text, "error_log") {
		t.Errorf("%+v", le)
	}
}
