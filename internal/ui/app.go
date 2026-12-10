package ui

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/internal/layout"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// Source is what the UI reads from the data bus.
type Source interface {
	Widget(id string, maxLogs int) (core.WidgetSnapshot, bool)
	ModuleStatus(name string) (module.ModuleStatus, bool)
	Version() uint64
	Control(widgetID, controlID string) (module.ControlState, bool)
}

// ControlSink receives the user's operations of module controls. It must not
// block: the UI calls it from its event loop.
type ControlSink interface{ Control(ev module.ControlEvent) }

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
	Controls ControlSink // optional; without it control keys do nothing
	Layout   layout.Layout
	Theme    string
	MaxFPS   int
	Modules  []string // module names in header order
	Header   func() HeaderInfo
	Now      func() time.Time
	Warnings []string      // layout problems, shown in help
	Actions  Actions       // what `:` commands may change
	TV       bool          // wall-screen mode: no footer, no focus mark, pages rotate
	Rotate   time.Duration // time per page in TV mode
	NoMouse  bool          // leave the mouse to the terminal (text selection) and give up wheel scrolling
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
	zfocus  int               // while zoomed: 0 is the widget, 1.. its detail panels
	zframe  bool              // this view exists only to zoom one widget opened from another zoom
	filters map[string]filter // by widget id: what `/` typed
	prompt  *prompt           // the input line while one is open
	info    []string          // text shown over the page by a command; esc closes
	msg     string            // last command result, shown in the footer for a while
	msgBad  bool
	msgAt   time.Time
	sub     []layout.Page // screens of the zoom view we are in; nil at the top level
	key     string        // what opened them (a zoom key); "" at the top level
	parents []viewState   // the screens we came from, nearest last
	paused  bool
	pageAt  time.Time // when the current page came up (TV rotation)
	help    bool
	frozen  *frozenSource
	held    map[string][]module.LogLine // log panels being read: the buffer as it was when scrolling started
	off     map[string]int              // by widget id: entries scrolled back from the newest
	sticky  sticky
	view    string
	lastVer uint64
	hdr     HeaderInfo
	hdrAt   time.Time
	apply   *applier
}

// viewState is what is remembered of a screen while another is open on top.
type viewState struct {
	sub   []layout.Page
	key   string
	page  int
	focus int
	zoom  bool
	zf    int
	zfr   bool
}

// pages are the screens in view now: the top-level layout, or those of the zoom
// view we opened.
func (m *Model) pages() []layout.Page {
	if m.sub != nil {
		return m.sub
	}
	return m.o.Layout.Pages
}

// openView puts a zoom view on top of the current screen.
func (m *Model) openView(key string, pages []layout.Page) {
	m.parents = append(m.parents, viewState{m.sub, m.key, m.page, m.focus, m.zoom, m.zfocus, m.zframe})
	m.sub, m.key, m.page, m.focus, m.zoom, m.zfocus, m.zframe = pages, key, 0, 0, false, 0, false
}

// openZoomOf opens the screen behind a panel of the current zoom: the widget's
// own zoom view when it has one, else the widget zoomed on a screen of its own,
// so the path in the header grows and esc steps back.
func (m *Model) openZoomOf(id string) {
	if key, pages, ok := m.zoomView(id); ok {
		m.openView(key, pages)
		return
	}
	one := layout.Page{Name: id, Rows: []layout.Row{{Cells: []layout.Cell{{WidgetID: id, Weight: 1}}}}}
	m.openView(id, []layout.Page{one})
	m.zoom, m.zframe = true, true
}

// hasMore reports whether enter on the widget shows more than the widget
// itself: a view of the user's own, or the panels its module declares.
func (m *Model) hasMore(id string) bool {
	if _, _, ok := m.zoomView(id); ok {
		return true
	}
	return len(m.detailsOf(id)) > 0
}

// closeView goes back to the screen the current view was opened from.
func (m *Model) closeView() {
	p := m.parents[len(m.parents)-1]
	m.parents = m.parents[:len(m.parents)-1]
	m.sub, m.key, m.page, m.focus, m.zoom, m.zfocus, m.zframe = p.sub, p.key, p.page, p.focus, p.zoom, p.zf, p.zfr
}

// zoomView is the screen `enter` opens for id, unless that is the view we are
// already in (then enter simply expands the widget).
func (m *Model) zoomView(id string) (key string, pages []layout.Page, ok bool) {
	if len(m.o.Layout.Zoom) == 0 {
		return "", nil, false
	}
	mod := ""
	if info, found := m.o.Registry.Widget(id); found {
		mod = info.Module
	}
	key, pages, ok = m.o.Layout.ZoomFor(id, mod)
	if ok && key == m.key {
		// a view written for a module also covers its widgets inside itself; try
		// the widget's own entry before giving up
		if k2, p2, ok2 := m.o.Layout.ZoomFor(id, ""); ok2 && k2 != m.key {
			return k2, p2, true
		}
		return "", nil, false
	}
	return key, pages, ok
}

// breadcrumb is where we are, for the header: the zoom views we passed through
// and, in the current one, the page.
func (m *Model) breadcrumb() string {
	if m.sub == nil && !m.zoom {
		return ""
	}
	var keys []string
	for _, p := range m.parents {
		if p.key != "" {
			keys = append(keys, p.key)
		}
		if p.zoom && !p.zfr { // we left a zoom of this widget to open one of its panels
			pages := p.sub
			if pages == nil {
				pages = m.o.Layout.Pages
			}
			if p.page < len(pages) {
				if ids := pages[p.page].WidgetIDs(); len(ids) > 0 {
					keys = append(keys, ids[min(p.focus, len(ids)-1)])
				}
			}
		}
	}
	if m.key != "" {
		keys = append(keys, m.key)
	}
	if pgs := m.pages(); m.sub != nil && len(pgs) > 1 && m.page < len(pgs) && pgs[m.page].Name != "" && pgs[m.page].Name != m.key {
		keys = append(keys, pgs[m.page].Name)
	}
	if ids := m.pageIDs(); m.zoom && !m.zframe && len(ids) > 0 {
		keys = append(keys, ids[min(m.focus, len(ids)-1)])
	}
	return " › " + strings.Join(keys, " › ")
}

// New builds the model and starts the visibility worker.
func New(o Options) *Model {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.MaxFPS <= 0 {
		o.MaxFPS = 4
	}
	if o.TV && o.Rotate <= 0 {
		o.Rotate = 20 * time.Second
	}
	m := &Model{o: o, th: NewTheme(o.Theme), apply: newApplier(o.Visible), pageAt: o.Now()}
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

func (f *frozenSource) Widget(id string, n int) (core.WidgetSnapshot, bool) {
	if s, ok := f.snaps[id]; ok {
		return s, true
	}
	return f.Source.Widget(id, n) // not on the page when frozen (a detail widget opened by zoom)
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
	if m.page >= len(m.pages()) {
		return nil
	}
	return m.pages()[m.page].WidgetIDs()
}

// visibleIDs are the widgets that must be collected now: the page's widgets,
// plus the detail widgets of the focused one while it is zoomed.
func (m *Model) visibleIDs() []string {
	ids := m.pageIDs()
	if !m.zoom || len(ids) == 0 {
		return ids
	}
	return append(slices.Clone(ids), m.detailsOf(ids[min(m.focus, len(ids)-1)])...)
}

// focusedID is the panel keys act on: the focused widget, or the focused
// panel of a zoom.
func (m *Model) focusedID() string {
	ids := m.pageIDs()
	if len(ids) == 0 {
		return ""
	}
	if p := m.zoomPanels(); m.zoom && m.zfocus < len(p) {
		return p[m.zfocus]
	}
	return ids[min(m.focus, len(ids)-1)]
}

// zoomPanels are the panels of the zoom in view: the widget, then its details.
func (m *Model) zoomPanels() []string {
	ids := m.pageIDs()
	if len(ids) == 0 {
		return nil
	}
	id := ids[min(m.focus, len(ids)-1)]
	return append([]string{id}, m.detailsOf(id)...)
}

func (m *Model) detailsOf(id string) []string {
	if info, ok := m.o.Registry.Widget(id); ok {
		return info.Detail
	}
	return nil
}

func (m *Model) requestVisible() { m.apply.request(m.visibleIDs()) }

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
		if m.rotate() {
			dirty = true
		}
		if m.msg != "" {
			if _, live := m.currentNotice(); !live {
				m.msg, dirty = "", true
			}
		}
		if !m.paused && m.o.Source.Version() != m.lastVer {
			dirty = true
		}
		if dirty {
			m.rebuild()
		}
		return m, m.tick()
	case tea.KeyPressMsg:
		return m.onKey(msg)
	case tea.MouseWheelMsg:
		if m.prompt == nil && !m.help && m.info == nil {
			m.onWheel(msg)
			m.rebuild()
		}
	}
	return m, nil
}

// rotate moves a TV-mode dashboard to its next page when the time is up. It
// stays put while paused, zoomed, in a sub-view or typing, and a key press
// restarts the clock so a page someone is looking at is not taken away.
func (m *Model) rotate() bool {
	if !m.o.TV || m.paused || m.zoom || m.sub != nil || m.prompt != nil || m.help || m.info != nil {
		return false
	}
	n := len(m.o.Layout.Pages)
	if n < 2 || m.o.Now().Sub(m.pageAt) < m.o.Rotate {
		return false
	}
	m.gotoPage((m.page + 1) % n)
	return true
}

func (m *Model) gotoPage(idx int) {
	m.page, m.focus, m.zoom, m.zfocus = idx, 0, false, 0
	m.pageAt = m.o.Now()
	m.sticky.reset()
	if m.paused {
		m.freeze()
	}
	m.requestVisible()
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
	m.pageAt = m.o.Now()
	if m.prompt != nil {
		return m.onPromptKey(k)
	}
	ids := m.pageIDs()
	switch s := k.String(); s {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "?":
		m.help = !m.help
	case ":":
		if !m.help {
			m.prompt, m.info = &prompt{kind: ':'}, nil
		}
	case "/":
		if id := m.focusedID(); id != "" && !m.help {
			m.prompt = &prompt{kind: '/', buf: []rune(m.filters[id].raw), id: id}
		}
	case "esc":
		if m.info != nil {
			m.info = nil
		} else if m.help {
			m.help = false
		} else if m.zoom && !m.zframe {
			m.zoom, m.zfocus = false, 0
			m.sticky.reset()
			m.requestVisible()
		} else if m.zframe || len(m.parents) > 0 {
			m.closeView()
			m.sticky.reset()
			if m.paused {
				m.freeze()
			}
			m.requestVisible()
		}
	case "enter":
		if m.zoom {
			if d := m.zoomPanels(); m.zfocus > 0 && m.zfocus < len(d) {
				m.openZoomOf(d[m.zfocus])
				if m.paused {
					m.freeze()
				}
				m.sticky.reset()
				m.requestVisible()
			}
		} else if len(ids) > 0 {
			if key, pages, ok := m.zoomView(ids[min(m.focus, len(ids)-1)]); ok {
				m.openView(key, pages)
				if m.paused {
					m.freeze()
				}
			} else {
				m.zoom, m.zfocus = true, 0
			}
			m.sticky.reset()
			m.requestVisible()
		}
	case "tab":
		if m.zoom {
			m.zfocus = (m.zfocus + 1) % max(len(m.zoomPanels()), 1)
			m.sticky.reset()
		} else if n := len(ids); n > 0 {
			m.focus = (m.focus + 1) % n
			m.sticky.reset()
			m.requestVisible()
		}
	case "shift+tab":
		if m.zoom {
			n := max(len(m.zoomPanels()), 1)
			m.zfocus = (m.zfocus + n - 1) % n
			m.sticky.reset()
		} else if n := len(ids); n > 0 {
			m.focus = (m.focus + n - 1) % n
			m.sticky.reset()
			m.requestVisible()
		}
	case "m":
		m.o.NoMouse = !m.o.NoMouse
		if m.o.NoMouse {
			m.notice("mouse off: select and copy text with the terminal (press m for wheel scrolling again)", false)
		} else {
			m.notice("mouse on: wheel scrolls logs (hold shift to select text)", false)
		}
	case "p":
		m.paused = !m.paused
		if m.paused {
			m.freeze()
		} else {
			m.frozen = nil
		}
	default:
		if !m.help {
			if cmd, ok := m.copyKey(s); ok {
				m.rebuild()
				return m, cmd
			}
			if m.scrollKey(s) {
				break
			}
		}
		if m.controlKey(s) {
			return m, nil
		}
		if len(s) == 1 && s[0] >= '1' && s[0] <= '9' {
			if idx := int(s[0] - '1'); idx < len(m.pages()) && idx != m.page {
				m.gotoPage(idx)
			}
		}
	}
	m.rebuild()
	return m, nil
}

// onPromptKey edits the input line. A filter applies as it is typed; enter
// keeps it, esc removes it.
func (m *Model) onPromptKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p := m.prompt
	switch s := k.String(); s {
	case "ctrl+c":
		return m, tea.Quit
	case "enter":
		m.prompt = nil
		if p.kind == ':' {
			if m.runCommand(strings.TrimSpace(string(p.buf))) {
				return m, tea.Quit
			}
		}
	case "esc":
		if p.kind == '/' {
			m.setFilter(p.id, "")
		}
		m.prompt = nil
	case "backspace":
		if len(p.buf) > 0 {
			p.buf = p.buf[:len(p.buf)-1]
		}
	case "ctrl+u":
		p.buf = nil
	default:
		if k.Text != "" {
			p.buf = append(p.buf, []rune(k.Text)...)
		}
	}
	if m.prompt != nil && p.kind == '/' {
		m.setFilter(p.id, string(p.buf))
	}
	m.rebuild()
	return m, nil
}

func (m *Model) setFilter(id, raw string) {
	if raw == "" {
		delete(m.filters, id)
		return
	}
	if m.filters == nil {
		m.filters = map[string]filter{}
	}
	m.filters[id] = parseFilter(raw)
}

// View implements tea.Model.
func (m *Model) View() tea.View {
	v := tea.NewView(m.view)
	v.AltScreen = true
	if !m.o.NoMouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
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
	if m.o.TV && m.prompt == nil {
		bodyH = max(m.h-1, 1) // no footer
	}
	var body []string
	switch {
	case m.info != nil:
		body = renderPanel(m.th, "command", normalize(m.info, max(m.w-2, 0), max(bodyH-2, 0)), m.w, bodyH, true)
	case m.help:
		body = m.renderHelp(m.w, bodyH)
	case len(m.pages()) == 0:
		body = normalize([]string{m.th.Warn.Render("no widgets to show: nothing was detected and no layout is configured")}, m.w, bodyH)
	case m.zoom:
		body = m.renderZoom(m.w, bodyH)
	default:
		body = m.renderPage(m.w, bodyH)
	}
	lines := append([]string{m.renderHeader()}, body...)
	if m.prompt != nil || !m.o.TV {
		lines = append(lines, m.renderFooter())
	}
	return strings.Join(lines, "\n")
}

func (m *Model) panelFor(id string, w, h int, focused bool) []string {
	f := m.filters[id]
	n := h
	if f.active() {
		n = 1 << 20 // the matches may be anywhere in the buffer
	}
	snap, ok := m.src().Widget(id, n)
	held, reading := m.held[id]
	if ok && reading {
		snap.Logs = held
	}
	if ok {
		snap = f.apply(snap)
	}
	if ok && reading {
		snap.Logs = snap.Logs[:max(len(snap.Logs)-m.off[id], min(len(snap.Logs), 1))]
	}
	var content []string
	switch {
	case !ok:
		content = renderWaiting(m.th, w-2, h-2)
	case f.empty(snap):
		content = normalize([]string{m.th.Muted.Render("nothing matches " + f.raw)}, w-2, h-2)
	default:
		var floor []int
		if snap.Type == module.Table {
			floor = m.stickyCols(id, snap.Table)
		}
		content = renderWidget(m.th, snap, w-2, h-2, floor, m.zoom) // zoomed logs wrap, so long statements are not cut
	}
	title := m.titleOf(id)
	if !m.o.TV && m.hasMore(id) && (!m.zoom || len(m.zoomPanels()) == 0 || m.zoomPanels()[0] != id) {
		title += " »" // enter opens more than this widget
	}
	if f.raw != "" {
		title += "  /" + f.raw
	}
	if reading {
		title += fmt.Sprintf("  ⏸ scrolled back %d · end = follow", m.off[id])
	}
	return renderPanel(m.th, title, content, w, h, focused)
}

func (m *Model) renderPage(w, h int) []string {
	ids := m.pageIDs()
	cells, _ := computeGrid(m.pages()[m.page], m.typeOf, w, h)
	segs := make([][]string, h) // per screen row: the pieces of side-by-side panels, left to right
	for _, c := range cells {
		focused := !m.o.TV && m.focus < len(ids) && ids[m.focus] == c.ID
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
	id := ids[min(m.focus, len(ids)-1)]
	details := m.detailsOf(id)
	if len(details) == 0 {
		ctl := m.controlLines(id, w)
		if len(ctl) == 0 || h < minDetailH+len(ctl) {
			return m.panelFor(id, w, h, true)
		}
		return append(m.panelFor(id, w, h-len(ctl), true), ctl...)
	}
	mainH := m.zoomMainHeight(id, h)
	ctl := m.controlLines(id, w)
	if h-mainH-len(ctl) < minDetailH {
		return m.panelFor(id, w, h, true) // too small for details; show the widget alone
	}
	out := m.panelFor(id, w, mainH, m.zfocus == 0)
	out = append(out, ctl...)
	return append(out, m.renderDetails(details, w, h-mainH-len(ctl))...)
}

const (
	logNaturalWidth = 72
	logMinH         = 8   // a log is what people watch; tables shrink before it does
	maxTableH       = 12  // a stacked table shows its first rows; zoom the widget for more
	minDetailH      = 4   // a detail panel needs a border, a header and a row
	sideBySideAt    = 100 // detail panels sit next to each other from this width
)

// zoomMainHeight is the height of the zoomed widget itself when it has detail
// panels below it: a gauge needs one bar, a sparkline some history.
func (m *Model) zoomMainHeight(id string, h int) int {
	switch m.typeOf(id) {
	case module.Gauge:
		return 3
	case module.Sparkline:
		return min(max(h/3, 6), h)
	}
	return h / 2
}

// statWidth is the panel width a Stat snapshot needs to show its widest line.
func (m *Model) statWidth(id string) int {
	snap, ok := m.src().Widget(id, 0)
	if !ok || snap.Type != module.Stat {
		return 30
	}
	kw, line := 0, 0
	for _, kv := range snap.Stat.Items {
		kw = max(kw, lipgloss.Width(kv.Key))
	}
	for _, kv := range snap.Stat.Items {
		line = max(line, kw+2+lipgloss.Width(kv.Value))
	}
	return min(max(m.sticky.grow("stat:"+id, line+4), 30), 64)
}

// statRows is the panel height a Stat snapshot needs.
func (m *Model) statRows(id string) int {
	snap, ok := m.src().Widget(id, 0)
	if !ok || snap.Type != module.Stat {
		return 3
	}
	return len(snap.Stat.Items) + 2
}

// renderDetails lays the detail panels of a zoomed widget out in w x h cells:
// side by side on wide terminals (key/value panels get just the width they
// need, tables share the rest), stacked otherwise.
func (m *Model) renderDetails(ids []string, w, h int) []string {
	if w >= sideBySideAt {
		widths, ok := m.detailWidths(ids, w)
		if ok {
			segs := make([][]string, h)
			for i, id := range ids {
				for r, line := range m.panelFor(id, widths[i], h, i+1 == m.zfocus) {
					segs[r] = append(segs[r], line)
				}
			}
			out := make([]string, h)
			for r := range out {
				out[r] = strings.Join(segs[r], "")
			}
			return out
		}
	}
	var out []string
	for i, hh := range m.detailHeights(ids, h) {
		out = append(out, m.panelFor(ids[i], w, hh, i+1 == m.zfocus)...)
	}
	return append(out, blank(w, h-len(out))...)
}

// detailHeights splits h between stacked detail panels. Key/value panels and
// tables take the rows their data needs (shrinking, tallest first, if the
// screen is short); logs take what is left. Panels that cannot get minDetailH
// rows are left out, from the bottom.
func (m *Model) detailHeights(ids []string, h int) []int {
	heights := make([]int, len(ids))
	var logs []int
	fixed := 0
	for i, id := range ids {
		snap, _ := m.src().Widget(id, 0)
		switch m.typeOf(id) {
		case module.Stat:
			heights[i] = m.statRows(id)
		case module.Table:
			heights[i] = min(max(len(snap.Table.Rows)+3, minDetailH), maxTableH) // border, header, rows
		default:
			logs = append(logs, i)
			continue
		}
		fixed += heights[i]
	}
	for fixed+len(logs)*logMinH > h { // shrink the tallest panel that can still shrink
		tall := -1
		for i := range ids {
			if slices.Contains(logs, i) || heights[i] <= minDetailH || (tall >= 0 && heights[i] <= heights[tall]) {
				continue
			}
			tall = i
		}
		if tall < 0 {
			break
		}
		heights[tall]--
		fixed--
	}
	if len(logs) > 0 {
		share := (h - fixed) / len(logs)
		for n, i := range logs {
			heights[i] = share
			if n == len(logs)-1 {
				heights[i] = h - fixed - share*(len(logs)-1)
			}
		}
	}
	// keep what fits, in order
	kept, used := 0, 0
	for _, x := range heights {
		if x < minDetailH || used+x > h {
			break
		}
		kept++
		used += x
	}
	heights = heights[:kept]
	if kept > 0 && len(logs) == 0 {
		heights[kept-1] += h - used // the last panel absorbs the remainder
	}
	return heights
}

// tableWidth is the panel width a Table snapshot needs to show every column.
func (m *Model) tableWidth(id string) int {
	snap, ok := m.src().Widget(id, 0)
	if !ok || snap.Type != module.Table || len(snap.Table.Columns) == 0 {
		return 30
	}
	n := len(snap.Table.Columns)
	sum := n - 1
	for _, x := range m.stickyCols(id, snap.Table) {
		sum += x
	}
	return sum + 2
}

// detailWidths gives every panel the width its content needs (key/value
// panels are capped); what is left over goes to the first table. If the
// needs do not fit, tables shrink in proportion. ok is false if a table
// would get too narrow to be useful.
func (m *Model) detailWidths(ids []string, w int) ([]int, bool) {
	const minTable = 28
	widths := make([]int, len(ids))
	first := -1 // gets the leftover: the last log, else the first table
	logAt := -1
	need := 0
	for i, id := range ids {
		switch m.typeOf(id) {
		case module.Stat:
			widths[i] = m.statWidth(id)
		case module.LogStream:
			widths[i] = logNaturalWidth // time, source and a connection or request line
			logAt = i
		default:
			widths[i] = max(m.tableWidth(id), minTable)
			if first < 0 {
				first = i
			}
		}
		need += widths[i]
	}
	if logAt >= 0 {
		first = logAt
	}
	switch {
	case first < 0: // only key/value panels: share the width
		for i := range widths {
			widths[i] = w / len(ids)
		}
	case need <= w:
		widths[first] += w - need
	case len(ids) > 2:
		return nil, false // three or more panels that do not fit side by side are stacked instead
	default:
		// shrink tables, widest first, never below minTable
		over := need - w
		for over > 0 {
			wi := -1
			for i, id := range ids {
				if m.typeOf(id) != module.Stat && widths[i] > minTable && (wi < 0 || widths[i] > widths[wi]) {
					wi = i
				}
			}
			if wi < 0 {
				return nil, false
			}
			widths[wi]--
			over--
		}
	}
	sum := 0
	for _, x := range widths {
		sum += x
	}
	widths[len(widths)-1] += w - sum // rounding goes to the last panel
	return widths, true
}

func (m *Model) headerLine() string {
	parts := []string{"stacktop" + m.breadcrumb()}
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
	crumb := m.breadcrumb()
	left := m.th.Accent.Render("stacktop") + m.th.Text.Render(crumb) + m.th.Muted.Render(strings.TrimPrefix(m.headerLine(), "stacktop"+crumb))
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
	if p := m.prompt; p != nil {
		line := m.th.Accent.Render(string(p.kind)) + " " + m.th.Text.Render(string(p.buf)) + m.th.Muted.Render("▌")
		hint := "enter keep  esc clear  re:regex"
		if p.kind == ':' {
			hint = "enter run  esc cancel  help for commands"
		} else if f := m.filters[p.id]; f.err != nil {
			hint = m.th.Warn.Render("invalid regex") + m.th.Muted.Render("  esc clear")
		} else {
			hint = m.th.Muted.Render(hint)
		}
		gap := m.w - lipgloss.Width(line) - lipgloss.Width(hint) - 2
		if gap < 1 {
			return padRight(clip(" "+line, m.w), m.w)
		}
		return " " + line + strings.Repeat(" ", gap) + hint
	}
	if msg, _ := m.currentNotice(); msg != "" {
		st := m.th.Text
		if m.msgBad {
			st = m.th.Warn
		}
		return padRight(clip(" "+st.Render(msg), m.w), m.w)
	}
	keys := "tab focus  enter zoom  / filter  p pause  ? help  q quit"
	if n := len(m.pages()); n > 1 {
		keys = fmt.Sprintf("tab focus  enter zoom  / filter  p pause  1-%d pages  ? help  q quit", n)
	}
	if m.zoom || len(m.parents) > 0 {
		keys = "esc back  " + keys
	}
	if m.zoom {
		keys = strings.Replace(keys, "tab focus  enter zoom", "tab next panel  enter open »", 1)
	}
	left := m.th.Muted.Render(keys)
	var right string
	if m.paused {
		right = m.th.Warn.Render("PAUSED")
	}
	if ids := m.pageIDs(); m.focus < len(ids) && m.w >= 80 {
		fid := ids[m.focus]
		if p := m.zoomPanels(); m.zoom && m.zfocus < len(p) {
			fid = p[m.zfocus]
		}
		f := m.th.Muted.Render(m.titleOf(fid))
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
		"  tab / shift+tab   focus next / previous panel (inside a zoom: its panels)",
		"  enter / esc       open the focused panel / back one level; » in a title = there is more behind it",
		"  :                 command line: :<module>, :logs, :modules, :preset, :theme, :interval (:help lists them)",
		"  /                 filter the focused panel (text, or re:regex); enter keeps it, esc clears it",
		"  p                 pause / resume updates",
		"  y / Y             copy the log panel (about what is on screen / the whole buffer) to the clipboard (OSC 52)",
		"  m                 mouse on / off: off lets the terminal select text; on = wheel scrolls logs",
		"  wheel, ↑↓ j k     scroll a log back (it stops moving while you read); pgup pgdn; home / end = oldest / follow",
		"  1-9               switch page",
		"  ?                 this help",
		"  q, ctrl+c         quit",
		"",
		m.th.Accent.Render("Modules"),
	}
	listed := false
	for _, name := range m.o.Modules {
		st, ok := m.o.Source.ModuleStatus(name)
		if !ok {
			continue
		}
		listed = true
		msg := st.Message
		if msg == "" {
			msg = st.State.String()
		}
		lines = append(lines, "  "+m.th.StateStyle(st.State).Render("●")+" "+fit(name, 10)+" "+m.th.Muted.Render(msg))
	}
	if !listed {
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

// ---- module controls ----

// controlKey handles a key that belongs to a control of the zoomed widget and
// reports whether it did.
func (m *Model) controlKey(k string) bool {
	ids := m.pageIDs()
	if !m.zoom || len(ids) == 0 || m.o.Controls == nil {
		return false
	}
	id := ids[min(m.focus, len(ids)-1)]
	info, ok := m.o.Registry.Widget(id)
	if !ok {
		return false
	}
	for _, c := range info.Controls {
		idx := slices.Index(core.ControlKeys(c), k)
		if idx < 0 {
			continue
		}
		ev := module.ControlEvent{Widget: id, Control: c.ID}
		st, _ := m.o.Source.Control(id, c.ID) // always the live state, also while paused
		switch c.Kind {
		case module.Select:
			n := len(st.Options)
			if n == 0 {
				return true
			}
			cur := slices.Index(st.Options, st.Value)
			step := 1
			if idx == 0 {
				step = -1
			}
			if cur < 0 {
				cur = 0
				step = 0
			}
			ev.Value = st.Options[(cur+step+n)%n]
		case module.Toggle:
			ev.On = !st.On
		}
		m.o.Controls.Control(ev)
		return true
	}
	return false
}

// controlLines draws one line per control of widget id, w cells wide.
func (m *Model) controlLines(id string, w int) []string {
	info, ok := m.o.Registry.Widget(id)
	if !ok {
		return nil
	}
	var out []string
	for _, c := range info.Controls {
		st, _ := m.o.Source.Control(id, c.ID)
		hint := m.th.Muted.Render(c.Key)
		label := m.th.Muted.Render(c.Label) + "  "
		hw := lipgloss.Width(hint)
		body := ""
		switch c.Kind {
		case module.Select:
			body = m.optionBar(st, max(w-lipgloss.Width(label)-hw-3, 8))
		case module.Toggle:
			if st.On {
				body = m.th.Accent.Render("[x] on")
			} else {
				body = m.th.Muted.Render("[ ] off")
			}
		case module.Action:
			label = ""
			body = m.th.Text.Render(c.Label)
		}
		left := " " + label + body
		gap := w - lipgloss.Width(left) - hw - 1
		if gap < 1 {
			out = append(out, padRight(clip(left, w), w))
			continue
		}
		out = append(out, left+strings.Repeat(" ", gap)+hint+" ")
	}
	return out
}

// optionBar shows the options of a Select in w cells, the current one marked
// with ‹ › and always visible: when they do not all fit, the window around it
// is shown.
func (m *Model) optionBar(st module.ControlState, w int) string {
	if len(st.Options) == 0 {
		return m.th.Muted.Render("waiting for data…")
	}
	cur := max(slices.Index(st.Options, st.Value), 0)
	text := func(i int) string {
		if i == cur {
			return "‹" + st.Options[i] + "›"
		}
		return st.Options[i]
	}
	total := 0
	for i := range st.Options {
		total += lipgloss.Width(text(i)) + 2
	}
	budget := w
	if total-2 > w {
		budget = w - 6 // room for an ellipsis and its gap on each side
	}
	lo, hi := cur, cur
	used := lipgloss.Width(text(cur))
	for grew := true; grew; {
		grew = false
		if lo > 0 && used+2+lipgloss.Width(text(lo-1)) <= budget {
			lo--
			used += 2 + lipgloss.Width(text(lo))
			grew = true
		}
		if hi < len(st.Options)-1 && used+2+lipgloss.Width(text(hi+1)) <= budget {
			hi++
			used += 2 + lipgloss.Width(text(hi))
			grew = true
		}
	}
	var parts []string
	if lo > 0 {
		parts = append(parts, m.th.Muted.Render("…"))
	}
	for i := lo; i <= hi; i++ {
		if i == cur {
			parts = append(parts, m.th.Accent.Render(text(i)))
		} else {
			parts = append(parts, m.th.Text.Render(text(i)))
		}
	}
	if hi < len(st.Options)-1 {
		parts = append(parts, m.th.Muted.Render("…"))
	}
	return strings.Join(parts, "  ")
}

// ---- steady layout ----

// sticky remembers the widest a column or panel has been, so widths only grow
// while a view is on screen instead of following every value that changes
// ("9.9K" -> "10.1K", a longer address). It is reset when the view changes:
// another page, another zoomed widget, entering or leaving zoom.
type sticky struct {
	cols map[string][]int
	size map[string]int
}

func (s *sticky) reset() { s.cols, s.size = nil, nil }

// grow records v under key and returns the largest value seen.
func (s *sticky) grow(key string, v int) int {
	if s.size == nil {
		s.size = map[string]int{}
	}
	s.size[key] = max(s.size[key], v)
	return s.size[key]
}

// stickyCols returns the natural column widths of a table, never narrower than
// before, and remembers them.
func (m *Model) stickyCols(id string, d module.TableData) []int {
	if m.sticky.cols == nil {
		m.sticky.cols = map[string][]int{}
	}
	widths := columnWidths(d, 1<<20, m.sticky.cols[id])
	m.sticky.cols[id] = widths
	return widths
}

// Tick returns the message the refresh timer sends; tools that drive the model
// without a terminal (the documentation screenshots) use it to redraw.
func Tick(t time.Time) tea.Msg { return tickMsg(t) }
