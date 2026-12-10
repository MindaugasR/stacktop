package ui

import (
	"slices"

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
