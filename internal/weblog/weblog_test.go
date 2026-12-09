package weblog

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type rec struct {
	module.NopControls
	mu   sync.Mutex
	last map[string]module.WidgetData
	n    map[string]int
	stat []module.ModuleStatus
}

func (r *rec) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last[id] = d
	r.n[id]++
}
func (r *rec) Status(s module.ModuleStatus) { r.mu.Lock(); r.stat = append(r.stat, s); r.mu.Unlock() }

var t0 = time.Unix(1_700_000_000, 0)

// parse reads "STATUS METHOD PATH CLIENT BYTES [MS]".
func parse(line string) (Entry, bool) {
	f := strings.Fields(line)
	if len(f) < 5 {
		return Entry{}, false
	}
	e := Entry{Method: f[1], Path: f[2], Remote: f[3]}
	for _, c := range f[0] {
		e.Status = e.Status*10 + int(c-'0')
	}
	for _, c := range f[4] {
		e.Bytes = e.Bytes*10 + int64(c-'0')
	}
	if len(f) > 5 {
		for _, c := range f[5] {
			e.Duration = e.Duration*10 + time.Duration(c-'0')
		}
		e.Duration *= time.Millisecond
		e.HasDur = true
	}
	return e, true
}

func newAgg(t *testing.T, cfg module.Config) (*Aggregator, *rec) {
	t.Helper()
	svc := services.New(services.Options{Clock: &services.FakeClock{T: t0}})
	t.Cleanup(func() { svc.Close() })
	r := &rec{last: map[string]module.WidgetData{}, n: map[string]int{}}
	var ids []string
	for _, s := range Suffixes {
		ids = append(ids, "web"+s)
	}
	rt := module.Runtime{Config: cfg, Emit: r, Services: svc, Log: module.NopLogger{}}
	return New(Options{Prefix: "web", Widgets: ids, Parse: parse, Runtime: rt, SetupHint: "fix it"}), r
}

func TestAggregates(t *testing.T) {
	a, r := newAgg(t, module.Config{"ignore_paths": []any{"/health"}})
	for _, l := range []string{
		"200 GET /a 10.0.0.1 100 20",
		"200 GET /a 10.0.0.1 100 40",
		"404 GET /missing 10.0.0.2 10 5",
		"502 POST /api/orders/17 10.0.0.2 0 1500",
		"200 GET /health 10.0.0.9 1 1",
		"garbage",
	} {
		a.Add(l, t0)
	}
	a.Tick(t0.Add(2 * time.Second))

	tr := r.last["web.traffic"].(module.SparklineData)
	if tr.Point != 2 { // 4 counted requests in 2s, /health ignored
		t.Errorf("traffic %+v", tr)
	}
	bw := r.last["web.bandwidth"].(module.SparklineData)
	if bw.Point != 105 { // 210 bytes in 2s
		t.Errorf("bandwidth %+v", bw)
	}
	st := r.last["web.status"].(module.StatData)
	got := map[string]string{}
	for _, kv := range st.Items {
		got[kv.Key] = kv.Value
	}
	if got["requests"] != "4" || got["2xx"] != "2" || got["4xx"] != "1" || got["5xx"] != "1" {
		t.Errorf("status %+v", got)
	}
	codes := r.last["web.codes"].(module.TableData)
	if len(codes.Rows) != 3 || codes.Rows[0][0].Text != "200" || codes.Rows[0][1].Text != "2" {
		t.Errorf("codes %+v", codes.Rows)
	}
	slow := r.last["web.slowest"].(module.TableData)
	if len(slow.Rows) == 0 || !strings.Contains(slow.Rows[0][3].Text, "/api/orders") {
		t.Errorf("slowest %+v", slow.Rows)
	}
	top := r.last["web.top"].(module.TableData)
	found := false
	for _, row := range top.Rows {
		if row[0].Text == "GET /a" && row[1].Text == "2" {
			found = true
		}
	}
	if !found || top.Rows[0][0].Text != "POST /api/orders/{id}" { // ordered by total time
		t.Errorf("top %+v", top.Rows)
	}
	cl := r.last["web.clients"].(module.TableData)
	if len(cl.Rows) != 2 {
		t.Errorf("clients %+v", cl.Rows)
	}
	for _, row := range r.last["web.requests"].(module.TableData).Rows {
		if row[3].Text == "/health" {
			t.Error("ignored path leaked")
		}
	}
}

func TestWarnsWhenLinesDoNotParse(t *testing.T) {
	a, r := newAgg(t, nil)
	for i := 0; i < parseProbeMax; i++ {
		a.Add("bad", t0)
	}
	if len(r.stat) != 1 || r.stat[0].State != module.Warn || !strings.Contains(r.stat[0].Message, "fix it") {
		t.Errorf("%+v", r.stat)
	}
	for i := 0; i < parseProbeMax; i++ { // only once
		a.Add("bad2", t0)
	}
	if len(r.stat) != 1 {
		t.Errorf("warned %d times", len(r.stat))
	}
}

func TestWantsAny(t *testing.T) {
	if !WantsAny("apache", []string{"system.cpu", "apache.top"}) {
		t.Error("apache.top is a weblog widget")
	}
	if WantsAny("apache", []string{"apache.stats", "apache.errors", "nginx.top"}) {
		t.Error("stats/errors are not weblog widgets")
	}
}

func TestNormalizePath(t *testing.T) {
	for in, want := range map[string]string{
		"/products/42": "/products/{id}",
		"/":            "/",
		"/api/orders/9f1c2a3b-0000-4000-8000-000000000000": "/api/orders/{id}",
	} {
		if got := NormalizePath(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}
