package system

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type recorder struct {
	mu       sync.Mutex
	emits    map[string][]module.WidgetData
	statuses []module.ModuleStatus
	controls map[string]module.ControlState // widget id + "/" + control id
	cleared  []string
}

func (r *recorder) Control(widgetID, controlID string, st module.ControlState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.controls == nil {
		r.controls = map[string]module.ControlState{}
	}
	r.controls[widgetID+"/"+controlID] = st
}

func (r *recorder) Clear(widgetID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleared = append(r.cleared, widgetID)
	delete(r.emits, widgetID)
}

func (r *recorder) control(widgetID, controlID string) module.ControlState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.controls[widgetID+"/"+controlID]
}

func newRecorder() *recorder { return &recorder{emits: map[string][]module.WidgetData{}} }

func (r *recorder) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.emits[id] = append(r.emits[id], d)
}
func (r *recorder) Status(s module.ModuleStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statuses = append(r.statuses, s)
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

// procCopy copies the proc fixtures into a temp dir that the test may edit.
func procCopy(t *testing.T) string {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/proc")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func edit(t *testing.T, root, file, old, repl string) {
	t.Helper()
	p := filepath.Join(root, file)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s lacks %q", file, old)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), old, repl, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeAddrs matches the addresses used in testdata/proc/net/tcp*.
func fakeAddrs() (map[string][]netip.Addr, error) {
	return map[string][]netip.Addr{
		"eth0": {netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("2001:db8::5")},
		"eth1": {netip.MustParseAddr("192.168.1.20")},
		"lo":   {netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::1")},
	}, nil
}

// fixtureBytes are the sock_diag counters of two connections of testdata/proc/net/tcp.
func fixtureBytes() []module.ConnBytes {
	ap := netip.MustParseAddrPort
	return []module.ConnBytes{
		{Local: ap("10.0.0.5:80"), Remote: ap("203.0.113.7:51322"), State: module.StateEstablished, BytesSent: 1500, BytesRecv: 90000, HaveBytes: true},
		{Local: ap("192.168.1.20:48210"), Remote: ap("10.0.0.9:3306"), State: module.StateEstablished, BytesSent: 800, BytesRecv: 500, HaveBytes: true},
		{Local: ap("127.0.0.1:41000"), Remote: ap("127.0.0.1:3306"), State: module.StateEstablished, BytesSent: 5, BytesRecv: 5, HaveBytes: true},
	}
}

type fx struct {
	bytes []module.ConnBytes
	rt    module.Runtime
	rec   *recorder
	clk   *services.FakeClock
	root  string
}

func newFx(t *testing.T, cfg module.Config, widgets ...string) *fx {
	root := procCopy(t)
	clk := &services.FakeClock{T: time.Unix(1_700_000_000, 0)}
	f := &fx{clk: clk, root: root, bytes: fixtureBytes()}
	svc := services.New(services.Options{ProcRoot: root, Clock: clk, IfaceAddrs: fakeAddrs,
		TCPBytes: func() ([]module.ConnBytes, error) { return f.bytes, nil }})
	t.Cleanup(func() { svc.Close() })
	f.rec = newRecorder()
	f.rt = module.Runtime{Config: cfg, Widgets: widgets, Emit: f.rec, Services: svc, Log: module.NopLogger{}}
	return f
}

func (f *fx) tick() { f.clk.Advance(time.Second) } // moves past the ProcFS cache TTL

func TestDetect(t *testing.T) {
	d := New().Detect(context.Background(), services.FakeEnv{Files: map[string]string{
		"/proc/stat": "cpu 1 2 3 4\n", "/proc/sys/kernel/osrelease": "6.1.0-test\n",
	}})
	if !d.Found || d.Version != "6.1.0-test" {
		t.Errorf("%+v", d)
	}
	if d := New().Detect(context.Background(), services.FakeEnv{}); d.Found || d.Hint == "" {
		t.Errorf("without /proc: %+v", d)
	}
}

func TestWidgetsHaveSystemPrefix(t *testing.T) {
	for _, w := range New().Widgets() {
		if !strings.HasPrefix(w.ID, "system.") || w.Title == "" || w.Type == 0 {
			t.Errorf("%+v", w)
		}
	}
}

func TestCPUPercent(t *testing.T) {
	a := module.CPUTimes{User: 100, Idle: 900}
	b := module.CPUTimes{User: 150, Idle: 950}
	if p, ok := cpuPercent(a, b); !ok || p != 50 {
		t.Errorf("%v %v", p, ok)
	}
	if _, ok := cpuPercent(a, a); ok {
		t.Error("no elapsed time must not produce a value")
	}
	if _, ok := cpuPercent(b, a); ok {
		t.Error("counter going backwards must not produce a value")
	}
}

func TestCPUSampler(t *testing.T) {
	f := newFx(t, nil)
	s := &cpuSampler{rt: f.rt}
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	if f.rec.count("system.cpu") != 0 {
		t.Fatal("first sample is only the baseline")
	}
	f.tick()
	edit(t, f.root, "stat", "cpu  4705 150 1120 16250", "cpu  4805 150 1120 16550") // +100 user, +300 idle
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	g, ok := f.rec.last("system.cpu").(module.GaugeData)
	if !ok || g.Value != 25 || g.Max != 100 || g.Unit != "%" || g.Label != "4 cores" {
		t.Errorf("%+v", g)
	}
}

func TestMemorySampler(t *testing.T) {
	f := newFx(t, nil)
	if err := (&memSampler{rt: f.rt}).sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	g := f.rec.last("system.memory").(module.GaugeData)
	if g.Max != 16384000*1024 || g.Value != (16384000-10240000)*1024 || g.Unit != "B" {
		t.Errorf("%+v", g)
	}
}

func TestDiskSampler(t *testing.T) {
	f := newFx(t, nil)
	if err := (&diskSampler{rt: f.rt, path: "/"}).sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	g := f.rec.last("system.disk").(module.GaugeData)
	if g.Label != "/" || g.Max <= 0 || g.Value < 0 || g.Value > g.Max {
		t.Errorf("%+v", g)
	}
	if err := (&diskSampler{rt: f.rt, path: "/nonexistent-xyz"}).sample(f.clk.Now()); err == nil {
		t.Error("missing path must be an error")
	}
}

func TestNetworkSampler(t *testing.T) {
	f := newFx(t, nil)
	s := &netSampler{rt: f.rt}
	s.sample(f.clk.Now())
	f.tick()
	edit(t, f.root, "net/dev", "9876543    65432", "10876543    65432") // eth0 rx +1,000,000
	edit(t, f.root, "net/dev", "1234567    43210", "1734567    43210")  // eth0 tx +500,000
	edit(t, f.root, "net/dev", "lo:  100000", "lo:  900000")            // loopback must be ignored
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	d := f.rec.last("system.network").(module.SparklineData)
	if d.Point != 1_500_000 || d.Unit != "B/s" || d.Label != "↓977K/s ↑488K/s" {
		t.Errorf("%+v", d)
	}
	// counter reset (e.g. interface re-created): no emit, no negative rate
	n := f.rec.count("system.network")
	f.tick()
	edit(t, f.root, "net/dev", "10876543    65432", "5    65432")
	s.sample(f.clk.Now())
	if f.rec.count("system.network") != n {
		t.Error("counter reset must be skipped")
	}
}

func TestPhysicalIface(t *testing.T) {
	for name, want := range map[string]bool{"eth0": true, "ens3": true, "wlan0": true, "lo": false, "veth12ab": false, "docker0": false, "br-1a2b": false} {
		if physicalIface(name) != want {
			t.Errorf("%s -> %v", name, !want)
		}
	}
}

func TestTopProcesses(t *testing.T) {
	procs := []module.Process{
		{PID: 1, Comm: "idle", UTime: 100, RSSPages: 10},
		{PID: 2, Comm: "busy", UTime: 1500, STime: 500, RSSPages: 5},
		{PID: 3, Comm: "new", UTime: 5000, RSSPages: 50}, // not in prev: no CPU, only memory
	}
	prev := map[int]uint64{1: 100, 2: 0}
	rows := topProcesses(prev, 10000, 14000, 4, procs, 10)
	if rows[0].pid != 2 || rows[0].cpu != 2000.0/4000*4*100 {
		t.Errorf("busy first with 200%%: %+v", rows[0])
	}
	if rows[1].pid != 3 || rows[2].pid != 1 { // equal CPU (0): bigger RSS first
		t.Errorf("order: %+v", rows)
	}
	if got := topProcesses(prev, 10000, 14000, 4, procs, 2); len(got) != 2 {
		t.Error("limit")
	}
	if rows := topProcesses(prev, 10000, 10000, 4, procs, 10); rows[0].cpu != 0 {
		t.Error("no elapsed ticks must give 0%")
	}
}

func TestProcessSampler(t *testing.T) {
	f := newFx(t, nil)
	s := &procSampler{rt: f.rt}
	s.sample(f.clk.Now())
	if f.rec.count("system.processes") != 0 {
		t.Fatal("baseline only")
	}
	f.tick()
	edit(t, f.root, "stat", "cpu  4705", "cpu  8705")      // +4000 ticks total
	edit(t, f.root, "4242/stat", "4000 1000", "5000 1000") // php-fpm +1000 ticks
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	td := f.rec.last("system.processes").(module.TableData)
	if len(td.Rows) != 2 || td.Columns[3].Title != "COMMAND" {
		t.Fatalf("%+v", td)
	}
	top := td.Rows[0]
	if top[0].Text != "4242" || top[1].Text != "100.0" || top[1].Severity != module.SevWarn || top[3].Text != "php-fpm: pool (www)" {
		t.Errorf("%+v", top)
	}
	if top[2].Text != module.FormatBytes(25000*float64(os.Getpagesize())) {
		t.Errorf("mem %q", top[2].Text)
	}
}

func TestStartStopEmitsAndRestarts(t *testing.T) {
	f := newFx(t, module.Config{"intervals": map[string]any{"memory": "200ms"}}, "system.memory")
	m := New()
	ctx := context.Background()
	if err := m.Start(ctx, f.rt); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, f.rt); err == nil {
		t.Error("double Start must fail")
	}
	deadline := time.Now().Add(3 * time.Second)
	for f.rec.count("system.memory") < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("only %d emits", f.rec.count("system.memory"))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	n := f.rec.count("system.memory")
	time.Sleep(400 * time.Millisecond)
	if f.rec.count("system.memory") != n {
		t.Error("emits continued after Stop")
	}
	if err := m.Start(ctx, f.rt); err != nil { // restart must work
		t.Fatal(err)
	}
	m.Stop()
}

func TestStartFailsWithoutProc(t *testing.T) {
	f := newFx(t, nil, "system.cpu")
	f.rt.Services = services.New(services.Options{ProcRoot: t.TempDir()})
	if err := New().Start(context.Background(), f.rt); err == nil {
		t.Error("Start must fail without /proc")
	}
}

func TestStartHonorsContext(t *testing.T) {
	f := newFx(t, nil, "system.memory")
	ctx, cancel := context.WithCancel(context.Background())
	m := New()
	if err := m.Start(ctx, f.rt); err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan struct{})
	go func() { m.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop hung after ctx cancel")
	}
}

func TestSamplerErrorSetsWarnThenRecovers(t *testing.T) {
	f := newFx(t, nil)
	calls := 0
	s := funcSampler(func(time.Time) error {
		calls++
		if calls == 1 {
			return os.ErrPermission
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	runSampler(ctx, f.rt, 50*time.Millisecond, s)
	f.rec.mu.Lock()
	defer f.rec.mu.Unlock()
	if len(f.rec.statuses) < 2 || f.rec.statuses[0].State != module.Warn || f.rec.statuses[1].State != module.OK {
		t.Errorf("statuses: %+v", f.rec.statuses)
	}
}

type funcSampler func(time.Time) error

func (f funcSampler) sample(t time.Time) error { return f(t) }
