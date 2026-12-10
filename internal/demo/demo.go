// Package demo supplies made-up data for every widget so stacktop can be seen
// (and screenshotted) without a server behind it. Each demo module takes the
// name and widget list of a real one, so presets, pages and zoom views work
// unchanged; only the data is invented.
package demo

import (
	"context"
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Modules returns a demo stand-in for each of the given real modules.
func Modules(inner []module.Module) []module.Module {
	out := make([]module.Module, 0, len(inner))
	for _, m := range inner {
		out = append(out, &mod{inner: m})
	}
	return out
}

// Header is what the header line shows in demo mode.
func Header() (host string, uptime time.Duration, load float64) {
	return "web-prod-01", 14*24*time.Hour + 3*time.Hour, 0.84
}

type mod struct {
	inner  module.Module
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func (m *mod) Name() string { return m.inner.Name() }
func (m *mod) Widgets() []module.WidgetSpec {
	ws := m.inner.Widgets()
	if f, ok := flowSpec(m.inner.Name()); ok && !hasWidget(ws, f.ID) {
		ws = append(append([]module.WidgetSpec(nil), ws...), f)
	}
	return ws
}

func (m *mod) Detect(context.Context, module.DetectEnv) module.Detection {
	return module.Detection{Found: true, Confidence: 1}
}

func (m *mod) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, m.cancel = context.WithCancel(ctx)
	m.done = make(chan struct{})
	rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "demo data"})
	go func() {
		defer close(m.done)
		g := &gen{name: m.inner.Name(), rt: rt, r: rand.New(rand.NewPCG(7, uint64(len(rt.Widgets))))}
		g.backfill()
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			g.step()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return nil
}

func (m *mod) Stop() error {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	return nil
}

// gen holds the state of one running demo module.
type gen struct {
	name string
	rt   module.Runtime
	r    *rand.Rand
	n    int // ticks so far
}

func (g *gen) want(id string) bool {
	for _, w := range g.rt.Widgets {
		if w == id {
			return true
		}
	}
	return false
}

// wave is a smooth value around base that moves by ±amp with the given period
// (in ticks), plus a little noise.
func (g *gen) wave(base, amp float64, period int, phase float64) float64 {
	v := base + amp*math.Sin(2*math.Pi*float64(g.n)/float64(period)+phase)
	return math.Max(v+g.r.NormFloat64()*amp*0.08, 0)
}

func (g *gen) pick(s []string) string { return s[g.r.IntN(len(s))] }

func (g *gen) emit(id string, d module.WidgetData) {
	if g.want(id) {
		g.rt.Emit.Emit(id, d)
	}
}

// backfill gives graphs and logs some past, so the first frame is not empty.
func (g *gen) backfill() {
	for i := 0; i < 60; i++ {
		g.n++
		g.points(time.Now().Add(time.Duration(i-60) * time.Second))
	}
	for i := 12; i > 0; i-- {
		g.logs(time.Now().Add(-time.Duration(i) * 2 * time.Second))
	}
	g.rare(time.Now().Add(-9 * time.Second))
	g.rare(time.Now().Add(-4 * time.Second))
}

func (g *gen) step() {
	g.n++
	now := time.Now()
	g.points(now)
	g.snapshots(now)
	if g.r.IntN(2) == 0 {
		g.logs(now)
	}
}

func tbl(cols []string, rows ...[]string) module.TableData {
	td := module.TableData{}
	for _, c := range cols {
		al := module.AlignLeft
		if len(c) > 0 && c[0] == '>' {
			al, c = module.AlignRight, c[1:]
		}
		td.Columns = append(td.Columns, module.Column{Title: c, Align: al})
	}
	for _, r := range rows {
		var cells []module.Cell
		for _, v := range r {
			cells = append(cells, module.Cell{Text: v})
		}
		td.Rows = append(td.Rows, cells)
	}
	return td
}

func stat(kv ...string) module.StatData {
	var s module.StatData
	for i := 0; i+1 < len(kv); i += 2 {
		s.Items = append(s.Items, module.KV{Key: kv[i], Value: kv[i+1]})
	}
	return s
}

func sev(td module.TableData, col int, f func(string) module.Severity) module.TableData {
	for _, r := range td.Rows {
		if col < len(r) {
			r[col].Severity = f(r[col].Text)
		}
	}
	return td
}

func statusSev(s string) module.Severity {
	switch {
	case len(s) > 0 && s[0] == '5':
		return module.SevError
	case len(s) > 0 && s[0] == '4':
		return module.SevWarn
	}
	return module.SevNone
}

func hasWidget(ws []module.WidgetSpec, id string) bool {
	for _, w := range ws {
		if w.ID == id {
			return true
		}
	}
	return false
}
