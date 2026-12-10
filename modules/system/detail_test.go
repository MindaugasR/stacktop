package system

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func statMap(d module.WidgetData) map[string]module.KV {
	m := map[string]module.KV{}
	for _, kv := range d.(module.StatData).Items {
		m[kv.Key] = kv
	}
	return m
}

func TestDetailWidgetsAreReferencedAndTyped(t *testing.T) {
	byID := map[string]module.WidgetSpec{}
	for _, w := range New().Widgets() {
		byID[w.ID] = w
	}
	referenced := map[string]bool{}
	for _, w := range byID {
		for _, d := range w.Detail {
			spec, ok := byID[d]
			if !ok {
				t.Errorf("%s: detail %s is not declared", w.ID, d)
			}
			if len(spec.DefaultIn) != 0 {
				t.Errorf("detail %s must not be in a preset", d)
			}
			if _, ok := detailParent[d]; !ok || newDetailSampler(d, module.Runtime{}, nil) == nil {
				t.Errorf("detail %s has no sampler", d)
			}
			referenced[d] = true
		}
	}
	for _, s := range detailSpecs() {
		if !referenced[s.ID] {
			t.Errorf("%s is not the detail of any widget", s.ID)
		}
	}
}

func TestCPUInfoAndCoresSamplers(t *testing.T) {
	f := newFx(t, nil)
	info, cores := &cpuInfoSampler{rt: f.rt}, &cpuCoresSampler{rt: f.rt}
	info.sample(f.clk.Now())
	cores.sample(f.clk.Now())
	st := statMap(f.rec.last(idCPUInfo))
	if st["model"].Value != "Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz" || st["cores"].Value != "4 logical" {
		t.Errorf("%+v", st)
	}
	if st["clock"].Value != "2633 MHz avg, 3100 MHz max" { // (2400+2399.998+3100.5)/3, cpu3 reports no clock
		t.Errorf("clock = %q", st["clock"].Value)
	}
	if !strings.HasPrefix(st["load avg"].Value, "0.42  ") || st["uptime"].Value != "14d 6h 56m" {
		t.Errorf("load/uptime: %+v", st)
	}
	if _, ok := st["user"]; ok {
		t.Error("time split needs a baseline")
	}
	if f.rec.count(idCPUCores) != 0 {
		t.Error("cores needs a baseline")
	}

	f.tick()
	// cpu0: +100 user +100 idle -> 50%; cpu1 untouched (no elapsed time -> "-")
	edit(t, f.root, "stat", "cpu  4705 150", "cpu  4805 150")
	edit(t, f.root, "stat", "cpu0 1200 40 300 4000", "cpu0 1300 40 300 4100")
	edit(t, f.root, "stat", "cpu1 1100 30 250 4100", "cpu1 1100 30 250 4100")
	edit(t, f.root, "stat", "16250", "16450")
	info.sample(f.clk.Now())
	cores.sample(f.clk.Now())
	st = statMap(f.rec.last(idCPUInfo))
	if st["user"].Value != "33.3%" || st["idle"].Value != "66.7%" {
		t.Errorf("split: user=%q idle=%q", st["user"].Value, st["idle"].Value)
	}
	td := f.rec.last(idCPUCores).(module.TableData)
	if len(td.Rows) != 4 || td.Rows[0][0].Text != "cpu0" || td.Rows[0][1].Text != "50.0%" || td.Rows[0][2].Text != "2400" {
		t.Errorf("%+v", td.Rows)
	}
	if td.Rows[1][1].Text != "-" || td.Rows[3][2].Text != "-" {
		t.Errorf("idle core / unknown clock: %+v", td.Rows)
	}
}

func TestMemInfoSampler(t *testing.T) {
	f := newFx(t, nil)
	if err := (&memInfoSampler{rt: f.rt}).sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	st := statMap(f.rec.last(idMemInfo))
	if st["total"].Value != "15.6G" || !strings.HasPrefix(st["used"].Value, "5.9G (37.5%)") {
		t.Errorf("%+v", st)
	}
	if !strings.Contains(st["swap"].Value, "of") {
		t.Errorf("swap = %q", st["swap"].Value)
	}
	edit(t, f.root, "meminfo", "SwapTotal:", "SwapTotal:      0 kB\nXSwapTotal:")
	f.tick()
	(&memInfoSampler{rt: f.rt}).sample(f.clk.Now())
	if v := statMap(f.rec.last(idMemInfo))["swap"].Value; v != "none" {
		t.Errorf("no swap = %q", v)
	}
}

func TestMountsSampler(t *testing.T) {
	f := newFx(t, nil)
	if err := (&mountsSampler{rt: f.rt}).sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	td := f.rec.last(idDiskMounts).(module.TableData)
	if len(td.Rows) != 2 { // sysfs, proc and tmpfs are pseudo filesystems
		t.Fatalf("%d rows: %+v", len(td.Rows), td.Rows)
	}
	if td.Rows[0][0].Text != "/" || td.Rows[1][0].Text != "/mnt/my data" {
		t.Errorf("order/unescape: %+v", td.Rows)
	}
	if td.Rows[0][3].Text == "n/a" || td.Rows[1][3].Text != "n/a" { // "/" exists on the test machine, the other path does not
		t.Errorf("statfs: %+v", td.Rows)
	}
}

func TestIsPartition(t *testing.T) {
	all := map[string]module.DiskStat{"sda": {}, "sda1": {}, "nvme0n1": {}, "nvme0n1p2": {}, "sdb": {}, "dm-0": {}}
	for name, want := range map[string]bool{"sda1": true, "nvme0n1p2": true, "sda": false, "nvme0n1": false, "sdb": false, "dm-0": false} {
		if isPartition(name, all) != want {
			t.Errorf("%s -> %v", name, !want)
		}
	}
}

func TestDiskIOSampler(t *testing.T) {
	f := newFx(t, nil)
	s := &diskIOSampler{rt: f.rt}
	s.sample(f.clk.Now())
	f.tick()
	// sda: +2048 sectors read (1 MiB), +4096 written (2 MiB), +50 reads +50 writes, 500 ms busy
	edit(t, f.root, "diskstats", "sda 10000 500 800000 4000 20000 1000 1600000 9000 0 12000", "sda 10050 500 802048 4000 20050 1000 1604096 9000 0 12500")
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	td := f.rec.last(idDiskIO).(module.TableData)
	if len(td.Rows) != 2 { // sda1 is a partition, loop0 is virtual
		t.Fatalf("%+v", td.Rows)
	}
	sda := td.Rows[1]
	if td.Rows[0][0].Text != "nvme0n1" || sda[0].Text != "sda" || sda[1].Text != "1.0M" || sda[2].Text != "2.0M" || sda[3].Text != "100" || sda[4].Text != "50%" {
		t.Errorf("%+v", sda)
	}
}

func TestIfaceSampler(t *testing.T) {
	f := newFx(t, nil)
	s := &ifaceSampler{rt: f.rt}
	s.sample(f.clk.Now())
	if f.rec.count(idNetIfaces) != 0 {
		t.Fatal("baseline only")
	}
	f.tick()
	edit(t, f.root, "net/dev", "9876543    65432", "10876543    65432")
	if err := s.sample(f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	td := f.rec.last(idNetIfaces).(module.TableData)
	if len(td.Rows) != 2 || td.Rows[0][0].Text != "eth0" || td.Rows[1][0].Text != "lo" {
		t.Fatalf("real interfaces first: %+v", td.Rows)
	}
	e := td.Rows[0]
	if e[1].Text != "977K" || e[2].Text != "0B" || e[5].Text != "3" || e[5].Severity != module.SevWarn {
		t.Errorf("%+v", e)
	}
}

func TestStatfsGuardTimesOutOnHungMount(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	p := hungProc{block: block, calls: new(atomic.Int32)}
	var g statfsGuard
	if _, err := g.statfs(p, "/mnt/dead"); err == nil {
		t.Fatal("expected a timeout error")
	}
	if _, err := g.statfs(p, "/mnt/dead"); err == nil { // still stuck: reuse the pending call
		t.Fatal("expected a timeout error again")
	}
	if p.calls.Load() != 1 {
		t.Errorf("statfs called %d times, want 1", p.calls.Load())
	}
}

type hungProc struct {
	module.ProcFS
	block chan struct{}
	calls *atomic.Int32
}

func (h hungProc) Statfs(string) (module.FSUsage, error) {
	h.calls.Add(1)
	<-h.block
	return module.FSUsage{}, nil
}

func TestGroupByProgram(t *testing.T) {
	procs := []module.Process{
		{PID: 1, Comm: "php-fpm", RSSPages: 100}, {PID: 2, Comm: "php-fpm", RSSPages: 300}, {PID: 3, Comm: "php-fpm", RSSPages: 200},
		{PID: 4, Comm: "mysqld", RSSPages: 500}, {PID: 5, Comm: "kthreadd", RSSPages: 0}, {PID: 6, Comm: "nginx", RSSPages: 10},
	}
	got := groupByProgram(procs, 1000, 2)
	if len(got) != 2 {
		t.Fatalf("limit: %+v", got)
	}
	if g := got[0]; g.comm != "php-fpm" || g.n != 3 || g.rss != 600000 || g.bigID != 2 || g.big != 300000 {
		t.Errorf("php-fpm group %+v", g)
	}
	if got[1].comm != "mysqld" { // kernel threads (no resident memory) are left out
		t.Errorf("second %+v", got[1])
	}
}
