// Package docker lists containers with their CPU and memory use and follows the
// log of a chosen container. It talks to the Docker Engine API over the unix
// socket and only ever reads.
package docker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	idContainers = "docker.containers"
	idLogs       = "docker.logs"
	ctlContainer = "container"
	ctlAll       = "all"

	defaultInterval = 3 * time.Second
	minInterval     = 500 * time.Millisecond
	statsLimit      = 30 // containers that get a stats call per poll
	statsParallel   = 4
	statsTimeout    = 3 * time.Second
	logTail         = "200"
)

var socketCandidates = []string{"/var/run/docker.sock", "/run/docker.sock"}

// Module implements module.Module and module.Controllable.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	cl     *client
	rt     module.Runtime
	root   context.Context

	showAll bool              // include stopped containers
	sel     string            // container whose log is followed; "" = first listed
	names   []string          // selectable containers, in display order
	ids     map[string]string // name -> id
	follow  *follower
	kick    chan struct{} // ask the poller for an immediate refresh
}

// New returns the docker module.
func New() *Module { return &Module{kick: make(chan struct{}, 1)} }

// Name implements module.Module.
func (*Module) Name() string { return "docker" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	return []module.WidgetSpec{
		{ID: idContainers, Title: "containers", Type: module.Table, Description: "Containers with CPU and memory",
			DefaultIn: []string{"prod", "dev"}, Detail: []string{idLogs},
			Controls: []module.ControlSpec{
				{ID: ctlContainer, Label: "log of", Kind: module.Select, Key: "[ ]", Description: "Container whose log is shown"},
				{ID: ctlAll, Label: "stopped too", Kind: module.Toggle, Key: "a", Description: "Include stopped containers"},
			}},
		{ID: idLogs, Title: "container log", Type: module.LogStream, Description: "Live output of the chosen container"},
	}
}

// Detect implements module.Module: the Engine socket exists. Whether this user
// may use it is only known when connecting, and is reported then.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	for _, p := range socketCandidates {
		if fi, err := env.Stat(p); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			return module.Detection{Found: true, Confidence: 1, Details: map[string]string{"socket": p}}
		}
	}
	return module.Detection{}
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("docker: already started")
	}
	sock := rt.Config.String("socket", socketCandidates[0])
	if host := os.Getenv("DOCKER_HOST"); host != "" && rt.Config.String("socket", "") == "" && strings.HasPrefix(host, "unix://") {
		sock = strings.TrimPrefix(host, "unix://")
	}
	m.cl, m.rt = newClient(sock), rt
	m.root, m.cancel = context.WithCancel(ctx)
	m.showAll = rt.Config.Bool("show_stopped", false)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.run(m.root, sock, rt.Config.Duration("interval", defaultInterval))
	}()
	return nil
}

// Stop implements module.Module.
func (m *Module) Stop() error {
	m.mu.Lock()
	cancel, cl := m.cancel, m.cl
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
	if cl != nil {
		cl.close()
	}
	return nil
}

// Control implements module.Controllable.
func (m *Module) Control(ev module.ControlEvent) {
	m.mu.Lock()
	switch {
	case ev.Widget == idContainers && ev.Control == ctlAll:
		m.showAll = ev.On
	case ev.Widget == idContainers && ev.Control == ctlContainer:
		m.sel = ev.Value
	default:
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

func (m *Module) run(ctx context.Context, sock string, every time.Duration) {
	every = max(every, minInterval)
	p := &poller{m: m, prev: map[string]cpuReading{}}
	failing := false
	do := func() {
		err := p.poll(ctx)
		switch {
		case err != nil && ctx.Err() == nil && !failing:
			failing = true
			m.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(sock, err)})
		case err == nil && failing:
			failing = false
			m.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
		}
	}
	do()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			m.stopFollower()
			return
		case <-t.C:
			do()
		case <-m.kick:
			do()
		}
	}
}

// describe turns a connection error into a message with a hint (SPEC §11).
func describe(sock string, err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return sock + ": permission denied. Membership in the docker group is effectively root; stacktop only reads, but you decide whether to grant it"
	case errors.Is(err, fs.ErrNotExist):
		return sock + ": not found, is Docker running?"
	}
	return fmt.Sprintf("docker: %v", err)
}

type cpuReading struct{ total, system uint64 }

type poller struct {
	m    *Module
	prev map[string]cpuReading
}

type row struct {
	c        container
	cpu      float64
	memUsed  uint64
	memLimit uint64
	have     bool
}

func (p *poller) poll(ctx context.Context) error {
	m := p.m
	m.mu.Lock()
	all := m.showAll
	m.mu.Unlock()

	cs, err := m.cl.containers(ctx, all)
	if err != nil {
		return err
	}
	rows := make([]row, len(cs))
	for i, c := range cs {
		rows[i].c = c
	}
	p.fillStats(ctx, rows)

	sort.SliceStable(rows, func(i, j int) bool {
		ri, rj := rows[i].c.State == "running", rows[j].c.State == "running"
		if ri != rj {
			return ri
		}
		// compare what is displayed (one decimal): rows that show the same CPU
		// keep a stable order by name instead of swapping on noise
		if ci, cj := math.Round(rows[i].cpu*10), math.Round(rows[j].cpu*10); ci != cj {
			return ci > cj
		}
		return rows[i].c.name() < rows[j].c.name()
	})

	td := module.TableData{Columns: []module.Column{
		{Title: "NAME"}, {Title: "IMAGE"}, {Title: "STATUS"},
		{Title: "CPU%", Align: module.AlignRight}, {Title: "MEM", Align: module.AlignRight}, {Title: "MEM%", Align: module.AlignRight},
	}}
	names := make([]string, 0, len(rows))
	ids := make(map[string]string, len(rows))
	for _, r := range rows {
		names = append(names, r.c.name())
		ids[r.c.name()] = r.c.ID
		td.Rows = append(td.Rows, r.cells())
	}
	m.rt.Emit.Emit(idContainers, td)
	m.publishSelection(ctx, names, ids)
	return nil
}

// fillStats takes one stats reading for each running container (up to
// statsLimit, a few at a time) and turns the cumulative CPU counters into a
// percentage against the previous reading.
func (p *poller) fillStats(ctx context.Context, rows []row) {
	type job struct{ i int }
	var wg sync.WaitGroup
	sem := make(chan struct{}, statsParallel)
	var mu sync.Mutex
	next := make(map[string]cpuReading, len(rows))
	n := 0
	for i := range rows {
		if rows[i].c.State != "running" || n >= statsLimit {
			continue
		}
		n++
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, statsTimeout)
			defer cancel()
			st, err := p.m.cl.stats(cctx, rows[i].c.ID)
			if err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			cur := cpuReading{st.CPU.Usage.Total, st.CPU.System}
			if old, ok := p.prev[rows[i].c.ID]; ok {
				rows[i].cpu = cpuPercent(old, cur, st.CPU.Online)
			}
			next[rows[i].c.ID] = cur
			rows[i].memUsed, rows[i].memLimit = memUsage(st), st.Memory.Limit
			rows[i].have = true
		}(i)
	}
	wg.Wait()
	p.prev = next // containers that went away are forgotten
}

// cpuPercent follows `docker stats`: 100% is one fully used core.
func cpuPercent(prev, cur cpuReading, cpus int) float64 {
	dSys, dTotal := int64(cur.system)-int64(prev.system), int64(cur.total)-int64(prev.total)
	if dSys <= 0 || dTotal < 0 {
		return 0
	}
	return float64(dTotal) / float64(dSys) * float64(max(cpus, 1)) * 100
}

// memUsage is the working set like `docker stats` shows it: usage without the
// page cache the kernel can take back.
func memUsage(s stats) uint64 {
	cache := uint64(0)
	for _, k := range []string{"inactive_file", "total_inactive_file", "cache"} {
		if v, ok := s.Memory.Stats[k]; ok {
			cache = v
			break
		}
	}
	if cache > s.Memory.Usage {
		return s.Memory.Usage
	}
	return s.Memory.Usage - cache
}

func (r row) cells() []module.Cell {
	cpu, mem, pct := "-", "-", "-"
	sevCPU, sevMem := module.SevNone, module.SevNone
	if r.have {
		cpu = fmt.Sprintf("%.1f", r.cpu)
		mem = module.FormatBytes(float64(r.memUsed))
		if r.cpu >= 80 {
			sevCPU = module.SevWarn
		}
		if r.memLimit > 0 && r.memLimit < 1<<60 { // no limit is reported as a huge number
			p := float64(r.memUsed) / float64(r.memLimit) * 100
			pct = fmt.Sprintf("%.1f", p)
			if p >= 90 {
				sevMem = module.SevWarn
			}
		}
	}
	return []module.Cell{
		{Text: r.c.name()}, {Text: r.c.Image}, {Text: r.c.Status, Severity: statusSeverity(r.c)},
		{Text: cpu, Severity: sevCPU}, {Text: mem}, {Text: pct, Severity: sevMem},
	}
}

// statusSeverity: unhealthy and crash-looping containers stand out; a clean
// exit does not.
func statusSeverity(c container) module.Severity {
	s := strings.ToLower(c.Status)
	switch {
	case strings.Contains(s, "unhealthy"):
		return module.SevError
	case c.State == "restarting", c.State == "dead":
		return module.SevError
	case c.State == "exited" && !strings.HasPrefix(s, "exited (0)"):
		return module.SevWarn
	case strings.Contains(s, "starting)"):
		return module.SevWarn
	}
	return module.SevNone
}
