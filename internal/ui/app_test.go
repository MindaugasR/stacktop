package ui

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/internal/layout"
	"github.com/MindaugasR/stacktop/pkg/module"
)

var update = flag.Bool("update", false, "rewrite golden files")

type fakeMod struct {
	name    string
	widgets []module.WidgetSpec
}

func (f fakeMod) Name() string                                            { return f.name }
func (f fakeMod) Widgets() []module.WidgetSpec                            { return f.widgets }
func (fakeMod) Detect(context.Context, module.DetectEnv) module.Detection { return module.Detection{} }
func (fakeMod) Start(context.Context, module.Runtime) error               { return nil }
func (fakeMod) Stop() error                                               { return nil }

func ws(id, title string, t module.WidgetType) module.WidgetSpec {
	return module.WidgetSpec{ID: id, Title: title, Type: t}
}

func netSpec() module.WidgetSpec {
	w := withDetail(ws("system.network", "network", module.Sparkline), "system.network.conns")
	w.Controls = []module.ControlSpec{
		{ID: "iface", Label: "interface", Kind: module.Select, Key: "[ ]"},
		{ID: "errs", Label: "errors only", Kind: module.Toggle, Key: "x"},
		{ID: "go", Label: "run it", Kind: module.Action, Key: "g"},
	}
	return w
}

type ctlRecorder struct {
	mu  sync.Mutex
	got []module.ControlEvent
}

func (c *ctlRecorder) Control(ev module.ControlEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, ev)
}

func (c *ctlRecorder) events() []module.ControlEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]module.ControlEvent(nil), c.got...)
}

func withDetail(s module.WidgetSpec, ids ...string) module.WidgetSpec {
	s.Detail = ids
	return s
}

type visRecorder struct {
	mu   sync.Mutex
	seen [][]string
}

func (v *visRecorder) SetVisible(ids []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.seen = append(v.seen, append([]string(nil), ids...))
}

func (v *visRecorder) last() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.seen) == 0 {
		return nil
	}
	return v.seen[len(v.seen)-1]
}

type fixture struct {
	m    *Model
	bus  *core.Bus
	vis  *visRecorder
	ctls *ctlRecorder
}

func newFixture(t *testing.T) *fixture {
	reg, err := core.NewRegistry(
		fakeMod{"system", []module.WidgetSpec{
			withDetail(ws("system.cpu", "cpu", module.Gauge), "system.cpu.info", "system.cpu.cores"),
			ws("system.cpu.info", "cpu info", module.Stat), ws("system.cpu.cores", "cpu cores", module.Table),
			ws("system.memory", "memory", module.Gauge),
			ws("system.disk", "disk", module.Gauge),
			netSpec(), ws("system.network.conns", "connections", module.LogStream),
			ws("system.processes", "processes", module.Table)}},
		fakeMod{"nginx", []module.WidgetSpec{
			ws("nginx.requests", "requests", module.Table), ws("nginx.traffic", "traffic", module.Sparkline),
			ws("nginx.status", "status", module.Stat), ws("nginx.errors", "errors", module.LogStream)}},
		fakeMod{"logs", []module.WidgetSpec{ws("logs.stream", "stream", module.LogStream)}},
	)
	if err != nil {
		t.Fatal(err)
	}
	bus := core.NewBus(core.BusOptions{Registry: reg})
	bus.Start()
	t.Cleanup(bus.Close)

	row := func(ids ...string) layout.Row {
		var r layout.Row
		for _, id := range ids {
			w := 1
			if id == "nginx.requests" {
				w = 2
			}
			r.Cells = append(r.Cells, layout.Cell{WidgetID: id, Weight: w})
		}
		return r
	}
	lay := layout.Layout{Pages: []layout.Page{
		{Name: "overview", Rows: []layout.Row{
			row("system.cpu", "system.memory", "system.disk", "system.network"),
			row("nginx.requests", "nginx.traffic", "nginx.status"),
			row("nginx.errors", "logs.stream"),
		}},
		{Name: "processes", Rows: []layout.Row{row("system.processes")}},
	}}

	vis, ctls := &visRecorder{}, &ctlRecorder{}
	m := New(Options{
		Source: bus, Visible: vis, Controls: ctls, Registry: reg, Layout: lay, Theme: "plain",
		Modules: []string{"system", "nginx", "logs"},
		Header:  func() HeaderInfo { return HeaderInfo{Host: "web-dev-01", Uptime: 14 * 24 * time.Hour, Load: 0.42} },
		Now:     func() time.Time { return time.Date(2026, 1, 2, 14, 18, 0, 0, time.UTC) },
	})
	t.Cleanup(m.Close)
	populate(bus)
	return &fixture{m: m, bus: bus, vis: vis, ctls: ctls}
}

func populate(bus *core.Bus) {
	sys, ng, lg := bus.Emitter("system"), bus.Emitter("nginx"), bus.Emitter("logs")
	sys.Emit("system.cpu", module.GaugeData{Label: "cpu", Value: 37, Max: 100, Unit: "%"})
	sys.Emit("system.cpu.info", module.StatData{Items: []module.KV{
		{Key: "model", Value: "Intel(R) Xeon(R) CPU E5-2680 v4"}, {Key: "cores", Value: "4 logical"},
		{Key: "load avg", Value: "0.42  0.35  0.30"}, {Key: "iowait", Value: "45.0%", Severity: module.SevError}}})
	sys.Emit("system.cpu.cores", module.TableData{
		Columns: []module.Column{{Title: "CORE"}, {Title: "USAGE", Align: module.AlignRight}, {Title: "MHz", Align: module.AlignRight}},
		Rows: [][]module.Cell{{{Text: "cpu0"}, {Text: "50.0%"}, {Text: "2400"}}, {{Text: "cpu1"}, {Text: "92.0%", Severity: module.SevError}, {Text: "3100"}},
			{{Text: "cpu2"}, {Text: "1.0%"}, {Text: "2400"}}, {{Text: "cpu3"}, {Text: "-"}, {Text: "-"}}}})
	sys.Emit("system.memory", module.GaugeData{Label: "memory", Value: 6 << 30, Max: 16 << 30, Unit: "B"})
	sys.Emit("system.disk", module.GaugeData{Label: "/", Value: 91, Max: 100, Unit: "%"})
	for i := 1; i <= 30; i++ {
		sys.Emit("system.network", module.SparklineData{Label: "↓1.2M/s ↑80K/s", Unit: "B/s", Point: float64(i * i)})
		ng.Emit("nginx.traffic", module.SparklineData{Label: "42.0 req/s", Unit: "req/s", Point: float64(i % 7)})
	}
	sys.Emit("system.processes", module.TableData{
		Columns: []module.Column{{Title: "pid", Align: module.AlignRight}, {Title: "command"}, {Title: "cpu%", Align: module.AlignRight}},
		Rows:    [][]module.Cell{{{Text: "1"}, {Text: "systemd"}, {Text: "0.1"}}, {{Text: "4242"}, {Text: "php-fpm"}, {Text: "12.5", Severity: module.SevWarn}}},
	})
	ng.Emit("nginx.requests", module.TableData{
		Columns: []module.Column{{Title: "time"}, {Title: "method"}, {Title: "path"}, {Title: "status", Align: module.AlignRight}, {Title: "ms", Align: module.AlignRight}},
		Rows: [][]module.Cell{
			{{Text: "14:18:01"}, {Text: "GET"}, {Text: "/api/users"}, {Text: "200", Severity: module.SevOK}, {Text: "12"}},
			{{Text: "14:18:02"}, {Text: "POST"}, {Text: "/login"}, {Text: "500", Severity: module.SevError}, {Text: "1530", Severity: module.SevWarn}},
		},
	})
	ng.Emit("nginx.status", module.StatData{Items: []module.KV{{Key: "2xx", Value: "120"}, {Key: "4xx", Value: "7", Severity: module.SevWarn}, {Key: "5xx", Value: "1", Severity: module.SevError}}})
	ts := time.Date(2026, 1, 2, 14, 18, 0, 0, time.UTC)
	ng.Emit("nginx.errors", module.LogLine{Time: ts, Level: module.LevelError, Source: "nginx.error", Text: "connect() failed (111: Connection refused) while connecting to upstream"})
	lg.Emit("logs.stream", module.LogLine{Time: ts, Level: module.LevelInfo, Source: "syslog", Text: "Started Session 42 of user deploy."})
	lg.Emit("logs.stream", module.LogLine{Time: ts, Level: module.LevelWarn, Source: "laravel.log", Text: "Slow query detected (1.2s)"})
	bus.SetStatus("system", module.ModuleStatus{State: module.OK, Message: "ok"})
	bus.SetStatus("nginx", module.ModuleStatus{State: module.Warn, Message: "add $request_time to log_format"})
	bus.Sync()
}

func (f *fixture) resize(w, h int) {
	f.m.Update(tea.WindowSizeMsg{Width: w, Height: h})
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	r := []rune(s)[0]
	return tea.KeyPressMsg{Code: r, Text: s}
}

func (f *fixture) press(s string) tea.Cmd {
	_, cmd := f.m.Update(key(s))
	return cmd
}

func eventually(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestGoldenLayouts(t *testing.T) {
	for _, size := range [][2]int{{80, 28}, {120, 30}, {200, 40}} {
		t.Run(fmt.Sprintf("%dcols", size[0]), func(t *testing.T) {
			f := newFixture(t)
			f.resize(size[0], size[1])
			got := f.m.Content()
			lines := strings.Split(got, "\n")
			if len(lines) != size[1] {
				t.Errorf("frame has %d lines, want %d", len(lines), size[1])
			}
			for i, l := range lines {
				if w := len([]rune(l)); w > size[0] { // plain theme: runes == cells here
					t.Errorf("line %d has %d runes > %d: %q", i, w, size[0], l)
				}
			}
			path := filepath.Join("..", "..", "testdata", "ui", fmt.Sprintf("overview_%d.golden", size[0]))
			if *update {
				os.MkdirAll(filepath.Dir(path), 0o755)
				if err := os.WriteFile(path, []byte(got+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("missing golden (run with -update): %v", err)
			}
			if strings.TrimSuffix(string(want), "\n") != got {
				t.Errorf("frame differs from %s (run with -update after checking):\n%s", path, got)
			}
		})
	}
}

func TestResponsiveStackingAndHeader(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	wide := f.m.Content()
	if !strings.Contains(strings.Split(wide, "\n")[0], "up 14d0h") || !strings.Contains(wide, "● nginx") {
		t.Errorf("wide header: %q", strings.Split(wide, "\n")[0])
	}
	f.resize(50, 30)
	narrow := strings.Split(f.m.Content(), "\n")
	if strings.Contains(narrow[0], "up 14d") || strings.Contains(narrow[0], "nginx") {
		t.Errorf("narrow header must be shortened: %q", narrow[0])
	}
}

func TestKeysFocusZoomPause(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	ids := f.m.pageIDs()

	f.press("tab")
	f.press("tab")
	if f.m.focus != 2 {
		t.Errorf("focus %d", f.m.focus)
	}
	f.press("shift+tab")
	if f.m.focus != 1 {
		t.Errorf("focus %d", f.m.focus)
	}
	for range ids { // wraps around
		f.press("shift+tab")
	}
	if f.m.focus != 1 {
		t.Errorf("wrap: focus %d", f.m.focus)
	}

	f.press("enter")
	if !f.m.zoom || !strings.Contains(f.m.Content(), "memory") || strings.Contains(f.m.Content(), "disk") {
		t.Errorf("zoom view:\n%s", f.m.Content())
	}
	f.press("esc")
	if f.m.zoom {
		t.Error("esc must leave zoom")
	}

	f.press("p")
	if !f.m.paused || !strings.Contains(f.m.Content(), "PAUSED") {
		t.Error("pause not shown")
	}
	f.bus.Emitter("system").Emit("system.cpu", module.GaugeData{Label: "cpu", Value: 5, Max: 100, Unit: "%"})
	f.bus.Sync()
	f.m.Update(tickMsg(time.Now()))
	if !strings.Contains(f.m.Content(), "37%") {
		t.Error("paused frame must not change")
	}
	f.press("p")
	f.m.Update(tickMsg(time.Now()))
	if !strings.Contains(f.m.Content(), "5%") || strings.Contains(f.m.Content(), "PAUSED") {
		t.Error("resume must show new data")
	}

	f.press("?")
	if !f.m.help || !strings.Contains(f.m.Content(), "add $request_time") {
		t.Errorf("help should list module hints:\n%s", f.m.Content())
	}
	f.press("esc")
	if f.m.help {
		t.Error("esc closes help")
	}
}

func TestQuit(t *testing.T) {
	for _, k := range []string{"q", "ctrl+c"} {
		f := newFixture(t)
		f.resize(80, 24)
		cmd := f.press(k)
		if cmd == nil {
			t.Fatalf("%s: no command", k)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Errorf("%s: not a quit", k)
		}
	}
}

func TestPageSwitchRequestsVisibleWidgets(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	eventually(t, func() bool { return len(f.vis.last()) == 9 }, "initial visible set (page 1)")

	f.press("2")
	eventually(t, func() bool { l := f.vis.last(); return len(l) == 1 && l[0] == "system.processes" }, "page 2 visible set")
	if !strings.Contains(f.m.Content(), "php-fpm") {
		t.Error("page 2 not rendered")
	}
	f.press("9") // no such page: ignored
	if f.m.page != 1 {
		t.Error("page changed to a nonexistent page")
	}
	f.press("1")
	eventually(t, func() bool { return len(f.vis.last()) == 9 }, "back to page 1")
}

func TestRedrawOnlyWhenDirty(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	f.m.view = "sentinel"
	f.m.lastVer = f.bus.Version()
	f.m.hdrAt = time.Now()
	f.m.o.Now = time.Now
	f.m.Update(tickMsg(time.Now()))
	if f.m.view != "sentinel" {
		t.Error("tick without changes must not re-render")
	}
	f.bus.Emitter("system").Emit("system.cpu", module.GaugeData{Value: 1, Max: 100})
	f.bus.Sync()
	f.m.Update(tickMsg(time.Now()))
	if f.m.view == "sentinel" {
		t.Error("tick after new data must re-render")
	}
}

func TestEmptyLayoutMessage(t *testing.T) {
	f := newFixture(t)
	f.m.o.Layout = layout.Layout{}
	f.resize(80, 10)
	if !strings.Contains(f.m.Content(), "no widgets to show") {
		t.Errorf("%s", f.m.Content())
	}
	f.press("tab") // must not panic on an empty layout
	f.press("enter")
}

func TestTitles(t *testing.T) {
	f := newFixture(t)
	for id, want := range map[string]string{"system.cpu": "cpu", "nginx.requests": "requests (nginx)", "logs.stream": "stream (logs)"} {
		if got := f.m.titleOf(id); got != want {
			t.Errorf("%s: %q want %q", id, got, want)
		}
	}
	if f.m.titleOf("nope.x") != "nope.x" {
		t.Error("unknown widget falls back to its id")
	}
}

func BenchmarkRender160x40(b *testing.B) {
	t := &testing.T{}
	f := newFixture(t)
	f.m.th = NewTheme("dark")
	f.resize(160, 40)
	b.ReportAllocs()
	for b.Loop() {
		f.m.rebuild()
	}
}

func TestRendererFPS(t *testing.T) {
	if rendererFPS(4) != 10 || rendererFPS(30) != 30 {
		t.Error("renderer fps")
	}
}

func TestZoomShowsDetailPanels(t *testing.T) {
	for _, size := range [][2]int{{80, 28}, {120, 30}, {200, 40}, {80, 10}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			f := newFixture(t)
			f.resize(size[0], size[1])
			f.press("enter") // focus is on system.cpu
			got := f.m.Content()
			lines := strings.Split(got, "\n")
			if len(lines) != size[1] {
				t.Fatalf("frame has %d lines, want %d", len(lines), size[1])
			}
			for i, l := range lines {
				if w := len([]rune(l)); w > size[0] {
					t.Errorf("line %d has %d runes > %d: %q", i, w, size[0], l)
				}
			}
			if size[1] >= 28 {
				for _, want := range []string{"cpu info", "cpu cores", "Intel(R) Xeon", "cpu1", "92.0%", "iowait"} {
					if !strings.Contains(got, want) {
						t.Errorf("zoomed cpu lacks %q:\n%s", want, got)
					}
				}
			}
			if size[0] == 120 {
				path := filepath.Join("..", "..", "testdata", "ui", "zoom_cpu_120.golden")
				if *update {
					os.WriteFile(path, []byte(got+"\n"), 0o644)
				}
				want, err := os.ReadFile(path)
				if err != nil || strings.TrimRight(string(want), "\n") != got {
					t.Errorf("zoom frame differs from %s (run with -update):\n%s", path, got)
				}
			}
		})
	}
}

func TestZoomRequestsDetailWidgets(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	has := func(id string) bool { return slices.Contains(f.vis.last(), id) }
	f.press("enter")
	eventually(t, func() bool { return has("system.cpu.info") && has("system.cpu.cores") }, "detail widgets visible while zoomed")
	f.press("tab") // inside a zoom tab walks the panels of that zoom, it does not leave for the next widget
	if f.m.zfocus != 1 || f.m.pageIDs()[f.m.focus] != "system.cpu" || !has("system.cpu.cores") {
		t.Errorf("tab stays in the zoom: zfocus=%d", f.m.zfocus)
	}
	f.press("shift+tab")
	if f.m.zfocus != 0 {
		t.Errorf("zfocus %d", f.m.zfocus)
	}
	f.press("esc")
	eventually(t, func() bool { return !has("system.cpu.cores") && has("system.cpu") }, "details released on esc")
}

func TestZoomDetailsWhilePaused(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	f.press("p")
	f.press("enter")
	if got := f.m.Content(); !strings.Contains(got, "cpu1") {
		t.Errorf("details opened while paused must still show data:\n%s", got)
	}
}

func zoomNetwork(t *testing.T, f *fixture) {
	t.Helper()
	f.resize(120, 30)
	f.bus.Emitter("system").Control("system.network", "iface", module.ControlState{Options: []string{"all", "eth0", "eth1", "lo"}, Value: "eth0"})
	f.bus.Emitter("system").Control("system.network", "errs", module.ControlState{On: true})
	f.bus.Sync()
	f.press("tab")
	f.press("tab")
	f.press("tab") // cpu -> memory -> disk -> network
	f.press("enter")
	f.m.Update(nil) // redraw
}

func TestControlsAreDrawnUnderTheZoomedWidget(t *testing.T) {
	f := newFixture(t)
	zoomNetwork(t, f)
	got := f.m.Content()
	for _, want := range []string{"interface", "all  ‹eth0›  eth1  lo", "[ ]", "errors only", "[x] on", "run it"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if lines := strings.Split(got, "\n"); len(lines) != 30 {
		t.Errorf("frame has %d lines", len(lines))
	}
	f.press("esc")
	if strings.Contains(f.m.Content(), "‹eth0›") {
		t.Error("controls must only show while zoomed")
	}
}

func TestControlKeysSendEvents(t *testing.T) {
	f := newFixture(t)
	zoomNetwork(t, f)
	f.press("]")
	f.press("[")
	f.press("x")
	f.press("g")
	want := []module.ControlEvent{
		{Widget: "system.network", Control: "iface", Value: "eth1"},
		{Widget: "system.network", Control: "iface", Value: "all"},
		{Widget: "system.network", Control: "errs", On: false}, // it was on
		{Widget: "system.network", Control: "go"},
	}
	got := f.ctls.events()
	if len(got) != len(want) {
		t.Fatalf("events = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSelectWrapsAround(t *testing.T) {
	f := newFixture(t)
	zoomNetwork(t, f)
	f.bus.Emitter("system").Control("system.network", "iface", module.ControlState{Options: []string{"all", "eth0", "lo"}, Value: "lo"})
	f.bus.Sync()
	f.press("]")
	f.bus.Emitter("system").Control("system.network", "iface", module.ControlState{Options: []string{"all", "eth0", "lo"}, Value: "all"})
	f.bus.Sync()
	f.press("[")
	got := f.ctls.events()
	if len(got) != 2 || got[0].Value != "all" || got[1].Value != "lo" {
		t.Errorf("%+v", got)
	}
}

func TestControlKeysOnlyWorkWhenZoomed(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	f.press("tab")
	f.press("tab")
	f.press("tab")
	f.press("]") // focused but not zoomed
	f.press("x")
	if got := f.ctls.events(); len(got) != 0 {
		t.Errorf("%+v", got)
	}
	f.press("enter")
	f.press("tab") // zoomed on logs?/next widget without controls
	f.press("]")
	if got := f.ctls.events(); len(got) != 0 {
		t.Errorf("a widget without controls received %+v", got)
	}
}

func TestSelectWithNoOptionsYet(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	f.press("tab")
	f.press("tab")
	f.press("tab")
	f.press("enter")
	f.press("]")
	if got := f.ctls.events(); len(got) != 0 {
		t.Errorf("no options published yet, nothing to select: %+v", got)
	}
	if !strings.Contains(f.m.Content(), "waiting for data") {
		t.Error("the selector should say it waits for data")
	}
}

func TestOptionBarKeepsSelectionVisibleWhenNarrow(t *testing.T) {
	f := newFixture(t)
	opts := []string{"all", "eth0", "eth1", "eth2", "eth3", "wlan0", "docker0", "br-0123456789ab", "lo"}
	bar := f.m.optionBar(module.ControlState{Options: opts, Value: "docker0"}, 30)
	plain := bar // the fixture uses the unstyled theme
	if !strings.Contains(plain, "‹docker0›") || len([]rune(plain)) > 30 {
		t.Errorf("%q (%d runes)", plain, len([]rune(plain)))
	}
	if !strings.Contains(plain, "…") {
		t.Errorf("hidden options should be hinted: %q", plain)
	}
}

func TestDetailWidthsGiveTheLeftoverToTheLog(t *testing.T) {
	f := newFixture(t)
	w, ok := f.m.detailWidths([]string{"system.cpu.cores", "system.network.conns"}, 120)
	if !ok || w[0]+w[1] != 120 || w[1] < logNaturalWidth {
		t.Errorf("widths = %v %v", w, ok)
	}
	// too narrow for both: the caller falls back to stacking
	if _, ok := f.m.detailWidths([]string{"system.cpu.cores", "system.network.conns"}, 90); ok && true {
		w, _ := f.m.detailWidths([]string{"system.cpu.cores", "system.network.conns"}, 90)
		if w[0] < 28 {
			t.Errorf("table squeezed below its minimum: %v", w)
		}
	}
}

func TestDetailHeightsStackedPanels(t *testing.T) {
	f := newFixture(t)
	ids := []string{"system.cpu.info", "system.cpu.cores", "system.network.conns"}
	sum := func(h []int) (n int) {
		for _, x := range h {
			n += x
		}
		return
	}
	h := f.m.detailHeights(ids, 24)
	if len(h) != 3 || h[0] != 6 || h[1] != 7 || h[2] != 11 || sum(h) != 24 { // 4 items + border; 4 rows + header + border; the log gets the rest
		t.Errorf("roomy: %v", h)
	}
	h = f.m.detailHeights(ids, 12) // short screen: the data panels shrink, the log keeps its minimum
	if sum(h) != 12 || len(h) != 3 || h[2] < minDetailH {
		t.Errorf("short: %v", h)
	}
	h = f.m.detailHeights(ids, 9) // not even three minimum panels
	if len(h) >= 3 || sum(h) > 9 {
		t.Errorf("tiny: %v", h)
	}
	// side by side only if three panels fit at natural width
	if _, ok := f.m.detailWidths(append(ids, "system.cpu.cores"), 100); ok {
		t.Error("four panels in 100 columns must be stacked")
	}
}

func TestStackedLogKeepsRoomForTables(t *testing.T) {
	f := newFixture(t)
	big := module.TableData{Columns: []module.Column{{Title: "A"}}}
	for i := 0; i < 40; i++ {
		big.Rows = append(big.Rows, []module.Cell{{Text: "row"}})
	}
	f.bus.Emitter("system").Emit("system.cpu.cores", big)
	f.bus.Sync()
	h := f.m.detailHeights([]string{"system.cpu.cores", "system.network.conns"}, 20)
	if len(h) != 2 || h[0] > maxTableH || h[1] < logMinH || h[0]+h[1] != 20 {
		t.Errorf("a 40-row table must not starve the log: %v", h)
	}
}

func tableOf(vals ...string) module.TableData {
	td := module.TableData{Columns: []module.Column{{Title: "A"}, {Title: "B", Align: module.AlignRight}}}
	for _, v := range vals {
		td.Rows = append(td.Rows, []module.Cell{{Text: "x"}, {Text: v}})
	}
	return td
}

func TestPanelWidthsDoNotJitterWhenValuesChange(t *testing.T) {
	f := newFixture(t)
	f.resize(200, 40)
	em := f.bus.Emitter("system")
	ids := []string{"system.cpu.info", "system.cpu.cores", "system.network.conns"}
	widths := func() []int {
		w, ok := f.m.detailWidths(ids, 200)
		if !ok {
			t.Fatal("should fit side by side")
		}
		return w
	}
	em.Emit("system.cpu.cores", tableOf("1.0M/s", "20B"))
	f.bus.Sync()
	first := widths()
	em.Emit("system.cpu.cores", tableOf("9B")) // the long value is gone
	f.bus.Sync()
	if got := widths(); !slices.Equal(got, first) {
		t.Errorf("widths changed when a value got shorter: %v -> %v", first, got)
	}
	em.Emit("system.cpu.cores", tableOf("123.4M/s", "20B", "3B")) // a longer one: may grow, never shrink
	f.bus.Sync()
	grown := widths()
	if grown[1] < first[1] {
		t.Errorf("shrank: %v -> %v", first, grown)
	}
	// leaving the view forgets the widths, so a table that got huge once is not stuck wide forever
	f.m.sticky.reset()
	em.Emit("system.cpu.cores", tableOf("9B"))
	f.bus.Sync()
	if got := widths(); got[1] >= grown[1] && grown[1] > first[1] {
		t.Errorf("reset did not forget: %v vs %v", got, grown)
	}
}

func TestTableColumnsDoNotJitter(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	em := f.bus.Emitter("system")
	row := func(td module.TableData) string {
		em.Emit("system.cpu.cores", td)
		f.bus.Sync()
		snap, _ := f.bus.Widget("system.cpu.cores", 0)
		return renderTableFloor(plain, snap.Table, 40, 4, f.m.stickyCols("system.cpu.cores", snap.Table))[1]
	}
	a := row(tableOf("123456"))
	b := row(tableOf("7"))
	if len(a) != len(b) || strings.Index(a, "x") != strings.Index(b, "x") {
		t.Errorf("columns moved: %q vs %q", a, b)
	}
	if !strings.HasSuffix(strings.TrimRight(b, " "), "      7") {
		t.Errorf("right-aligned column lost its width: %q", b)
	}
}

func TestSparklineKeepsEnoughHistoryForWideTerminals(t *testing.T) {
	if core.DefaultSparkCap < 400 {
		t.Errorf("a wide terminal would show a half-empty graph: cap = %d", core.DefaultSparkCap)
	}
}

// ---- zoom views written by the user ----

func zoomPages(names map[string][]string) []layout.Page {
	var out []layout.Page
	for name, ids := range names {
		var row layout.Row
		for _, id := range ids {
			row.Cells = append(row.Cells, layout.Cell{WidgetID: id, Weight: 1})
		}
		out = append(out, layout.Page{Name: name, Rows: []layout.Row{row}})
	}
	return out
}

func focusOn(t *testing.T, f *fixture, id string) {
	t.Helper()
	for i := 0; i < 20; i++ {
		ids := f.m.pageIDs()
		if f.m.focus < len(ids) && ids[f.m.focus] == id {
			return
		}
		f.press("tab")
	}
	t.Fatalf("cannot focus %s", id)
}

func TestZoomViewOpensWithBreadcrumbAndNestsWithoutLimit(t *testing.T) {
	f := newFixture(t)
	f.m.o.Layout.Zoom = map[string][]layout.Page{
		"nginx.requests": zoomPages(map[string][]string{"now": {"nginx.requests", "nginx.status", "nginx.traffic"}}),
		"nginx.traffic":  zoomPages(map[string][]string{"graph": {"nginx.traffic", "logs.stream"}}),
	}
	f.resize(120, 30)
	focusOn(t, f, "nginx.requests")
	top := f.m.pageIDs()
	topFocus := f.m.focus

	f.press("enter")
	if len(f.m.parents) != 1 || f.m.zoom {
		t.Fatalf("a configured view opens instead of the default zoom: parents=%d zoom=%v", len(f.m.parents), f.m.zoom)
	}
	head := strings.Split(f.m.Content(), "\n")[0]
	if !strings.HasPrefix(head, "stacktop › nginx.requests") {
		t.Errorf("breadcrumb: %q", head)
	}
	if got := f.m.pageIDs(); len(got) != 3 || got[1] != "nginx.status" {
		t.Errorf("the view's widgets: %v", got)
	}
	if v := f.m.visibleIDs(); slices.Contains(v, "system.cpu") || !slices.Contains(v, "nginx.status") {
		t.Errorf("only the view's widgets are collected: %v", v)
	}
	if !strings.Contains(f.m.Content(), "esc back") {
		t.Error("the footer offers esc")
	}

	// enter on the widget the view is about expands it as usual
	f.press("enter")
	if !f.m.zoom || len(f.m.parents) != 1 {
		t.Errorf("enter on the view's own widget zooms it: zoom=%v parents=%d", f.m.zoom, len(f.m.parents))
	}
	f.press("esc")
	if f.m.zoom || len(f.m.parents) != 1 {
		t.Error("esc first leaves that zoom")
	}

	// another widget with its own view: nest deeper
	focusOn(t, f, "nginx.traffic")
	f.press("enter")
	if len(f.m.parents) != 2 {
		t.Fatalf("depth %d", len(f.m.parents))
	}
	head = strings.Split(f.m.Content(), "\n")[0]
	if !strings.HasPrefix(head, "stacktop › nginx.requests › nginx.traffic") {
		t.Errorf("deeper breadcrumb: %q", head)
	}

	f.press("esc")
	f.press("esc")
	if len(f.m.parents) != 0 || f.m.sub != nil {
		t.Fatal("two escapes lead back to the dashboard")
	}
	if strings.Contains(strings.Split(f.m.Content(), "\n")[0], "›") {
		t.Error("no breadcrumb at the top")
	}
	if f.m.focus != topFocus || !slices.Equal(f.m.pageIDs(), top) {
		t.Errorf("the dashboard is as we left it: focus %d want %d", f.m.focus, topFocus)
	}
}

func TestZoomViewByModuleAndPagesOfItsOwn(t *testing.T) {
	f := newFixture(t)
	f.m.o.Layout.Zoom = map[string][]layout.Page{
		"system": zoomPages(map[string][]string{"load": {"system.cpu", "system.memory"}}),
	}
	f.m.o.Layout.Zoom["system"] = append(f.m.o.Layout.Zoom["system"], layout.Page{Name: "disks", Rows: []layout.Row{{Cells: []layout.Cell{{WidgetID: "system.disk", Weight: 1}}}}})
	f.resize(120, 30)
	focusOn(t, f, "system.memory")
	f.press("enter")
	if f.m.key != "system" || len(f.m.parents) != 1 {
		t.Fatalf("a module key covers its widgets: key=%q", f.m.key)
	}
	if !strings.Contains(strings.Split(f.m.Content(), "\n")[0], "› system › load") {
		t.Errorf("the page name is in the breadcrumb: %q", strings.Split(f.m.Content(), "\n")[0])
	}
	f.press("2")
	if !strings.Contains(strings.Split(f.m.Content(), "\n")[0], "› system › disks") || f.m.pageIDs()[0] != "system.disk" {
		t.Errorf("1-9 switch the view's own pages: %q", strings.Split(f.m.Content(), "\n")[0])
	}
	// inside a module view, enter on a widget of the same module zooms it
	f.press("enter")
	if !f.m.zoom || len(f.m.parents) != 1 {
		t.Error("no endless self-nesting")
	}
	f.press("esc")
	f.press("esc")
	if len(f.m.parents) != 0 || f.m.page != 0 {
		t.Errorf("back at the dashboard: parents=%d page=%d", len(f.m.parents), f.m.page)
	}
}

func TestWidgetWithoutZoomViewKeepsDefaultZoom(t *testing.T) {
	f := newFixture(t)
	f.m.o.Layout.Zoom = map[string][]layout.Page{"nginx.requests": zoomPages(map[string][]string{"x": {"nginx.requests"}})}
	f.resize(120, 30)
	f.press("enter") // system.cpu has none
	if !f.m.zoom || len(f.m.parents) != 0 {
		t.Errorf("zoom=%v parents=%d", f.m.zoom, len(f.m.parents))
	}
}

func TestZoomPanelsOpenTheirOwnZoomAndShowBreadcrumb(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 40)
	head := func() string { return strings.Split(f.m.Content(), "\n")[0] }
	f.press("enter") // cpu: a zoom with details
	if !strings.HasPrefix(head(), "stacktop › system.cpu") || f.m.zoom != true || len(f.m.parents) != 0 {
		t.Errorf("a plain zoom is on the path too: %q", head())
	}
	f.press("tab")
	if f.m.zfocus != 1 {
		t.Fatalf("zfocus %d", f.m.zfocus)
	}
	f.press("enter") // the first detail panel, zoomed on a screen of its own
	if len(f.m.parents) != 1 || !f.m.zoom || !f.m.zframe {
		t.Fatalf("parents=%d zoom=%v zframe=%v", len(f.m.parents), f.m.zoom, f.m.zframe)
	}
	if !strings.HasPrefix(head(), "stacktop › system.cpu › system.cpu.info") {
		t.Errorf("the path grows: %q", head())
	}
	f.press("esc") // one esc is enough: that screen only existed to show the widget
	if len(f.m.parents) != 0 || !f.m.zoom || f.m.zfocus != 1 || f.m.zframe {
		t.Errorf("back in the cpu zoom on the same panel: parents=%d zoom=%v zfocus=%d", len(f.m.parents), f.m.zoom, f.m.zfocus)
	}
	f.press("esc")
	if f.m.zoom || strings.Contains(head(), "›") {
		t.Errorf("out again: %q", head())
	}
}

func TestPanelsThatOpenMoreAreMarked(t *testing.T) {
	f := newFixture(t)
	f.m.o.Layout.Zoom = map[string][]layout.Page{"nginx.requests": zoomPages(map[string][]string{"x": {"nginx.requests"}})}
	f.resize(140, 40)
	c := f.m.Content()
	if !strings.Contains(c, "cpu »") || !strings.Contains(c, "requests (nginx) »") {
		t.Errorf("widgets with details or a view of their own carry a »:\n%s", c)
	}
	if strings.Contains(c, "memory »") || strings.Contains(c, "disk »") {
		t.Error("plain widgets carry none")
	}
}

// ---- filter ----

func (f *fixture) typeText(text string) {
	for _, r := range text {
		f.press(string(r))
	}
}

func TestFilterTableLogsAndStat(t *testing.T) {
	f := newFixture(t)
	f.resize(140, 40)
	focusOn(t, f, "nginx.requests")
	f.press("/")
	if f.m.prompt == nil || !strings.Contains(f.m.Content(), "/ ▌") {
		t.Fatalf("the prompt opens in the footer:\n%s", f.m.Content())
	}
	f.typeText("login")
	c := f.m.Content()
	if !strings.Contains(c, "/login") || strings.Contains(c, "/api/users") {
		t.Errorf("only matching rows stay, live while typing:\n%s", c)
	}
	if !strings.Contains(c, "requests (nginx)  /login") {
		t.Errorf("the panel title says it is filtered")
	}
	f.press("enter") // keep
	if f.m.prompt != nil || !strings.Contains(f.m.Content(), "requests (nginx)  /login") || strings.Contains(f.m.Content(), "/api/users") {
		t.Error("enter keeps the filter")
	}
	// case-insensitive, and other panels are untouched
	f.press("/")
	for range "login" {
		f.press("backspace")
	}
	f.typeText("POST")
	if !strings.Contains(f.m.Content(), "/login") || !strings.Contains(f.m.Content(), "Started Session 42") {
		t.Errorf("POST matches case-insensitively; logs.stream is not filtered")
	}
	f.press("esc") // clears
	if len(f.m.filters) != 0 || !strings.Contains(f.m.Content(), "/api/users") {
		t.Error("esc removes the filter")
	}

	// a log panel: source and text are both searched
	focusOn(t, f, "logs.stream")
	f.press("/")
	f.typeText("laravel")
	c = f.m.Content()
	if !strings.Contains(c, "Slow query detected") || strings.Contains(c, "Started Session") {
		t.Errorf("log filter by source:\n%s", c)
	}
	f.press("enter")

	// nothing matches
	focusOn(t, f, "nginx.status")
	f.press("/")
	f.typeText("zzz")
	if !strings.Contains(f.m.Content(), "nothing matches zzz") {
		t.Error("an empty result says so")
	}
	f.press("esc")
}

func TestFilterRegexAndInvalidRegex(t *testing.T) {
	f := newFixture(t)
	f.resize(140, 40)
	focusOn(t, f, "nginx.requests")
	f.press("/")
	f.typeText("re:/(api|nope)")
	c := f.m.Content()
	if !strings.Contains(c, "/api/users") || strings.Contains(c, "/login") {
		t.Errorf("regex:\n%s", c)
	}
	f.typeText("(") // now it does not compile
	foot := f.m.Content()
	if !strings.Contains(foot, "invalid regex") || !strings.Contains(foot, "/login") {
		t.Errorf("an invalid regex shows everything and says so")
	}
	f.press("esc")
}

func TestPromptSwallowsKeysAndWorksInZoom(t *testing.T) {
	f := newFixture(t)
	f.resize(140, 40)
	f.press("/")
	if cmd := f.press("q"); cmd != nil {
		t.Error("q is text inside the prompt, not quit")
	}
	if string(f.m.prompt.buf) != "q" {
		t.Errorf("%q", string(f.m.prompt.buf))
	}
	f.press("esc")
	// inside a zoom the filter belongs to the focused panel
	f.press("enter")
	f.press("tab") // cpu info panel
	id := f.m.focusedID()
	f.press("/")
	f.typeText("model")
	if f.m.filters[id].raw != "model" || len(f.m.filters) != 1 {
		t.Errorf("filter on %q: %+v", id, f.m.filters)
	}
	f.press("enter")
	if !strings.Contains(f.m.Content(), "Xeon") || strings.Contains(f.m.Content(), "iowait") {
		t.Errorf("stat lines are filtered:\n%s", f.m.Content())
	}
}
