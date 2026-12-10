package ui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/MindaugasR/stacktop/pkg/module"
)

const wheelStep = 3

// scrollLogs moves a log panel by n entries (positive = towards older). The
// first move takes a copy of the buffer, so new lines stop pushing the text
// around while someone reads it; scrolling back to the bottom follows again.
func (m *Model) scrollLogs(id string, n int) {
	if m.typeOf(id) != module.LogStream || n == 0 {
		return
	}
	if m.held == nil {
		m.held, m.off = map[string][]module.LogLine{}, map[string]int{}
	}
	if _, ok := m.held[id]; !ok {
		if n < 0 {
			return // already following
		}
		snap, ok := m.src().Widget(id, 0)
		if !ok || len(snap.Logs) == 0 {
			return
		}
		m.held[id] = slices.Clone(snap.Logs)
	}
	off := min(m.off[id]+n, max(len(m.held[id])-1, 0))
	if off <= 0 {
		m.follow(id)
		return
	}
	m.off[id] = off
}

// follow drops the held copy: the panel shows the newest lines again.
func (m *Model) follow(id string) {
	delete(m.held, id)
	delete(m.off, id)
}

// scrollKey handles the keys that scroll the focused log panel and reports
// whether it did.
func (m *Model) scrollKey(s string) bool {
	id := m.focusedID()
	if id == "" || m.typeOf(id) != module.LogStream {
		return false
	}
	page := max(m.h/2, 5)
	switch s {
	case "up", "k":
		m.scrollLogs(id, 1)
	case "down", "j":
		m.scrollLogs(id, -1)
	case "pgup", "ctrl+u":
		m.scrollLogs(id, page)
	case "pgdown", "ctrl+d":
		m.scrollLogs(id, -page)
	case "home", "g":
		m.scrollLogs(id, 1<<20)
	case "end", "G":
		m.follow(id)
	default:
		return false
	}
	return true
}

// onWheel scrolls the log panel under the pointer (the focused panel while a
// zoom is open).
func (m *Model) onWheel(ev tea.MouseWheelMsg) {
	id := ""
	if m.zoom {
		id = m.focusedID()
	} else if len(m.pages()) > 0 && m.page < len(m.pages()) {
		bodyH := max(m.h-2, 1)
		if m.o.TV {
			bodyH = max(m.h-1, 1)
		}
		cells, _ := computeGrid(m.pages()[m.page], m.typeOf, m.w, bodyH)
		for _, c := range cells {
			if ev.X >= c.X && ev.X < c.X+c.W && ev.Y-1 >= c.Y && ev.Y-1 < c.Y+c.H { // row 0 is the header
				id = c.ID
				break
			}
		}
	}
	switch ev.Button {
	case tea.MouseWheelUp:
		m.scrollLogs(id, wheelStep)
	case tea.MouseWheelDown:
		m.scrollLogs(id, -wheelStep)
	}
}

// copyKey handles y (the entries around the bottom of the focused log panel)
// and Y (its whole buffer): they go to the clipboard through the terminal
// (OSC 52), as plain text with no borders.
func (m *Model) copyKey(s string) (tea.Cmd, bool) {
	if s != "y" && s != "Y" {
		return nil, false
	}
	id := m.focusedID()
	if id == "" || m.typeOf(id) != module.LogStream {
		return nil, false
	}
	f := m.filters[id]
	snap, ok := m.src().Widget(id, 0)
	if held, reading := m.held[id]; ok && reading {
		snap.Logs = held
	}
	if ok {
		snap = f.apply(snap)
	}
	logs := snap.Logs
	if m.held != nil {
		if off := m.off[id]; off > 0 && off < len(logs) {
			logs = logs[:len(logs)-off]
		}
	}
	if s == "y" && len(logs) > m.h {
		logs = logs[len(logs)-max(m.h-4, 1):]
	}
	if len(logs) == 0 {
		m.notice("nothing to copy", true)
		return nil, true
	}
	var b strings.Builder
	for _, l := range logs {
		b.WriteString(l.Time.Local().Format("2006-01-02 15:04:05"))
		if l.Source != "" {
			b.WriteString(" " + l.Source)
		}
		b.WriteString(" " + l.Text + "\n")
	}
	m.notice(fmt.Sprintf("copied %d lines (the terminal must allow OSC 52; or press m and select with the mouse)", len(logs)), false)
	return tea.SetClipboard(b.String()), true
}
