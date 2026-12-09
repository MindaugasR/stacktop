package system

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// logTexts returns the text of every connection log line emitted so far, with
// its source.
func logTexts(r *recorder) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, d := range r.emits[idConns] {
		l := d.(module.LogLine)
		out = append(out, l.Source+"|"+l.Text)
	}
	return out
}

func hasLine(lines []string, parts ...string) bool {
	for _, l := range lines {
		if all := func() bool {
			for _, p := range parts {
				if !strings.Contains(l, p) {
					return false
				}
			}
			return true
		}(); all {
			return true
		}
	}
	return false
}

func newNetFx(t *testing.T) (*fx, *connSampler, *netView) {
	f := newFx(t, nil)
	v := &netView{}
	v.bind(f.rt)
	return f, &connSampler{rt: f.rt, view: v}, v
}

func TestConnSamplerListsExistingOnceWithDirectionAndInterface(t *testing.T) {
	f, s, _ := newNetFx(t)
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	got := logTexts(f.rec)
	if len(got) != 5 { // listeners, TIME_WAIT and the closed state are not connections
		t.Fatalf("%d lines: %q", len(got), got)
	}
	for _, want := range [][]string{
		{"eth0|", "↓ in", "203.0.113.7:51322 → :80", "ESTABLISHED", "already open"},
		{"eth1|", "↑ out", ":48210 → 10.0.0.9:3306"},
		{"lo|", "↑ out", ":41000 → 127.0.0.1:3306"},
		{"lo|", "↓ in", "127.0.0.1:41000 → :3306"}, // server side of the loopback pair: 3306 is a listener
		{"eth0|", "↓ in", "[2001:db8::99]:50000 → :443"},
	} {
		if !hasLine(got, want...) {
			t.Errorf("missing %q in\n%s", want, strings.Join(got, "\n"))
		}
	}

	// a restart (zoom closes and opens) must not list them again
	s2 := &connSampler{rt: f.rt, view: s.view}
	f.tick()
	s2.sample(f.clk.Now())
	if n := len(logTexts(f.rec)); n != 5 {
		t.Errorf("restart added lines: %d", n)
	}
}

func TestConnSamplerReportsOpenAndClose(t *testing.T) {
	f, s, _ := newNetFx(t)
	s.sample(f.clk.Now())
	before := len(logTexts(f.rec))

	f.tick()
	f.tick() // 2 s later
	// the eth1 -> 10.0.0.9:3306 connection ends, a new client reaches nginx on eth0
	edit(t, f.root, "net/tcp", "   4: 1401A8C0:BC52 0900000A:0CEA 01", "   4: 1401A8C0:BC52 0900000A:0CEA 06")
	edit(t, f.root, "net/tcp", "   7: 0500000A:0050 0164330C:9C40 06", "   7: 0500000A:0050 0164330C:9C40 01")
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	got := logTexts(f.rec)[before:]
	if len(got) != 2 {
		t.Fatalf("%q", got)
	}
	if !hasLine(got, "eth0|", "↓ in", "12.51.100.1:40000 → :80", "ESTABLISHED") {
		t.Errorf("open event missing: %q", got)
	}
	if !hasLine(got, "eth1|", "✕ closed", "↑", ":48210 → 10.0.0.9:3306", "after 2s") {
		t.Errorf("close event missing: %q", got)
	}
}

func TestConnSamplerWithoutInterfaceAddresses(t *testing.T) {
	f, s, _ := newNetFx(t)
	f.rt.Services = servicesWithoutAddrs(t, f)
	s.rt = f.rt
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	if got := logTexts(f.rec); !hasLine(got, "?|", "↓ in") {
		t.Errorf("unknown interface should show as ?: %q", got)
	}
}

func TestInterfaceChoiceFiltersAndRebuildsLog(t *testing.T) {
	f, s, v := newNetFx(t)
	s.sample(f.clk.Now())
	v.setOptions([]string{"eth0", "eth1", "lo"})
	if st := f.rec.control(idNetwork, ctlIface); !slices.Equal(st.Options, []string{"all", "eth0", "eth1", "lo"}) || st.Value != "all" {
		t.Fatalf("control state %+v", st)
	}

	(&Module{net: v}).Control(module.ControlEvent{Widget: idNetwork, Control: ctlIface, Value: "eth1"})
	if st := f.rec.control(idNetwork, ctlIface); st.Value != "eth1" {
		t.Errorf("control not updated: %+v", st)
	}
	if !slices.Contains(f.rec.cleared, idNetwork) || !slices.Contains(f.rec.cleared, idConns) {
		t.Errorf("both widgets must be cleared: %v", f.rec.cleared)
	}
	got := logTexts(f.rec) // Clear dropped the recorded lines; only the replay is left
	if len(got) != 1 || !strings.HasPrefix(got[0], "eth1|") {
		t.Errorf("replay for eth1 = %q", got)
	}

	// new events of other interfaces are remembered but not shown
	f.tick()
	edit(t, f.root, "net/tcp", "   7: 0500000A:0050 0164330C:9C40 06", "   7: 0500000A:0050 0164330C:9C40 01")
	s.sample(f.clk.Now())
	if got := logTexts(f.rec); len(got) != 1 {
		t.Errorf("an eth0 event leaked into the eth1 view: %q", got)
	}

	v.choose("nonexistent") // ignored
	if v.selected() != "eth1" {
		t.Error("unknown interface accepted")
	}
	v.choose("all")
	if v.selected() != "" || len(logTexts(f.rec)) != 6 {
		t.Errorf("all: sel=%q lines=%d", v.selected(), len(logTexts(f.rec)))
	}
}

func TestNetworkSparklineFollowsChoice(t *testing.T) {
	f := newFx(t, nil)
	v := &netView{}
	v.bind(f.rt)
	v.setOptions([]string{"eth0", "lo"})
	s := &netSampler{rt: f.rt, view: v}
	s.sample(f.clk.Now())

	v.choose("lo")
	f.tick()
	edit(t, f.root, "net/dev", "lo:  100000", "lo:  600000") // loopback +500,000 rx
	s.sample(f.clk.Now())
	if f.rec.count(idNetwork) != 0 {
		t.Fatal("after a change the first sample is a new baseline, not a point")
	}
	f.tick()
	edit(t, f.root, "net/dev", "lo:  600000", "lo: 1600000") // +1,000,000
	s.sample(f.clk.Now())
	d := f.rec.last(idNetwork).(module.SparklineData)
	if d.Point != 1_000_000 || !strings.HasPrefix(d.Label, "lo  ↓977K/s") {
		t.Errorf("%+v", d)
	}
}

func TestIfaceTableMarksSelectionAndPublishesOptions(t *testing.T) {
	f := newFx(t, nil)
	v := &netView{}
	v.bind(f.rt)
	s := &ifaceSampler{rt: f.rt, view: v}
	s.sample(f.clk.Now())
	f.tick()
	s.sample(f.clk.Now())
	if st := f.rec.control(idNetwork, ctlIface); !slices.Equal(st.Options, []string{"all", "eth0", "lo"}) {
		t.Errorf("options %+v", st)
	}
	v.choose("eth0")
	f.tick()
	s.sample(f.clk.Now())
	td := f.rec.last(idNetIfaces).(module.TableData)
	if td.Rows[0][0].Text != "▸eth0" || td.Rows[1][0].Text != "lo" {
		t.Errorf("%+v", td.Rows)
	}
}

func TestOptionsScrollerHelpers(t *testing.T) {
	if ifaceLabel("") != "" || ifaceLabel("eth1") != "eth1  " {
		t.Error("label")
	}
	if got := shortDuration(0); got != "<1s" {
		t.Error(got)
	}
	if shortDuration(75*1e9) != "1m15s" || shortDuration(3700*1e9) != "1h01m" || shortDuration(8*1e9) != "8s" {
		t.Error("durations")
	}
}

func servicesWithoutAddrs(t *testing.T, f *fx) module.Services {
	svc := services.New(services.Options{ProcRoot: f.root, Clock: f.clk,
		IfaceAddrs: func() (map[string][]netip.Addr, error) { return nil, nil }})
	t.Cleanup(func() { svc.Close() })
	return svc
}

func TestTopConnSamplerRanksByRate(t *testing.T) {
	f := newFx(t, nil)
	v := &netView{}
	v.bind(f.rt)
	s := &topConnSampler{rt: f.rt, view: v}
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	if f.rec.count(idNetTop) != 0 {
		t.Fatal("rates need a baseline")
	}
	f.tick()                          // 1 s
	f.bytes[0].BytesRecv += 2_000_000 // the web client downloads...
	f.bytes[0].BytesSent += 1000
	f.bytes[1].BytesSent += 50_000
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	td := f.rec.last(idNetTop).(module.TableData)
	if len(td.Rows) != 3 {
		t.Fatalf("%+v", td.Rows)
	}
	r := td.Rows[0]
	got := []string{r[0].Text, r[1].Text, r[2].Text, r[3].Text, r[4].Text, r[5].Text, r[6].Text, r[7].Text}
	want := []string{"eth0", "↓ in", ":80", "203.0.113.7:51322", "1.9M", "1000B", "2.0M", "2.4K"}
	if !slices.Equal(got, want) {
		t.Errorf("busiest = %q, want %q", got, want)
	}
	if r2 := td.Rows[1]; r2[0].Text != "eth1" || r2[1].Text != "↑ out" || r2[5].Text != "48.8K" {
		t.Errorf("second = %+v", r2)
	}

	// the interface choice filters the table on the next sample
	v.sel = "eth1"
	f.tick()
	s.sample(f.clk.Now())
	if td := f.rec.last(idNetTop).(module.TableData); len(td.Rows) != 1 || td.Rows[0][0].Text != "eth1" {
		t.Errorf("filtered: %+v", td.Rows)
	}
}

func TestTopConnSamplerOnKernelWithoutByteCounters(t *testing.T) {
	f := newFx(t, nil)
	for i := range f.bytes {
		f.bytes[i].HaveBytes = false
	}
	s := &topConnSampler{rt: f.rt, view: &netView{}}
	if err := s.sample(f.clk.Now()); err == nil || !strings.Contains(err.Error(), "bytes per connection") {
		t.Errorf("err = %v", err)
	}
}

func TestClosingLineCarriesByteTotals(t *testing.T) {
	f, s, _ := newNetFx(t)
	f.bytes[1].BytesRecv, f.bytes[1].BytesSent = 90_000, 800
	s.sample(f.clk.Now())
	f.tick()
	edit(t, f.root, "net/tcp", "   4: 1401A8C0:BC52 0900000A:0CEA 01", "   4: 1401A8C0:BC52 0900000A:0CEA 06")
	f.bytes = append(f.bytes[:1], f.bytes[2:]...) // the kernel no longer lists the closed one
	s.sample(f.clk.Now())
	got := logTexts(f.rec)
	if !hasLine(got, "✕ closed", ":48210 → 10.0.0.9:3306", "↓87.9K ↑800B") {
		t.Errorf("%q", got)
	}
}
