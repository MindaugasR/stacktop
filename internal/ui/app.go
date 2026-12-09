package ui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/stacktop/stacktop/internal/core"
	"github.com/stacktop/stacktop/internal/layout"
	"github.com/stacktop/stacktop/pkg/module"
)

// Source is what the UI reads from the data bus.
type Source interface {
	Widget(id string, maxLogs int) (core.WidgetSnapshot, bool)
	ModuleStatus(name string) (module.ModuleStatus, bool)
	Version() uint64
}

// Visibility tells the scheduler which widgets are on screen.
type Visibility interface{ SetVisible(ids []string) }

// WidgetLookup resolves widget ids to their spec and module.
type WidgetLookup interface {
	Widget(id string) (core.WidgetInfo, bool)
}

// HeaderInfo is shown in the header line.
type HeaderInfo struct {
	Host   string
	Uptime time.Duration
	Load   float64
}

// Options configure the UI.
type Options struct {
	Source   Source
	Visible  Visibility
	Registry WidgetLookup
	Layout   layout.Layout
	Theme    string
	MaxFPS   int
	Modules  []string // module names in header order
	Header   func() HeaderInfo
	Now      func() time.Time
	Warnings []string // layout problems, shown in help
}

type tickMsg time.Time

// Model is the Bubble Tea model.
type Model struct {
	o  Options
	th Theme

	w, h    int
	page    int
	focus   int
	zoom    bool
	paused  bool
	help    bool
	frozen  *frozenSource
	view    string
	lastVer uint64
	hdr     HeaderInfo
	hdrAt   time.Time
	apply   *applier
}

// New builds the model and starts the visibility worker.
func New(o Options) *Model {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.MaxFPS <= 0 {
		o.MaxFPS = 4
	}
	m := &Model{o: o, th: NewTheme(o.Theme), apply: newApplier(o.Visible)}
	if o.Header != nil {
		m.hdr, m.hdrAt = o.Header(), o.Now()
	}
	m.requestVisible()
	return m
}

// rendererFPS is how often Bubble Tea may flush a frame to the terminal. Data
// driven redraws are already throttled to ui.max_fps by the tick in Update; the
// renderer only needs to be fast enough for key presses to feel instant, and
// far below its default of 60 so an idle dashboard does not wake up all the time.
func rendererFPS(maxFPS int) int { return max(maxFPS, 10) }

// Close stops the background visibility worker.
func (m *Model) Close() { m.apply.close() }

// Run starts the program and blocks until the user quits.
func Run(o Options) error {
	m := New(o)
	defer m.Close()
	_, err := tea.NewProgram(m, tea.WithFPS(rendererFPS(m.o.MaxFPS))).Run()
	return err
}

// ---- visibility worker: latest request wins, never blocks the UI ----

type applier struct {
	vis     Visibility
	mu      sync.Mutex
	pending []string
	has     bool
	wake    chan struct{}
	done    chan struct{}
	once    sync.Once
}

func newApplier(v Visibility) *applier {
	a := &applier{vis: v, wake: make(chan struct{}, 1), done: make(chan struct{})}
	if v != nil {
		go a.loop()
	}
	return a
}

func (a *applier) request(ids []string) {
	if a.vis == nil {
		return
	}
	a.mu.Lock()
	a.pending, a.has = ids, true
	a.mu.Unlock()
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *applier) loop() {
	for {
		select {
		case <-a.wake:
		case <-a.done:
			return
		}
		a.mu.Lock()
		ids, ok := a.pending, a.has
		a.has = false
		a.mu.Unlock()
		if ok {
			a.vis.SetVisible(ids)
		}
	}
}

func (a *applier) close() { a.once.Do(func() { close(a.done) }) }

// ---- paused view: a frozen copy of the page's widgets ----

type frozenSource struct {
	snaps  map[string]core.WidgetSnapshot
	Source // statuses stay live
}

func (f *frozenSource) Widget(id string, _ int) (core.WidgetSnapshot, bool) {
	s, ok := f.snaps[id]
	return s, ok
}

func (m *Model) freeze() {
	f := &frozenSource{snaps: map[string]core.WidgetSnapshot{}, Source: m.o.Source}
	for _, id := range m.pageIDs() {
		if s, ok := m.o.Source.Widget(id, 0); ok {
			f.snaps[id] = s
		}
	}
	m.frozen = f
}

func (m *Model) src() Source {
	if m.paused && m.frozen != nil {
		return m.frozen
	}
	return m.o.Source
}

// ---- helpers ----

func (m *Model) pageIDs() []string {
	if m.page >= len(m.o.Layout.Pages) {
		return nil
	}
	return m.o.Layout.Pages[m.page].WidgetIDs()
}

func (m *Model) requestVisible() { m.apply.request(m.pageIDs()) }

func (m *Model) typeOf(id string) module.WidgetType {
	if info, ok := m.o.Registry.Widget(id); ok {
		return info.Type
	}
	return module.Stat
}

func (m *Model) titleOf(id string) string {
	info, ok := m.o.Registry.Widget(id)
	if !ok {
		return id
	}
	if info.Module == "system" || info.Title == info.Module {
		return info.Title
	}
	return fmt.Sprintf("%s (%s)", info.Title, info.Module)
}

// ---- Bubble Tea ----

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd { return m.tick() }

func (m *Model) tick() tea.Cmd {
	return tea.Tick(time.Second/time.Duration(m.o.MaxFPS), func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.rebuild()
	case tickMsg:
		// Redraw only when something changed; this is the fps throttle.
		dirty := m.refreshHeader()
		if !m.paused && m.o.Source.Version() != m.lastVer {
			dirty = true
		}
		if dirty {
			m.rebuild()
		}
		return m, m.tick()
	case tea.KeyPressMsg:
		return m.onKey(msg)
	}
	return m, nil
}

func (m *Model) refreshHeader() bool {
	if m.o.Header == nil {
		return false
	}
	now := m.o.Now()
	if !m.hdrAt.IsZero() && now.Sub(m.hdrAt) < time.Second {
		return false
	}
	m.hdrAt = now
	old := m.headerLine()
	m.hdr = m.o.Header()
	return m.headerLine() != old
}

func (m *Model) onKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	ids := m.pageIDs()
	switch s := k.String(); s {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "?":
		m.help = !m.help
	case "esc":
		if m.help {
			m.help = false
		} else {
			m.zoom = false
		}
	case "enter":
		m.zoom = len(ids) > 0
	case "tab":
		if n := len(ids); n > 0 {
			m.focus = (m.focus + 1) % n
		}
	case "shift+tab":
		if n := len(ids); n > 0 {
			m.focus = (m.focus + n - 1) % n
		}
	case "p":
		m.paused = !m.paused
		if m.paused {
			m.freeze()
		} else {
			m.frozen = nil
		}
	default:
		if len(s) == 1 && s[0] >= '1' && s[0] <= '9' {
			if idx := int(s[0] - '1'); idx < len(m.o.Layout.Pages) && idx != m.page {
				m.page, m.focus, m.zoom = idx, 0, false
				if m.paused {
					m.freeze()
				}
				m.requestVisible()
			}
		}
	}
	m.rebuild()
	return m, nil
}

// View implements tea.Model.
func (m *Model) View() tea.View {
	v := tea.NewView(m.view)
	v.AltScreen = true
	return v
}

// Content returns the last rendered frame (used by tests).
func (m *Model) Content() string { return m.view }

func (m *Model) rebuild() {
	m.lastVer = m.o.Source.Version()
	m.view = m.render()
}

// ---- rendering ----

func (m *Model) render() string {
	if m.w <= 0 || m.h <= 0 {
		return ""
	}
	bodyH := max(m.h-2, 1)
	var body []string
	switch {
	case m.help:
		body = m.renderHelp(m.w, bodyH)
	case len(m.o.Layout.Pages) == 0:
		body = normalize([]string{m.th.Warn.Render("no widgets to show: nothing was detected and no layout is configured")}, m.w, bodyH)
	case m.zoom:
		body = m.renderZoom(m.w, bodyH)
	default:
		body = m.renderPage(m.w, bodyH)
	}
	lines := append([]string{m.renderHeader()}, body...)
	lines = append(lines, m.renderFooter())
	return strings.Join(lines, "\n")
}

func (m *Model) panelFor(id string, w, h int, focused bool) []string {
	snap, ok := m.src().Widget(id, h)
	var content []string
	switch {
	case !ok:
		content = renderWaiting(m.th, w-2, h-2)
	default:
		content = renderWidget(m.th, snap, w-2, h-2)
	}
	return renderPanel(m.th, m.titleOf(id), content, w, h, focused)
}

func (m *Model) renderPage(w, h int) []string {
	ids := m.pageIDs()
	cells, _ := computeGrid(m.o.Layout.Pages[m.page], m.typeOf, w, h)
	segs := make([][]string, h) // per screen row: the pieces of side-by-side panels, left to right
	for _, c := range cells {
		focused := m.focus < len(ids) && ids[m.focus] == c.ID
		for i, line := range m.panelFor(c.ID, c.W, c.H, focused) {
			if c.Y+i < h {
				segs[c.Y+i] = append(segs[c.Y+i], line)
			}
		}
	}
	canvas := make([]string, h)
	for i := range canvas {
		canvas[i] = padRight(strings.Join(segs[i], ""), w)
	}
	return canvas
}

func (m *Model) renderZoom(w, h int) []string {
	ids := m.pageIDs()
	if len(ids) == 0 {
		return blank(w, h)
	}
	return m.panelFor(ids[min(m.focus, len(ids)-1)], w, h, true)
}

func (m *Model) headerLine() string {
	parts := []string{"stacktop"}
	if m.hdr.Host != "" {
		parts = append(parts, m.hdr.Host)
	}
	if m.w >= narrowBelow {
		if m.hdr.Uptime > 0 {
			parts = append(parts, "up "+humanDuration(m.hdr.Uptime))
		}
		if m.hdr.Load > 0 {
			parts = append(parts, fmt.Sprintf("load %.2f", m.hdr.Load))
		}
	}
	return strings.Join(parts, " · ")
}

func (m *Model) renderHeader() string {
	left := m.th.Accent.Render("stacktop") + m.th.Muted.Render(strings.TrimPrefix(m.headerLine(), "stacktop"))
	var right []string
	for _, name := range m.o.Modules {
		st, ok := m.o.Source.ModuleStatus(name)
		if !ok {
			continue
		}
		dot := m.th.StateStyle(st.State).Render("●")
		if m.w >= narrowBelow {
			dot += " " + m.th.Text.Render(name)
		}
		right = append(right, dot)
	}
	clock := m.th.Muted.Render(m.o.Now().Format("15:04"))
	r := strings.Join(right, "  ")
	if r != "" {
		r += "  "
	}
	r += clock
	gap := m.w - lipgloss.Width(left) - lipgloss.Width(r)
	if gap < 1 {
		return padRight(clip(left, max(m.w-lipgloss.Width(r)-1, 0))+" "+r, m.w)
	}
	return left + strings.Repeat(" ", gap) + r
}

func (m *Model) renderFooter() string {
	keys := "tab focus  enter zoom  p pause  ? help  q quit"
	if n := len(m.o.Layout.Pages); n > 1 {
		keys = fmt.Sprintf("tab focus  enter zoom  p pause  1-%d pages  ? help  q quit", n)
	}
	if m.zoom {
		keys = "esc back  " + keys
	}
	left := m.th.Muted.Render(keys)
	var right string
	if m.paused {
		right = m.th.Warn.Render("PAUSED")
	}
	if ids := m.pageIDs(); m.focus < len(ids) && m.w >= 80 {
		f := m.th.Muted.Render(m.titleOf(ids[m.focus]))
		if right != "" {
			right = f + "  " + right
		} else {
			right = f
		}
	}
	gap := m.w - lipgloss.Width(left) - lipgloss.Width(right) - 1
	if gap < 1 {
		return padRight(clip(left, m.w), m.w)
	}
	return " " + left + strings.Repeat(" ", gap) + right
}

func (m *Model) renderHelp(w, h int) []string {
	lines := []string{
		m.th.Accent.Render("Keys"),
		"  tab / shift+tab   focus next / previous panel",
		"  enter / esc       zoom focused panel / back",
		"  p                 pause / resume updates",
		"  1-9               switch page",
		"  ?                 this help",
		"  q, ctrl+c         quit",
		"",
		m.th.Accent.Render("Modules"),
	}
	any := false
	for _, name := range m.o.Modules {
		st, ok := m.o.Source.ModuleStatus(name)
		if !ok {
			continue
		}
		any = true
		msg := st.Message
		if msg == "" {
			msg = st.State.String()
		}
		lines = append(lines, "  "+m.th.StateStyle(st.State).Render("●")+" "+fit(name, 10)+" "+m.th.Muted.Render(msg))
	}
	if !any {
		lines = append(lines, m.th.Muted.Render("  none detected"))
	}
	if len(m.o.Warnings) > 0 {
		lines = append(lines, "", m.th.Warn.Render("Layout warnings"))
		for _, wmsg := range m.o.Warnings {
			lines = append(lines, "  "+wmsg)
		}
	}
	inner := normalize(lines, max(w-2, 0), max(h-2, 0))
	return renderPanel(m.th, "help", inner, w, h, true)
}
