// Package systemd shows failed and watched units, and the properties of one
// unit, through systemd's D-Bus API. Read-only; no systemctl is spawned.
package systemd

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	idServices = "systemd.services"
	idUnit     = "systemd.unit"
	ctlUnit    = "unit"
	ctlAll     = "all"

	defaultInterval = 5 * time.Second
	minInterval     = time.Second
	callTimeout     = 3 * time.Second
)

// Module implements module.Module and module.Controllable.
type Module struct {
	dial func() (manager, error) // replaced in tests

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	rt     module.Runtime
	mgr    manager

	watch   []string
	showAll bool
	sel     string
	units   map[string]unit // displayed units by name
	kick    chan struct{}
}

// New returns the systemd module.
func New() *Module { return &Module{dial: dialSystem, kick: make(chan struct{}, 1)} }

// Name implements module.Module.
func (*Module) Name() string { return "systemd" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	return []module.WidgetSpec{
		{ID: idServices, Title: "services", Type: module.Table, Description: "Failed units and the ones you watch",
			DefaultIn: []string{"prod", "dev"}, Detail: []string{idUnit},
			Controls: []module.ControlSpec{
				{ID: ctlUnit, Label: "unit", Kind: module.Select, Key: "[ ]", Description: "Unit whose properties are shown"},
				{ID: ctlAll, Label: "all services", Kind: module.Toggle, Key: "a", Description: "List every running service, not only failed and watched ones"},
			}},
		{ID: idUnit, Title: "unit", Type: module.Stat, Description: "Properties of the chosen unit"},
	}
}

// Detect implements module.Module: systemd is the init system (PID 1).
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	if fi, err := env.Stat("/run/systemd/system"); err == nil && fi.IsDir() {
		return module.Detection{Found: true, Confidence: 1}
	}
	return module.Detection{}
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("systemd: already started")
	}
	m.rt = rt
	m.watch = normalizeUnits(rt.Config.Strings("watch"))
	m.showAll = rt.Config.Bool("show_all", false)
	ctx, m.cancel = context.WithCancel(ctx)
	every := max(rt.Config.Duration("interval", defaultInterval), minInterval)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.run(ctx, every)
	}()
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

// Control implements module.Controllable.
func (m *Module) Control(ev module.ControlEvent) {
	m.mu.Lock()
	switch {
	case ev.Widget == idServices && ev.Control == ctlAll:
		m.showAll = ev.On
	case ev.Widget == idServices && ev.Control == ctlUnit:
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

// normalizeUnits lets users write "nginx" for "nginx.service".
func normalizeUnits(in []string) []string {
	out := make([]string, 0, len(in))
	for _, u := range in {
		if u = strings.TrimSpace(u); u != "" {
			if !strings.Contains(u, ".") {
				u += ".service"
			}
			out = append(out, u)
		}
	}
	return out
}

func (m *Module) run(ctx context.Context, every time.Duration) {
	failing := false
	var lastSummary string
	do := func() {
		err := m.poll(ctx, &lastSummary)
		switch {
		case err != nil && ctx.Err() == nil && !failing:
			failing = true
			m.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(err)})
			m.dropConn()
		case err == nil && failing:
			failing = false
		}
	}
	do()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			m.dropConn()
			return
		case <-t.C:
			do()
		case <-m.kick:
			do()
		}
	}
}

func (m *Module) dropConn() {
	if m.mgr != nil {
		m.mgr.Close()
		m.mgr = nil
	}
}

func (m *Module) poll(ctx context.Context, lastSummary *string) error {
	if m.mgr == nil {
		mgr, err := m.dial()
		if err != nil {
			return err
		}
		m.mgr = mgr
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	all, err := m.mgr.ListUnits(cctx)
	if err != nil {
		return err
	}

	m.mu.Lock()
	watch, showAll := slices.Clone(m.watch), m.showAll
	m.mu.Unlock()
	rows := selectUnits(all, watch, showAll)

	td := module.TableData{Columns: []module.Column{{Title: "UNIT"}, {Title: "STATE"}, {Title: "DESCRIPTION"}}}
	names := make([]string, 0, len(rows))
	byName := make(map[string]unit, len(rows))
	failed, notRunning := 0, 0
	for _, u := range rows {
		sev := unitSeverity(u, slices.Contains(watch, u.Name))
		switch {
		case u.Active == "failed":
			failed++
		case sev == module.SevWarn:
			notRunning++
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: u.Name, Severity: sev}, {Text: u.Active + " (" + u.Sub + ")", Severity: sev}, {Text: u.Description}})
		names = append(names, u.Name)
		byName[u.Name] = u
	}
	m.rt.Emit.Emit(idServices, td)

	m.mu.Lock()
	m.units = byName
	if m.sel != "" && byName[m.sel].Name == "" {
		m.sel = ""
	}
	eff := m.sel
	if eff == "" && len(names) > 0 {
		eff = names[0]
	}
	m.mu.Unlock()
	m.rt.Emit.Control(idServices, ctlUnit, module.ControlState{Options: names, Value: eff})
	m.rt.Emit.Control(idServices, ctlAll, module.ControlState{On: showAll})

	if slices.Contains(m.rt.Widgets, idUnit) {
		if u, ok := byName[eff]; ok {
			var props map[string]any
			var perr error
			if u.Path != "" { // a watched unit systemd does not know has no object to ask
				props, perr = m.mgr.UnitProps(cctx, u)
			}
			items := unitItems(u, props, m.rt.Services.Clock().Now())
			switch {
			case u.Load == "not-found":
				items = append(items, module.KV{Key: "note", Value: "systemd has no unit of this name (not installed, or a typo in modules.systemd.watch)", Severity: module.SevWarn})
			case perr != nil:
				items = append(items, module.KV{Key: "note", Value: "properties unavailable: " + perr.Error(), Severity: module.SevWarn})
			}
			m.rt.Emit.Emit(idUnit, module.StatData{Items: items})
		}
	}

	summary := fmt.Sprintf("%d failed, %d not running", failed, notRunning)
	if failed == 0 && notRunning == 0 {
		summary = "ok"
	}
	if summary != *lastSummary {
		*lastSummary = summary
		st := module.OK
		if failed+notRunning > 0 {
			st = module.Warn
		}
		m.rt.Emit.Status(module.ModuleStatus{State: st, Message: summary})
	}
	return nil
}

// selectUnits picks what the table shows: failed units of any type, the units
// the user watches (even when not loaded), and, if asked, every service that is
// up or on its way. Problems first, then by name.
func selectUnits(all []unit, watch []string, showAll bool) []unit {
	byName := make(map[string]unit, len(all))
	for _, u := range all {
		byName[u.Name] = u
	}
	var out []unit
	seen := map[string]bool{}
	add := func(u unit) {
		if !seen[u.Name] {
			seen[u.Name] = true
			out = append(out, u)
		}
	}
	for _, u := range all {
		switch {
		case u.Active == "failed":
			add(u)
		case showAll && strings.HasSuffix(u.Name, ".service") && u.Load == "loaded" && u.Active != "inactive":
			add(u)
		}
	}
	for _, w := range watch {
		if u, ok := byName[w]; ok {
			add(u)
		} else { // watched but systemd does not know it: show that instead of hiding it
			add(unit{Name: w, Description: "not found", Load: "not-found", Active: "inactive", Sub: "dead"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := rank(out[i], watch), rank(out[j], watch)
		if si != sj {
			return si < sj
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func rank(u unit, watch []string) int {
	switch unitSeverity(u, slices.Contains(watch, u.Name)) {
	case module.SevError:
		return 0
	case module.SevWarn:
		return 1
	}
	return 2
}

// unitSeverity: failed is an error; a unit in transition is a warning; a
// watched unit that is not running is a warning too (that is why it is watched).
func unitSeverity(u unit, watched bool) module.Severity {
	switch u.Active {
	case "failed":
		return module.SevError
	case "activating", "deactivating", "reloading":
		return module.SevWarn
	case "inactive":
		if watched {
			return module.SevWarn
		}
	}
	return module.SevNone
}

// ---- unit properties ----

func str(p map[string]any, k string) string { s, _ := p[k].(string); return s }
func u64(p map[string]any, k string) (uint64, bool) {
	switch v := p[k].(type) {
	case uint64:
		return v, v != math.MaxUint64 // systemd uses all ones for "not available"
	case uint32:
		return uint64(v), v != math.MaxUint32
	case int32:
		return uint64(max(v, 0)), v >= 0
	}
	return 0, false
}

// unitItems turns unit properties into the key/value lines of the unit panel.
func unitItems(u unit, p map[string]any, now time.Time) []module.KV {
	items := []module.KV{
		{Key: "unit", Value: u.Name},
		{Key: "description", Value: cmpOr(str(p, "Description"), u.Description)},
		{Key: "state", Value: fmt.Sprintf("%s (%s), %s", u.Active, u.Sub, u.Load), Severity: unitSeverity(u, false)},
	}
	if ts, ok := u64(p, "ActiveEnterTimestamp"); ok && ts > 0 && u.Active == "active" {
		items = append(items, module.KV{Key: "active since", Value: ago(now.Sub(time.UnixMicro(int64(ts))))})
	}
	if v, ok := u64(p, "MainPID"); ok && v > 0 {
		items = append(items, module.KV{Key: "main pid", Value: fmt.Sprint(v)})
	}
	if v, ok := u64(p, "TasksCurrent"); ok {
		items = append(items, module.KV{Key: "tasks", Value: fmt.Sprint(v)})
	}
	if v, ok := u64(p, "MemoryCurrent"); ok {
		items = append(items, module.KV{Key: "memory", Value: module.FormatBytes(float64(v))})
	}
	if v, ok := u64(p, "CPUUsageNSec"); ok {
		items = append(items, module.KV{Key: "cpu time", Value: (time.Duration(v) * time.Nanosecond).Round(time.Millisecond).String()})
	}
	if v, ok := u64(p, "NRestarts"); ok {
		sev := module.SevNone
		if v > 0 {
			sev = module.SevWarn
		}
		items = append(items, module.KV{Key: "restarts", Value: fmt.Sprint(v), Severity: sev})
	}
	if r := str(p, "Result"); r != "" {
		sev := module.SevNone
		if r != "success" {
			sev = module.SevError
		}
		items = append(items, module.KV{Key: "result", Value: r, Severity: sev})
	}
	if v := str(p, "FragmentPath"); v != "" {
		items = append(items, module.KV{Key: "file", Value: v})
	}
	return items
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func ago(d time.Duration) string {
	d = max(d, 0).Round(time.Minute)
	days, h, m := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh ago", days, h)
	case h > 0:
		return fmt.Sprintf("%dh %dm ago", h, m)
	}
	return fmt.Sprintf("%dm ago", m)
}
