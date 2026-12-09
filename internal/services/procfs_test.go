package services

import (
	"github.com/stacktop/stacktop/pkg/module"
	"testing"
	"time"
)

const fixtures = "../../testdata/proc"

func newFixtureProc() *ProcFS { return NewProcFS(fixtures, &FakeClock{T: time.Unix(1700000000, 0)}) }

func TestProcStat(t *testing.T) {
	s, err := newFixtureProc().Stat()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Cores) != 4 {
		t.Errorf("cores = %d", len(s.Cores))
	}
	if s.Total.User != 4705 || s.Total.Steal != 10 {
		t.Errorf("total = %+v", s.Total)
	}
	if s.Total.Busy() != 4705+150+1120+30+45+10 {
		t.Errorf("busy = %d", s.Total.Busy())
	}
}

func TestProcStatShortColumns(t *testing.T) {
	s, err := ParseStat([]byte("cpu 1 2 3 4\n"))
	if err != nil || s.Total.Idle != 4 || s.Total.Steal != 0 {
		t.Fatalf("%+v %v", s, err)
	}
	if _, err := ParseStat([]byte("intr 1\n")); err == nil {
		t.Error("expected error without cpu line")
	}
}

func TestProcMemInfo(t *testing.T) {
	m, err := newFixtureProc().MemInfo()
	if err != nil {
		t.Fatal(err)
	}
	if m.Total != 16384000*1024 || m.Available != 10240000*1024 || m.SwapFree != 2000000*1024 {
		t.Errorf("%+v", m)
	}
	m2, _ := ParseMemInfo([]byte("MemTotal: 100 kB\nMemFree: 10 kB\nBuffers: 5 kB\nCached: 20 kB\n"))
	if m2.Available != 35*1024 {
		t.Errorf("fallback available = %d", m2.Available)
	}
}

func TestProcLoadUptimeHostname(t *testing.T) {
	p := newFixtureProc()
	l, err := p.LoadAvg()
	if err != nil || l.One != 0.42 || l.Fifteen != 0.30 {
		t.Errorf("%+v %v", l, err)
	}
	u, err := p.Uptime()
	if err != nil || u.Round(time.Second) != 1234568*time.Second {
		t.Errorf("%v %v", u, err)
	}
	if h, _ := p.Hostname(); h != "web-dev-01" {
		t.Errorf("hostname %q", h)
	}
}

func TestProcNetDev(t *testing.T) {
	n, err := newFixtureProc().NetDev()
	if err != nil || len(n) != 2 {
		t.Fatalf("%v %v", n, err)
	}
	if n[1].Name != "eth0" || n[1].RxBytes != 9876543 || n[1].TxBytes != 1234567 || n[1].RxErrs != 2 || n[1].TxPackets != 43210 {
		t.Errorf("%+v", n[1])
	}
}

func TestProcDiskStats(t *testing.T) {
	d, err := newFixtureProc().DiskStats()
	if err != nil || len(d) != 4 {
		t.Fatalf("%v %v", d, err)
	}
	if d[0].Name != "sda" || d[0].Reads != 10000 || d[0].ReadSectors != 800000 || d[0].WriteSectors != 1600000 || d[0].IOMillis != 12000 {
		t.Errorf("%+v", d[0])
	}
}

func TestProcMounts(t *testing.T) {
	m, err := newFixtureProc().Mounts()
	if err != nil || len(m) != 5 {
		t.Fatalf("%v %v", m, err)
	}
	if m[4].Path != "/mnt/my data" || m[2].FSType != "ext4" {
		t.Errorf("%+v", m)
	}
}

func TestProcCache(t *testing.T) {
	clk := &FakeClock{T: time.Unix(1, 0)}
	p := NewProcFS(t.TempDir(), clk)
	if _, err := p.LoadAvg(); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestStatfs(t *testing.T) {
	u, err := newFixtureProc().Statfs("/")
	if err != nil || u.Total == 0 {
		t.Errorf("%+v %v", u, err)
	}
}

func TestProcessesFixture(t *testing.T) {
	ps, err := newFixtureProc().Processes()
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 { // pid 777 is garbage and skipped, "net"/"sys" are not pids
		t.Fatalf("got %d processes: %+v", len(ps), ps)
	}
	byPID := map[int]module.Process{}
	for _, p := range ps {
		byPID[p.PID] = p
	}
	if p := byPID[1]; p.Comm != "systemd" || p.UTime != 150 || p.STime != 50 || p.Threads != 1 || p.RSSPages != 3000 || p.State != 'S' {
		t.Errorf("pid 1: %+v", p)
	}
	if p := byPID[4242]; p.Comm != "php-fpm: pool (www)" || p.UTime != 4000 || p.STime != 1000 || p.Threads != 8 || p.RSSPages != 25000 || p.State != 'R' {
		t.Errorf("pid 4242: %+v", p)
	}
}

func TestParsePidStatErrors(t *testing.T) {
	for _, in := range []string{"", "1 systemd S", "1 (x) S 1 2"} {
		if _, err := ParsePidStat([]byte(in)); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
}

func TestProcCPUInfo(t *testing.T) {
	ci, err := newFixtureProc().CPUInfo()
	if err != nil {
		t.Fatal(err)
	}
	if ci.Model != "Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz" || len(ci.MHz) != 4 {
		t.Fatalf("%+v", ci)
	}
	if ci.MHz[0] != 2400 || ci.MHz[2] != 3100.5 || ci.MHz[3] != 0 {
		t.Errorf("mhz = %v", ci.MHz)
	}
	arm := ParseCPUInfo([]byte("processor : 0\nBogoMIPS : 108.00\n\nHardware : BCM2711\nModel : Raspberry Pi 4 Model B\n"))
	if arm.Model != "Raspberry Pi 4 Model B" || len(arm.MHz) != 1 {
		t.Errorf("arm = %+v", arm)
	}
}
