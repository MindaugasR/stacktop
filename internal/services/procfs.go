package services

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// cacheTTL: several modules asking for the same file within this window share
// one read and parse.
const cacheTTL = 400 * time.Millisecond

type cacheEntry[T any] struct {
	mu  sync.Mutex
	at  time.Time
	val T
	err error
	ok  bool
}

func (c *cacheEntry[T]) get(clk module.Clock, load func() (T, error)) (T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := clk.Now()
	if c.ok && now.Sub(c.at) < cacheTTL {
		return c.val, c.err
	}
	c.val, c.err = load()
	c.at, c.ok = now, true
	return c.val, c.err
}

// ProcFS reads /proc with short-lived caching. Root is configurable so tests
// can point it at fixtures.
type ProcFS struct {
	root string
	clk  module.Clock

	stat  cacheEntry[module.ProcStat]
	mem   cacheEntry[module.MemInfo]
	load  cacheEntry[module.LoadAvg]
	net   cacheEntry[[]module.NetIface]
	disk  cacheEntry[[]module.DiskStat]
	mount cacheEntry[[]module.Mount]
	procs cacheEntry[[]module.Process]
	cpui  cacheEntry[module.CPUInfo]
	tcp   cacheEntry[[]module.Conn]
	addrs cacheEntry[map[string][]netip.Addr]
	bytes cacheEntry[[]module.ConnBytes]

	ifaceAddrs func() (map[string][]netip.Addr, error)
	tcpBytes   func() ([]module.ConnBytes, error)
}

// NewProcFS returns a reader rooted at root (normally "/proc").
func NewProcFS(root string, clk module.Clock) *ProcFS {
	if clk == nil {
		clk = RealClock{}
	}
	return &ProcFS{root: root, clk: clk, ifaceAddrs: systemIfaceAddrs, tcpBytes: systemTCPBytes}
}

var _ module.ProcFS = (*ProcFS)(nil)

func (p *ProcFS) read(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(p.root, name))
}

// Stat implements module.ProcFS.
func (p *ProcFS) Stat() (module.ProcStat, error) {
	return p.stat.get(p.clk, func() (module.ProcStat, error) {
		b, err := p.read("stat")
		if err != nil {
			return module.ProcStat{}, err
		}
		return ParseStat(b)
	})
}

// MemInfo implements module.ProcFS.
func (p *ProcFS) MemInfo() (module.MemInfo, error) {
	return p.mem.get(p.clk, func() (module.MemInfo, error) {
		b, err := p.read("meminfo")
		if err != nil {
			return module.MemInfo{}, err
		}
		return ParseMemInfo(b)
	})
}

// LoadAvg implements module.ProcFS.
func (p *ProcFS) LoadAvg() (module.LoadAvg, error) {
	return p.load.get(p.clk, func() (module.LoadAvg, error) {
		b, err := p.read("loadavg")
		if err != nil {
			return module.LoadAvg{}, err
		}
		return ParseLoadAvg(b)
	})
}

// Uptime implements module.ProcFS.
func (p *ProcFS) Uptime() (time.Duration, error) {
	b, err := p.read("uptime")
	if err != nil {
		return 0, err
	}
	return ParseUptime(b)
}

// NetDev implements module.ProcFS.
func (p *ProcFS) NetDev() ([]module.NetIface, error) {
	return p.net.get(p.clk, func() ([]module.NetIface, error) {
		b, err := p.read("net/dev")
		if err != nil {
			return nil, err
		}
		return ParseNetDev(b)
	})
}

// DiskStats implements module.ProcFS.
func (p *ProcFS) DiskStats() ([]module.DiskStat, error) {
	return p.disk.get(p.clk, func() ([]module.DiskStat, error) {
		b, err := p.read("diskstats")
		if err != nil {
			return nil, err
		}
		return ParseDiskStats(b)
	})
}

// Mounts implements module.ProcFS.
func (p *ProcFS) Mounts() ([]module.Mount, error) {
	return p.mount.get(p.clk, func() ([]module.Mount, error) {
		b, err := p.read("mounts")
		if err != nil {
			return nil, err
		}
		return ParseMounts(b), nil
	})
}

// Statfs implements module.ProcFS. It queries the real filesystem.
func (p *ProcFS) Statfs(path string) (module.FSUsage, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return module.FSUsage{}, err
	}
	bs := uint64(s.Bsize)
	return module.FSUsage{Total: s.Blocks * bs, Free: s.Bfree * bs, Avail: s.Bavail * bs}, nil
}

// Hostname implements module.ProcFS.
func (p *ProcFS) Hostname() (string, error) {
	if b, err := p.read("sys/kernel/hostname"); err == nil {
		if h := strings.TrimSpace(string(b)); h != "" {
			return h, nil
		}
	}
	return os.Hostname()
}

// CPUInfo implements module.ProcFS.
func (p *ProcFS) CPUInfo() (module.CPUInfo, error) {
	return p.cpui.get(p.clk, func() (module.CPUInfo, error) {
		b, err := p.read("cpuinfo")
		if err != nil {
			return module.CPUInfo{}, err
		}
		return ParseCPUInfo(b), nil
	})
}

// ParseCPUInfo reads the model name (x86 "model name", ARM "Model"/"Hardware"
// as fallbacks) and one "cpu MHz" per logical CPU.
func ParseCPUInfo(b []byte) module.CPUInfo {
	var ci module.CPUInfo
	var armModel, armHardware string
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "model name":
			if ci.Model == "" {
				ci.Model = v
			}
		case "Model":
			armModel = v
		case "Hardware":
			armHardware = v
		case "processor":
			ci.MHz = append(ci.MHz, 0)
		case "cpu MHz":
			if f, err := strconv.ParseFloat(v, 64); err == nil && len(ci.MHz) > 0 {
				ci.MHz[len(ci.MHz)-1] = f
			}
		}
	}
	if ci.Model == "" {
		ci.Model = cmp.Or(armModel, armHardware) // "Model" names the board, "Hardware" only the SoC
	}
	return ci
}

// Processes implements module.ProcFS. Processes that vanish while being read
// are skipped silently.
func (p *ProcFS) Processes() ([]module.Process, error) {
	return p.procs.get(p.clk, func() ([]module.Process, error) {
		ents, err := os.ReadDir(p.root)
		if err != nil {
			return nil, err
		}
		out := make([]module.Process, 0, len(ents))
		for _, e := range ents {
			pid, err := strconv.Atoi(e.Name())
			if err != nil {
				continue
			}
			b, err := os.ReadFile(filepath.Join(p.root, e.Name(), "stat"))
			if err != nil {
				continue
			}
			pr, err := ParsePidStat(b)
			if err != nil {
				continue
			}
			pr.PID = pid
			out = append(out, pr)
		}
		return out, nil
	})
}

// ---- parsers (exported for fixture tests and reuse) ----

func parseUints(fields []string) ([]uint64, error) {
	out := make([]uint64, len(fields))
	for i, f := range fields {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func cpuTimes(fields []string) (module.CPUTimes, error) {
	v, err := parseUints(fields)
	if err != nil {
		return module.CPUTimes{}, err
	}
	for len(v) < 8 { // old kernels have fewer columns
		v = append(v, 0)
	}
	return module.CPUTimes{User: v[0], Nice: v[1], System: v[2], Idle: v[3], IOWait: v[4], IRQ: v[5], SoftIRQ: v[6], Steal: v[7]}, nil
}

// ParseStat parses /proc/stat (cpu lines only).
func ParseStat(b []byte) (module.ProcStat, error) {
	var ps module.ProcStat
	sc := bufio.NewScanner(bytes.NewReader(b))
	found := false
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		t, err := cpuTimes(f[1:])
		if err != nil {
			return ps, fmt.Errorf("parse /proc/stat: %w", err)
		}
		if f[0] == "cpu" {
			ps.Total, found = t, true
		} else {
			ps.Cores = append(ps.Cores, t)
		}
	}
	if !found {
		return ps, errors.New("parse /proc/stat: no cpu line")
	}
	return ps, nil
}

// ParseMemInfo parses /proc/meminfo into bytes.
func ParseMemInfo(b []byte) (module.MemInfo, error) {
	var m module.MemInfo
	var haveAvail bool
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		key, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			v *= 1024
		}
		switch key {
		case "MemTotal":
			m.Total = v
		case "MemFree":
			m.Free = v
		case "MemAvailable":
			m.Available, haveAvail = v, true
		case "Buffers":
			m.Buffers = v
		case "Cached":
			m.Cached = v
		case "SwapTotal":
			m.SwapTotal = v
		case "SwapFree":
			m.SwapFree = v
		}
	}
	if m.Total == 0 {
		return m, errors.New("parse /proc/meminfo: no MemTotal")
	}
	if !haveAvail {
		m.Available = m.Free + m.Buffers + m.Cached
	}
	return m, nil
}

// ParseLoadAvg parses /proc/loadavg.
func ParseLoadAvg(b []byte) (module.LoadAvg, error) {
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return module.LoadAvg{}, errors.New("parse /proc/loadavg: too few fields")
	}
	var l module.LoadAvg
	var err error
	for i, dst := range []*float64{&l.One, &l.Five, &l.Fifteen} {
		if *dst, err = strconv.ParseFloat(f[i], 64); err != nil {
			return l, fmt.Errorf("parse /proc/loadavg: %w", err)
		}
	}
	return l, nil
}

// ParseUptime parses /proc/uptime.
func ParseUptime(b []byte) (time.Duration, error) {
	f := strings.Fields(string(b))
	if len(f) < 1 {
		return 0, errors.New("parse /proc/uptime: empty")
	}
	s, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0, fmt.Errorf("parse /proc/uptime: %w", err)
	}
	return time.Duration(s * float64(time.Second)), nil
}

// ParseNetDev parses /proc/net/dev.
func ParseNetDev(b []byte) ([]module.NetIface, error) {
	var out []module.NetIface
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue // header lines
		}
		v, err := parseUints(strings.Fields(rest))
		if err != nil || len(v) < 11 {
			return nil, fmt.Errorf("parse /proc/net/dev: bad line for %q", strings.TrimSpace(name))
		}
		out = append(out, module.NetIface{
			Name:    strings.TrimSpace(name),
			RxBytes: v[0], RxPackets: v[1], RxErrs: v[2],
			TxBytes: v[8], TxPackets: v[9], TxErrs: v[10],
		})
	}
	return out, nil
}

// ParseDiskStats parses /proc/diskstats.
func ParseDiskStats(b []byte) ([]module.DiskStat, error) {
	var out []module.DiskStat
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 13 {
			continue
		}
		v, err := parseUints(append([]string{}, f[3:13]...))
		if err != nil {
			return nil, fmt.Errorf("parse /proc/diskstats: bad line for %q", f[2])
		}
		out = append(out, module.DiskStat{
			Name: f[2], Reads: v[0], ReadSectors: v[2], Writes: v[4], WriteSectors: v[6], IOMillis: v[9],
		})
	}
	return out, nil
}

// ParseMounts parses /proc/mounts, decoding octal escapes (\040).
func ParseMounts(b []byte) []module.Mount {
	var out []module.Mount
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 {
			continue
		}
		out = append(out, module.Mount{Device: unescapeMount(f[0]), Path: unescapeMount(f[1]), FSType: f[2]})
	}
	return out
}

func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ParsePidStat parses /proc/[pid]/stat. The command name is in parentheses and
// may itself contain spaces and parentheses, so the last ")" delimits it.
func ParsePidStat(b []byte) (module.Process, error) {
	s := string(b)
	open, closeIdx := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || closeIdx < open {
		return module.Process{}, errors.New("parse pid stat: no command name")
	}
	f := strings.Fields(s[closeIdx+1:]) // f[0] is field 3 (state)
	if len(f) < 22 {
		return module.Process{}, errors.New("parse pid stat: too few fields")
	}
	num := func(field int) uint64 { // field is the 1-based index from proc(5)
		v, _ := strconv.ParseUint(f[field-3], 10, 64)
		return v
	}
	threads, _ := strconv.Atoi(f[20-3]) // Atoi is bounded by int, no unchecked narrowing
	return module.Process{
		Comm: s[open+1 : closeIdx], State: f[0][0],
		UTime: num(14), STime: num(15), Threads: threads, RSSPages: num(24),
	}, nil
}
