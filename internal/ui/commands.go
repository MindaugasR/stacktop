package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/layout"
)

// Actions are what `:` commands may change outside the UI. Any may be nil; the
// command then says it is unavailable.
type Actions struct {
	Presets       func() []string
	SwitchPreset  func(name string) (layout.Layout, string, error) // new layout and theme
	SetInterval   func(name string, every time.Duration) error
	ModuleWidgets func(module string) []string
}

const noticeFor = 5 * time.Second

// notice shows a short message in the footer for a few seconds.
func (m *Model) notice(msg string, bad bool) {
	m.msg, m.msgBad, m.msgAt = msg, bad, m.o.Now()
}

// currentNotice is the message still worth showing.
func (m *Model) currentNotice() (string, bool) {
	if m.msg == "" || m.o.Now().Sub(m.msgAt) > noticeFor {
		return "", false
	}
	return m.msg, true
}

// runCommand executes one line typed after `:`. It returns true to quit.
func (m *Model) runCommand(line string) bool {
	f := strings.Fields(line)
	if len(f) == 0 {
		return false
	}
	cmd, args := f[0], f[1:]
	a := m.o.Actions
	switch cmd {
	case "q", "quit":
		return true
	case "help", "h":
		m.info = m.commandHelp()
	case "modules":
		m.info = m.moduleList()
	case "theme":
		if len(args) != 1 {
			m.notice("usage: :theme dark|light|tv|plain", true)
			break
		}
		switch args[0] {
		case "dark", "light", "tv", "plain":
			m.th = NewTheme(args[0])
			m.notice("theme "+args[0], false)
		default:
			m.notice("unknown theme "+args[0]+" (dark, light, tv, plain)", true)
		}
	case "preset":
		m.cmdPreset(args)
	case "logs":
		m.cmdLogs(strings.Join(args, " "))
	case "interval":
		if len(args) != 2 || a.SetInterval == nil {
			m.notice("usage: :interval <module|cpu|memory|disk|network|processes> <duration, e.g. 5s>", true)
			break
		}
		d, err := time.ParseDuration(args[1])
		if err == nil {
			err = a.SetInterval(args[0], d)
		}
		if err != nil {
			m.notice(err.Error(), true)
		} else {
			m.notice(fmt.Sprintf("%s now every %s (this session only)", args[0], d), false)
		}
	default:
		m.cmdModule(cmd)
	}
	return false
}

func (m *Model) cmdPreset(args []string) {
	a := m.o.Actions
	if a.SwitchPreset == nil {
		m.notice("presets unavailable", true)
		return
	}
	if len(args) == 0 {
		var names []string
		if a.Presets != nil {
			names = a.Presets()
		}
		m.notice("usage: :preset <"+strings.Join(names, "|")+">", true)
		return
	}
	lay, theme, err := a.SwitchPreset(args[0])
	if err != nil {
		m.notice(err.Error(), true)
		return
	}
	m.o.Layout = lay
	m.o.Warnings = lay.Warnings
	if theme != "" {
		m.th = NewTheme(theme)
	}
	m.sub, m.key, m.parents = nil, "", nil
	m.page, m.focus, m.zoom, m.zfocus, m.zframe = 0, 0, false, 0, false
	m.filters = nil
	m.sticky.reset()
	if m.paused {
		m.freeze()
	}
	m.requestVisible()
	m.notice("preset "+args[0], false)
}

// cmdLogs opens the merged log screen, narrowed to the lines whose source or
// text contains what was typed (`:logs nginx`, `:logs re:error|fatal`).
func (m *Model) cmdLogs(what string) {
	const id = "logs.stream"
	if m.o.Registry == nil {
		m.notice("logs unavailable", true)
		return
	}
	if _, ok := m.o.Registry.Widget(id); !ok {
		m.notice("no log widget is available", true)
		return
	}
	m.openZoomOf(id)
	m.setFilter(id, what)
	if m.paused {
		m.freeze()
	}
	m.sticky.reset()
	m.requestVisible()
}

// cmdModule opens everything one module offers: its zoom view when the layout
// defines one, else all its widgets, a few to a screen.
func (m *Model) cmdModule(name string) {
	if m.o.Registry == nil || m.o.Actions.ModuleWidgets == nil {
		m.notice("unknown command :"+name+" (try :help)", true)
		return
	}
	if pages, ok := m.o.Layout.Zoom[name]; ok {
		m.openView(name, pages)
	} else {
		ids := m.o.Actions.ModuleWidgets(name)
		if len(ids) == 0 {
			m.notice("unknown command or module :"+name+" (try :help)", true)
			return
		}
		m.openView(name, modulePages(name, ids))
	}
	if m.paused {
		m.freeze()
	}
	m.sticky.reset()
	m.requestVisible()
}

// modulePages lays widget ids out two to a row, three rows to a screen.
func modulePages(name string, ids []string) []layout.Page {
	var pages []layout.Page
	const perRow, perPage = 2, 6
	for i := 0; i < len(ids); i += perPage {
		p := layout.Page{Name: name}
		for j := i; j < min(i+perPage, len(ids)); j += perRow {
			var row layout.Row
			for _, id := range ids[j:min(j+perRow, min(i+perPage, len(ids)))] {
				row.Cells = append(row.Cells, layout.Cell{WidgetID: id, Weight: 1})
			}
			p.Rows = append(p.Rows, row)
		}
		pages = append(pages, p)
	}
	if len(pages) > 1 {
		for i := range pages {
			pages[i].Name = fmt.Sprintf("%s %d/%d", name, i+1, len(pages))
		}
	}
	return pages
}

func (m *Model) commandHelp() []string {
	var presets string
	if m.o.Actions.Presets != nil {
		presets = " (" + strings.Join(m.o.Actions.Presets(), ", ") + ")"
	}
	return []string{
		m.th.Accent.Render("Commands") + m.th.Muted.Render("   : opens the command line, esc closes this"),
		"  :<module>                   open all widgets of a module (:mysql, :docker, …)",
		"  :modules                    list modules and their state",
		"  :preset <name>              switch layout" + presets,
		"  :logs [text|re:regex]       the merged logs, narrowed to a source or text (:logs nginx)",
		"  :theme dark|light|tv|plain  switch colours",
		"  :interval <what> <dur>      collect more or less often until you quit, e.g. :interval mysql 5s",
		"                              what = a module, or cpu / memory / disk / network / processes",
		"  :help                       this list",
		"  :q                          quit",
	}
}

func (m *Model) moduleList() []string {
	lines := []string{m.th.Accent.Render("Modules") + m.th.Muted.Render("   esc closes this")}
	names := append([]string(nil), m.o.Modules...)

	for _, name := range names {
		st, ok := m.o.Source.ModuleStatus(name)
		if !ok {
			lines = append(lines, "  "+m.th.Muted.Render("○ "+fit(name, 10)+" not started"))
			continue
		}
		msg := st.Message
		if msg == "" {
			msg = st.State.String()
		}
		lines = append(lines, "  "+m.th.StateStyle(st.State).Render("●")+" "+fit(name, 10)+" "+m.th.Muted.Render(st.State.String()+"  "+msg))
	}
	return lines
}
