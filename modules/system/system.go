// Package system provides CPU, memory, disk, network and process widgets from
// /proc and statfs. Nothing is executed; nothing needs root.
package system

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

// Default per-metric intervals (SPEC §3 rule 4).
var defaultIntervals = map[string]time.Duration{
	"cpu": time.Second, "network": time.Second, "memory": 2 * time.Second,
	"disk": 10 * time.Second, "processes": 3 * time.Second,
}

const (
	minInterval = 200 * time.Millisecond
	// A second sample shortly after start so rate-based widgets show a value
	// quickly. It must exceed the ProcFS cache TTL or it would read stale data.
	quickSample = 500 * time.Millisecond
	maxProcRows = 25
)

// Module implements module.Module.
type Module struct {
	net    *netView
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New returns the system module.
func New() *Module { return &Module{net: &netView{}} }

// Name implements module.Module.
func (*Module) Name() string { return "system" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"default", "prod", "dev", "tv"}
	return append([]module.WidgetSpec{
		{ID: "system.cpu", Title: "cpu", Type: module.Gauge, Description: "CPU utilization", DefaultIn: def,
			Detail: []string{idCPUInfo, idCPUCores, idCPUTop}},
		{ID: "system.memory", Title: "memory", Type: module.Gauge, Description: "Memory in use (excluding reclaimable cache)", DefaultIn: def,
			Detail: []string{idMemInfo, idMemTop}},
		{ID: "system.disk", Title: "disk", Type: module.Gauge, Description: "Filesystem usage (modules.system.disk_path, default /)", DefaultIn: def,
			Detail: []string{idDiskMounts, idDiskIO}},
		{ID: idNetwork, Title: "network", Type: module.Sparkline, Description: "Network throughput (all physical interfaces, or the one picked with [ ])", DefaultIn: def,
			Detail:   []string{idNetIfaces, idNetTop, idConns},
			Controls: []module.ControlSpec{{ID: ctlIface, Label: "interface", Kind: module.Select, Key: "[ ]", Description: "Show one network interface"}}},
		{ID: "system.processes", Title: "processes", Type: module.Table, Description: "Top processes by CPU", DefaultIn: []string{"prod"}},
	}, detailSpecs()...)
}

// Detect implements module.Module. The system module applies to every Linux
// server that has /proc.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	if _, err := env.ReadFile("/proc/stat"); err != nil {
		return module.Detection{Hint: "/proc is not readable; the system module needs a Linux /proc"}
	}
	d := module.Detection{Found: true, Confidence: 1}
	if b, err := env.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		d.Version = strings.TrimSpace(string(b))
	}
	return d
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return fmt.Errorf("system: already started")
	}
	proc := rt.Services.Proc()
	if _, err := proc.Stat(); err != nil {
		return fmt.Errorf("cannot read /proc: %w", err)
	}
	ctx, m.cancel = context.WithCancel(ctx)
	m.net.bind(rt)
	intervals := rt.Config.Sub("intervals")
	for _, id := range rt.Widgets {
		name := strings.TrimPrefix(id, "system.")
		if parent, ok := detailParent[id]; ok {
			name = parent
		}
		var s sampler
		switch id {
		case "system.cpu":
			s = &cpuSampler{rt: rt}
		case "system.memory":
			s = &memSampler{rt: rt}
		case "system.disk":
			s = &diskSampler{rt: rt, path: rt.Config.String("disk_path", "/")}
		case "system.network":
			s = &netSampler{rt: rt, view: m.net}
		case "system.processes":
			s = &procSampler{rt: rt}
		default:
			if s = newDetailSampler(id, rt, m.net); s == nil {
				continue
			}
		}
		every := max(intervals.Duration(name, defaultIntervals[name]), minInterval)
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			runSampler(ctx, rt, every, s)
		}()
	}
	return nil
}

// Stop implements module.Module.
func (m *Module) Stop() error {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
	return nil
}

// sampler takes one sample and may emit. The first call establishes the
// baseline for rate-based metrics.
type sampler interface {
	sample(now time.Time) error
}

func runSampler(ctx context.Context, rt module.Runtime, every time.Duration, s sampler) {
	var failing bool
	do := func() {
		err := s.sample(rt.Services.Clock().Now())
		switch {
		case err != nil && !failing:
			failing = true
			rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: err.Error()})
		case err == nil && failing:
			failing = false
			rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
		}
	}
	do()
	if every > quickSample {
		select {
		case <-ctx.Done():
			return
		case <-time.After(quickSample):
		}
		do()
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			do()
		}
	}
}

// ---- cpu ----

type cpuSampler struct {
	rt   module.Runtime
	prev module.CPUTimes
	have bool
}

// cpuPercent is the busy share between two samples, or ok=false if no time
// has passed.
func cpuPercent(prev, cur module.CPUTimes) (float64, bool) {
	dt := cur.Total() - prev.Total()
	if dt == 0 || cur.Total() < prev.Total() {
		return 0, false
	}
	return float64(cur.Busy()-prev.Busy()) / float64(dt) * 100, true
}

func (s *cpuSampler) sample(time.Time) error {
	st, err := s.rt.Services.Proc().Stat()
	if err != nil {
		return err
	}
	if s.have {
		if pct, ok := cpuPercent(s.prev, st.Total); ok {
			s.rt.Emit.Emit("system.cpu", module.GaugeData{
				Label: fmt.Sprintf("%d cores", len(st.Cores)), Value: pct, Max: 100, Unit: "%",
			})
		}
	}
	s.prev, s.have = st.Total, true
	return nil
}

// ---- memory ----

type memSampler struct{ rt module.Runtime }

func (s *memSampler) sample(time.Time) error {
	m, err := s.rt.Services.Proc().MemInfo()
	if err != nil {
		return err
	}
	s.rt.Emit.Emit("system.memory", module.GaugeData{
		Label: "memory", Value: float64(m.Total - min(m.Available, m.Total)), Max: float64(m.Total), Unit: "B",
	})
	return nil
}

// ---- disk ----

type diskSampler struct {
	rt   module.Runtime
	path string
}

func (s *diskSampler) sample(time.Time) error {
	u, err := s.rt.Services.Proc().Statfs(s.path)
	if err != nil {
		return fmt.Errorf("statfs %s: %w", s.path, err)
	}
	used := u.Total - min(u.Free, u.Total)
	size := used + u.Avail // what df calls "size": excludes root-reserved blocks
	s.rt.Emit.Emit("system.disk", module.GaugeData{Label: s.path, Value: float64(used), Max: float64(size), Unit: "B"})
	return nil
}

// ---- network ----

type netSampler struct {
	view   *netView // nil: all physical interfaces
	last   string
	rt     module.Runtime
	prevRx uint64
	prevTx uint64
	prevAt time.Time
	have   bool
}

// physicalIface filters out loopback and virtual interfaces whose traffic would
// be counted twice (container bridges and veth pairs).
func physicalIface(name string) bool {
	switch {
	case name == "lo", strings.HasPrefix(name, "veth"), strings.HasPrefix(name, "docker"),
		strings.HasPrefix(name, "br-"), strings.HasPrefix(name, "virbr"), strings.HasPrefix(name, "cni"),
		strings.HasPrefix(name, "flannel"), strings.HasPrefix(name, "cali"):
		return false
	}
	return true
}

func ifaceLabel(sel string) string {
	if sel == "" {
		return ""
	}
	return sel + "  "
}

func (s *netSampler) sample(now time.Time) error {
	ifs, err := s.rt.Services.Proc().NetDev()
	if err != nil {
		return err
	}
	sel := s.view.selected()
	if sel != s.last { // another set of counters: the old baseline means nothing
		s.have, s.last = false, sel
	}
	var rx, tx uint64
	for _, i := range ifs {
		if (sel == "" && physicalIface(i.Name)) || (sel != "" && i.Name == sel) {
			rx += i.RxBytes
			tx += i.TxBytes
		}
	}
	if s.have {
		dt := now.Sub(s.prevAt).Seconds()
		if dt > 0 && rx >= s.prevRx && tx >= s.prevTx { // skip counter resets
			rxRate, txRate := float64(rx-s.prevRx)/dt, float64(tx-s.prevTx)/dt
			s.rt.Emit.Emit("system.network", module.SparklineData{
				Label: ifaceLabel(sel) + fmt.Sprintf("↓%s/s ↑%s/s", module.FormatBytes(rxRate), module.FormatBytes(txRate)),
				Point: rxRate + txRate, Unit: "B/s",
			})
		}
	}
	s.prevRx, s.prevTx, s.prevAt, s.have = rx, tx, now, true
	return nil
}

// ---- processes ----

type procSampler struct {
	rt        module.Runtime
	id        string         // widget to fill; system.processes when empty
	prev      map[int]uint64 // pid -> utime+stime
	prevTotal uint64
}

type procRow struct {
	pid  int
	comm string
	cpu  float64
	rss  uint64
}

// topProcesses computes CPU% per process between two samples (like top: 100%
// is one fully used core) and returns them sorted by CPU, then memory.
func topProcesses(prev map[int]uint64, prevTotal, curTotal uint64, ncpu int, procs []module.Process, limit int) []procRow {
	dTotal := curTotal - prevTotal
	rows := make([]procRow, 0, len(procs))
	for _, p := range procs {
		r := procRow{pid: p.PID, comm: p.Comm, rss: p.RSSPages * uint64(os.Getpagesize())}
		if before, ok := prev[p.PID]; ok && dTotal > 0 && curTotal > prevTotal {
			if now := p.UTime + p.STime; now >= before {
				r.cpu = float64(now-before) / float64(dTotal) * float64(ncpu) * 100
			}
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].cpu != rows[j].cpu {
			return rows[i].cpu > rows[j].cpu
		}
		if rows[i].rss != rows[j].rss {
			return rows[i].rss > rows[j].rss
		}
		return rows[i].pid < rows[j].pid
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

func (s *procSampler) sample(time.Time) error {
	proc := s.rt.Services.Proc()
	st, err := proc.Stat()
	if err != nil {
		return err
	}
	procs, err := proc.Processes()
	if err != nil {
		return err
	}
	cur := make(map[int]uint64, len(procs))
	for _, p := range procs {
		cur[p.PID] = p.UTime + p.STime
	}
	if s.prev != nil {
		rows := topProcesses(s.prev, s.prevTotal, st.Total.Total(), len(st.Cores), procs, maxProcRows)
		td := module.TableData{Columns: []module.Column{
			{Title: "PID", Align: module.AlignRight}, {Title: "CPU%", Align: module.AlignRight},
			{Title: "MEM", Align: module.AlignRight}, {Title: "COMMAND"},
		}}
		for _, r := range rows {
			sev := module.SevNone
			if r.cpu >= 80 {
				sev = module.SevWarn
			}
			td.Rows = append(td.Rows, []module.Cell{
				{Text: fmt.Sprint(r.pid)}, {Text: fmt.Sprintf("%.1f", r.cpu), Severity: sev},
				{Text: module.FormatBytes(float64(r.rss))}, {Text: r.comm},
			})
		}
		s.rt.Emit.Emit(cmp.Or(s.id, "system.processes"), td)
	}
	s.prev, s.prevTotal = cur, st.Total.Total()
	return nil
}
