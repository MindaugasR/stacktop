package system

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Detail widgets are shown below their parent when it is zoomed with Enter.
// They are not in any preset; the core makes them visible (and so starts
// collecting them) only while zoomed.
const (
	idCPUInfo    = "system.cpu.info"
	idCPUCores   = "system.cpu.cores"
	idMemInfo    = "system.memory.info"
	idMemTop     = "system.memory.top"
	idCPUTop     = "system.cpu.top"
	idDiskMounts = "system.disk.mounts"
	idDiskIO     = "system.disk.io"
	idNetIfaces  = "system.network.ifaces"
	idNetTop     = "system.network.top"
)

func detailSpecs() []module.WidgetSpec {
	return []module.WidgetSpec{
		{ID: idCPUInfo, Title: "cpu info", Type: module.Stat, Description: "CPU model, clock, load average and time split"},
		{ID: idCPUCores, Title: "cpu cores", Type: module.Table, Description: "Utilization and clock per logical CPU"},
		{ID: idCPUTop, Title: "busiest processes", Type: module.Table, Description: "Processes by CPU (100% = one core), like top"},
		{ID: idMemTop, Title: "memory by program", Type: module.Table, Description: "Resident memory per program, all its processes added up. Shared pages count once per process, so a pool of workers shows more than it really takes"},
		{ID: idMemInfo, Title: "memory details", Type: module.Stat, Description: "Memory and swap breakdown"},
		{ID: idDiskMounts, Title: "mounts", Type: module.Table, Description: "Mounted filesystems and their usage"},
		{ID: idDiskIO, Title: "disk i/o", Type: module.Table, Description: "Throughput and busy time per block device"},
		{ID: idNetIfaces, Title: "interfaces", Type: module.Table, Description: "Rates, totals and errors per network interface"},
		{ID: idNetTop, Title: "busiest connections", Type: module.Table, Description: "TCP connections by traffic, with bytes per second and totals"},
		{ID: idConns, Title: "connections", Type: module.LogStream, Description: "TCP connections opening and closing, with direction and interface"},
	}
}

// detailParent maps a detail widget to the interval key of its parent.
var detailParent = map[string]string{
	idCPUInfo: "cpu", idCPUCores: "cpu", idCPUTop: "cpu", idMemInfo: "memory", idMemTop: "memory",
	idDiskMounts: "disk", idDiskIO: "disk", idNetIfaces: "network", idNetTop: "network", idConns: "network",
}

func newDetailSampler(id string, rt module.Runtime, view *netView) sampler {
	switch id {
	case idCPUInfo:
		return &cpuInfoSampler{rt: rt}
	case idCPUCores:
		return &cpuCoresSampler{rt: rt}
	case idMemInfo:
		return &memInfoSampler{rt: rt}
	case idMemTop:
		return &memTopSampler{rt: rt}
	case idCPUTop:
		return &procSampler{rt: rt, id: idCPUTop}
	case idDiskMounts:
		return &mountsSampler{rt: rt}
	case idDiskIO:
		return &diskIOSampler{rt: rt}
	case idNetIfaces:
		return &ifaceSampler{rt: rt, view: view}
	case idNetTop:
		return &topConnSampler{rt: rt, view: view}
	case idConns:
		return &connSampler{rt: rt, view: view}
	}
	return nil
}

// ---- helpers ----

func pctStr(v float64) string { return fmt.Sprintf("%.1f%%", v) }

func sevForPct(p float64) module.Severity {
	switch {
	case p >= 90:
		return module.SevError
	case p >= 75:
		return module.SevWarn
	}
	return module.SevNone
}

func humanUptime(d time.Duration) string {
	d = d.Round(time.Minute)
	days, h, m := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %dm", days, h, m)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}

func rate(cur, prev uint64, dt float64) float64 {
	if dt <= 0 || cur < prev {
		return 0
	}
	return float64(cur-prev) / dt
}

// ---- cpu info ----

type cpuInfoSampler struct {
	rt   module.Runtime
	prev module.CPUTimes
	have bool
}

// share is part as a percentage of whole.
func share(part, whole uint64) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole) * 100
}

func (s *cpuInfoSampler) sample(time.Time) error {
	p := s.rt.Services.Proc()
	st, err := p.Stat()
	if err != nil {
		return err
	}
	items := []module.KV{}
	if ci, err := p.CPUInfo(); err == nil && ci.Model != "" {
		items = append(items, module.KV{Key: "model", Value: ci.Model})
	}
	items = append(items, module.KV{Key: "cores", Value: fmt.Sprintf("%d logical", len(st.Cores))})
	if ci, err := p.CPUInfo(); err == nil {
		var sum, top float64
		var n int
		for _, mhz := range ci.MHz {
			if mhz > 0 {
				sum += mhz
				top = max(top, mhz)
				n++
			}
		}
		if n > 0 {
			items = append(items, module.KV{Key: "clock", Value: fmt.Sprintf("%.0f MHz avg, %.0f MHz max", sum/float64(n), top)})
		}
	}
	if l, err := p.LoadAvg(); err == nil {
		sev := module.SevNone
		if cores := float64(len(st.Cores)); cores > 0 && l.One > cores {
			sev = module.SevWarn
		}
		items = append(items, module.KV{Key: "load avg", Value: fmt.Sprintf("%.2f  %.2f  %.2f  (1/5/15 min)", l.One, l.Five, l.Fifteen), Severity: sev})
	}
	if u, err := p.Uptime(); err == nil {
		items = append(items, module.KV{Key: "uptime", Value: humanUptime(u)})
	}
	if s.have && st.Total.Total() > s.prev.Total() {
		dt := st.Total.Total() - s.prev.Total()
		d := func(cur, prev uint64) uint64 {
			if cur < prev {
				return 0
			}
			return cur - prev
		}
		cur, pv := st.Total, s.prev
		io := share(d(cur.IOWait, pv.IOWait), dt)
		steal := share(d(cur.Steal, pv.Steal), dt)
		items = append(items,
			module.KV{Key: "user", Value: pctStr(share(d(cur.User, pv.User), dt))},
			module.KV{Key: "system", Value: pctStr(share(d(cur.System, pv.System), dt))},
			module.KV{Key: "iowait", Value: pctStr(io), Severity: sevForPct(io * 2)}, // 45% iowait is already bad
			module.KV{Key: "steal", Value: pctStr(steal), Severity: sevForPct(steal * 4)},
			module.KV{Key: "nice", Value: pctStr(share(d(cur.Nice, pv.Nice), dt))},
			module.KV{Key: "irq", Value: pctStr(share(d(cur.IRQ+cur.SoftIRQ, pv.IRQ+pv.SoftIRQ), dt))},
			module.KV{Key: "idle", Value: pctStr(share(d(cur.Idle, pv.Idle), dt))},
		)
	}
	s.prev, s.have = st.Total, true
	s.rt.Emit.Emit(idCPUInfo, module.StatData{Items: items})
	return nil
}

// ---- cpu cores ----

type cpuCoresSampler struct {
	rt   module.Runtime
	prev []module.CPUTimes
}

func (s *cpuCoresSampler) sample(time.Time) error {
	p := s.rt.Services.Proc()
	st, err := p.Stat()
	if err != nil {
		return err
	}
	var mhz []float64
	if ci, err := p.CPUInfo(); err == nil {
		mhz = ci.MHz
	}
	if len(s.prev) == len(st.Cores) {
		td := module.TableData{Columns: []module.Column{
			{Title: "CORE"}, {Title: "USAGE", Align: module.AlignRight}, {Title: "MHz", Align: module.AlignRight},
		}}
		for i, c := range st.Cores {
			usage, clock := "-", "-"
			sev := module.SevNone
			if pct, ok := cpuPercent(s.prev[i], c); ok {
				usage, sev = pctStr(pct), sevForPct(pct)
			}
			if i < len(mhz) && mhz[i] > 0 {
				clock = fmt.Sprintf("%.0f", mhz[i])
			}
			td.Rows = append(td.Rows, []module.Cell{
				{Text: fmt.Sprintf("cpu%d", i)}, {Text: usage, Severity: sev}, {Text: clock},
			})
		}
		s.rt.Emit.Emit(idCPUCores, td)
	}
	s.prev = append(s.prev[:0], st.Cores...)
	return nil
}

// ---- memory info ----

type memInfoSampler struct{ rt module.Runtime }

func (s *memInfoSampler) sample(time.Time) error {
	m, err := s.rt.Services.Proc().MemInfo()
	if err != nil {
		return err
	}
	used := m.Total - min(m.Available, m.Total)
	b := func(v uint64) string { return module.FormatBytes(float64(v)) }
	items := []module.KV{
		{Key: "total", Value: b(m.Total)},
		{Key: "used", Value: fmt.Sprintf("%s (%s)", b(used), pctStr(share(used, m.Total))), Severity: sevForPct(share(used, m.Total))},
		{Key: "available", Value: b(m.Available)},
		{Key: "free", Value: b(m.Free)},
		{Key: "buffers", Value: b(m.Buffers)},
		{Key: "cached", Value: b(m.Cached)},
	}
	if m.SwapTotal == 0 {
		items = append(items, module.KV{Key: "swap", Value: "none"})
	} else {
		su := m.SwapTotal - min(m.SwapFree, m.SwapTotal)
		sev := module.SevNone
		if p := share(su, m.SwapTotal); p >= 50 {
			sev = module.SevWarn
		}
		items = append(items, module.KV{Key: "swap", Value: fmt.Sprintf("%s of %s (%s)", b(su), b(m.SwapTotal), pctStr(share(su, m.SwapTotal))), Severity: sev})
	}
	s.rt.Emit.Emit(idMemInfo, module.StatData{Items: items})
	return nil
}

// ---- mounts ----

// pseudoFS are filesystems that are not storage; listing them would only be noise.
var pseudoFS = map[string]bool{
	"proc": true, "sysfs": true, "tmpfs": true, "devtmpfs": true, "devpts": true, "cgroup": true, "cgroup2": true,
	"mqueue": true, "securityfs": true, "debugfs": true, "tracefs": true, "pstore": true, "bpf": true,
	"configfs": true, "fusectl": true, "hugetlbfs": true, "autofs": true, "binfmt_misc": true, "ramfs": true,
	"efivarfs": true, "overlay": true, "squashfs": true, "nsfs": true, "rpc_pipefs": true, "selinuxfs": true,
	"fuse.gvfsd-fuse": true, "fuse.portal": true, "fuse.snapfuse": true, "fuse.squashfuse": true, "devfs": true, "fdescfs": true,
}

type mountsSampler struct {
	rt module.Runtime
	sf statfsGuard
}

func (s *mountsSampler) sample(time.Time) error {
	p := s.rt.Services.Proc()
	mounts, err := p.Mounts()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var list []module.Mount
	for _, m := range mounts {
		if pseudoFS[m.FSType] {
			continue
		}
		if strings.HasPrefix(m.Device, "/") { // bind mounts show the same device twice
			if seen[m.Device] {
				continue
			}
			seen[m.Device] = true
		}
		list = append(list, m)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	td := module.TableData{Columns: []module.Column{
		{Title: "MOUNT"}, {Title: "DEVICE"}, {Title: "TYPE"},
		{Title: "SIZE", Align: module.AlignRight}, {Title: "USED", Align: module.AlignRight},
		{Title: "AVAIL", Align: module.AlignRight}, {Title: "USE%", Align: module.AlignRight},
	}}
	for _, m := range list {
		row := []module.Cell{{Text: m.Path}, {Text: m.Device}, {Text: m.FSType}}
		u, err := s.sf.statfs(p, m.Path)
		if err != nil {
			row = append(row, module.Cell{Text: "n/a", Severity: module.SevWarn}, module.Cell{Text: "-"}, module.Cell{Text: "-"}, module.Cell{Text: "-"})
		} else {
			used := u.Total - min(u.Free, u.Total)
			size := used + u.Avail
			pct := share(used, size)
			row = append(row,
				module.Cell{Text: module.FormatBytes(float64(size))}, module.Cell{Text: module.FormatBytes(float64(used))},
				module.Cell{Text: module.FormatBytes(float64(u.Avail))}, module.Cell{Text: pctStr(pct), Severity: sevForPct(pct)})
		}
		td.Rows = append(td.Rows, row)
	}
	s.rt.Emit.Emit(idDiskMounts, td)
	return nil
}

// statfsGuard keeps a hung mount (dead NFS server) from blocking the sampler:
// a statfs that takes longer than the timeout reports an error, and while it is
// still stuck no second call is started for that path.
type statfsGuard struct {
	mu      sync.Mutex
	pending map[string]chan result
}

type result struct {
	u   module.FSUsage
	err error
}

const statfsTimeout = 750 * time.Millisecond

func (g *statfsGuard) statfs(p module.ProcFS, path string) (module.FSUsage, error) {
	g.mu.Lock()
	if g.pending == nil {
		g.pending = map[string]chan result{}
	}
	ch, busy := g.pending[path]
	if !busy {
		ch = make(chan result, 1)
		g.pending[path] = ch
		go func() {
			u, err := p.Statfs(path)
			ch <- result{u, err}
		}()
	}
	g.mu.Unlock()
	select {
	case r := <-ch:
		g.mu.Lock()
		delete(g.pending, path)
		g.mu.Unlock()
		return r.u, r.err
	case <-time.After(statfsTimeout):
		return module.FSUsage{}, fmt.Errorf("statfs %s: no answer in %s", path, statfsTimeout)
	}
}

// ---- disk io ----

type diskIOSampler struct {
	rt     module.Runtime
	prev   map[string]module.DiskStat
	prevAt time.Time
}

// isPartition reports whether name is a partition of another listed device
// (sda1 of sda, nvme0n1p2 of nvme0n1).
func isPartition(name string, all map[string]module.DiskStat) bool {
	for parent := range all {
		if parent == name || !strings.HasPrefix(name, parent) {
			continue
		}
		rest := strings.TrimPrefix(name[len(parent):], "p")
		if rest != "" && strings.Trim(rest, "0123456789") == "" {
			return true
		}
	}
	return false
}

func virtualBlock(name string) bool {
	return strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "zram")
}

func (s *diskIOSampler) sample(now time.Time) error {
	stats, err := s.rt.Services.Proc().DiskStats()
	if err != nil {
		return err
	}
	cur := make(map[string]module.DiskStat, len(stats))
	for _, d := range stats {
		cur[d.Name] = d
	}
	if s.prev != nil {
		dt := now.Sub(s.prevAt).Seconds()
		td := module.TableData{Columns: []module.Column{
			{Title: "DEVICE"}, {Title: "READ/s", Align: module.AlignRight}, {Title: "WRITE/s", Align: module.AlignRight},
			{Title: "IOPS", Align: module.AlignRight}, {Title: "BUSY", Align: module.AlignRight},
		}}
		names := make([]string, 0, len(cur))
		for n, d := range cur {
			if virtualBlock(n) || isPartition(n, cur) || d.Reads+d.Writes == 0 {
				continue
			}
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			d, p := cur[n], s.prev[n]
			rd := rate(d.ReadSectors, p.ReadSectors, dt) * 512
			wr := rate(d.WriteSectors, p.WriteSectors, dt) * 512
			iops := rate(d.Reads+d.Writes, p.Reads+p.Writes, dt)
			busy := min(rate(d.IOMillis, p.IOMillis, dt)/10, 100) // ms per second -> percent
			td.Rows = append(td.Rows, []module.Cell{
				{Text: n}, {Text: module.FormatBytes(rd)}, {Text: module.FormatBytes(wr)},
				{Text: fmt.Sprintf("%.0f", iops)}, {Text: fmt.Sprintf("%.0f%%", busy), Severity: sevForPct(busy)},
			})
		}
		s.rt.Emit.Emit(idDiskIO, td)
	}
	s.prev, s.prevAt = cur, now
	return nil
}

// ---- network interfaces ----

type ifaceSampler struct {
	view   *netView
	rt     module.Runtime
	prev   map[string]module.NetIface
	prevAt time.Time
}

func (s *ifaceSampler) sample(now time.Time) error {
	ifs, err := s.rt.Services.Proc().NetDev()
	if err != nil {
		return err
	}
	cur := make(map[string]module.NetIface, len(ifs))
	for _, i := range ifs {
		cur[i.Name] = i
	}
	if s.prev != nil {
		dt := now.Sub(s.prevAt).Seconds()
		sorted := orderedIfaces(ifs)
		names := make([]string, len(sorted))
		for i, x := range sorted {
			names[i] = x.Name
		}
		sel := s.view.selected()
		if s.view != nil {
			s.view.setOptions(names)
		}
		td := module.TableData{Columns: []module.Column{
			{Title: "IFACE"}, {Title: "↓/s", Align: module.AlignRight}, {Title: "↑/s", Align: module.AlignRight},
			{Title: "RX TOTAL", Align: module.AlignRight}, {Title: "TX TOTAL", Align: module.AlignRight},
			{Title: "ERRORS", Align: module.AlignRight},
		}}
		for _, i := range sorted {
			p := s.prev[i.Name]
			sev := module.SevNone
			if i.RxErrs+i.TxErrs > 0 {
				sev = module.SevWarn
			}
			name := i.Name
			if name == sel {
				name = "▸" + name // the interface the network widget is showing
			}
			td.Rows = append(td.Rows, []module.Cell{
				{Text: name},
				{Text: module.FormatBytes(rate(i.RxBytes, p.RxBytes, dt))}, {Text: module.FormatBytes(rate(i.TxBytes, p.TxBytes, dt))},
				{Text: module.FormatBytes(float64(i.RxBytes))}, {Text: module.FormatBytes(float64(i.TxBytes))},
				{Text: fmt.Sprint(i.RxErrs + i.TxErrs), Severity: sev},
			})
		}
		s.rt.Emit.Emit(idNetIfaces, td)
	}
	s.prev, s.prevAt = cur, now
	return nil
}

// ---- memory by program ----

type memTopSampler struct{ rt module.Runtime }

type memGroup struct {
	comm  string
	n     int
	rss   uint64
	big   uint64 // the largest single process
	bigID int
}

// groupByProgram adds up the resident memory of processes with the same name,
// biggest first. Kernel threads have no resident memory and drop out.
func groupByProgram(procs []module.Process, pageSize uint64, limit int) []memGroup {
	by := map[string]*memGroup{}
	for _, p := range procs {
		if p.RSSPages == 0 {
			continue
		}
		g := by[p.Comm]
		if g == nil {
			g = &memGroup{comm: p.Comm}
			by[p.Comm] = g
		}
		r := p.RSSPages * pageSize
		g.n++
		g.rss += r
		if r > g.big {
			g.big, g.bigID = r, p.PID
		}
	}
	out := make([]memGroup, 0, len(by))
	for _, g := range by {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].rss != out[j].rss {
			return out[i].rss > out[j].rss
		}
		return out[i].comm < out[j].comm
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *memTopSampler) sample(time.Time) error {
	proc := s.rt.Services.Proc()
	m, err := proc.MemInfo()
	if err != nil {
		return err
	}
	procs, err := proc.Processes()
	if err != nil {
		return err
	}
	td := module.TableData{Columns: []module.Column{
		{Title: "PROGRAM"}, {Title: "PROCS", Align: module.AlignRight}, {Title: "MEM", Align: module.AlignRight},
		{Title: "% OF RAM", Align: module.AlignRight}, {Title: "BIGGEST", Align: module.AlignRight},
	}}
	for _, g := range groupByProgram(procs, uint64(os.Getpagesize()), maxProcRows) {
		pct := share(g.rss, m.Total)
		td.Rows = append(td.Rows, []module.Cell{
			{Text: g.comm}, {Text: fmt.Sprint(g.n)}, {Text: module.FormatBytes(float64(g.rss)), Severity: sevForPct(pct * 2)},
			{Text: pctStr(pct)}, {Text: fmt.Sprintf("%s (pid %d)", module.FormatBytes(float64(g.big)), g.bigID)},
		})
	}
	s.rt.Emit.Emit(idMemTop, td)
	return nil
}
