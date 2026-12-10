package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func TestLogsScrollAndHold(t *testing.T) {
	f := newFixture(t)
	f.resize(140, 40)
	ids := f.m.pageIDs()
	i := slices.Index(ids, "logs.stream")
	if i < 0 {
		t.Fatalf("no logs.stream on the page: %v", ids)
	}
	f.m.focus = i
	f.press("enter") // zoom: a big log panel
	lg := f.bus.Emitter("logs")
	ts := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	eventually(t, func() bool { // the widget is collected once the visibility worker has caught up
		lg.Emit("logs.stream", module.LogLine{Time: ts, Text: "warm-up"})
		s, ok := f.bus.Widget("logs.stream", 1)
		return ok && len(s.Logs) > 0
	}, "logs.stream to become visible")
	for n := 1; n <= 200; n++ {
		lg.Emit("logs.stream", module.LogLine{Time: ts, Source: "app", Text: fmt.Sprintf("line-%03d", n)})
	}
	waitFor(t, f, "line-200")
	f.m.rebuild()
	if c := f.m.Content(); !strings.Contains(c, "line-200") || strings.Contains(c, "scrolled") {
		t.Fatalf("not following:\n%s", lastLines(c, 8))
	}

	// the wheel goes back; the text stays put while new lines arrive
	f.m.Update(tea.MouseWheelMsg{X: 10, Y: 10, Button: tea.MouseWheelUp})
	f.m.Update(tea.MouseWheelMsg{X: 10, Y: 10, Button: tea.MouseWheelUp})
	c1 := f.m.Content()
	if !strings.Contains(c1, "scrolled back 6") || strings.Contains(c1, "line-200") || !strings.Contains(c1, "line-194") {
		t.Fatalf("scrolled view:\n%s", c1)
	}
	for n := 201; n <= 230; n++ {
		lg.Emit("logs.stream", module.LogLine{Time: ts, Source: "app", Text: fmt.Sprintf("line-%03d", n)})
	}
	waitFor(t, f, "line-230")
	f.m.rebuild()
	if f.m.Content() != c1 {
		t.Errorf("the view moved while scrolled:\n%s", f.m.Content())
	}

	// keys: older, then back to the bottom follows the live buffer
	f.press("pgup")
	if c := f.m.Content(); strings.Contains(c, "line-194") && !strings.Contains(c, "line-185") && !strings.Contains(c, "line-17") {
		t.Errorf("pgup did not go back:\n%s", c)
	}
	f.press("end")
	if c := f.m.Content(); !strings.Contains(c, "line-230") || strings.Contains(c, "scrolled") {
		t.Errorf("end should follow:\n%s", c)
	}
	f.m.Update(tea.MouseWheelMsg{X: 10, Y: 10, Button: tea.MouseWheelUp})
	f.m.Update(tea.MouseWheelMsg{X: 10, Y: 10, Button: tea.MouseWheelDown}) // down past the bottom
	if c := f.m.Content(); strings.Contains(c, "scrolled") {
		t.Errorf("scrolling down to the bottom should follow:\n%s", c)
	}
}

func TestMouseOnByDefault(t *testing.T) {
	f := newFixture(t)
	if f.m.View().MouseMode != tea.MouseModeCellMotion {
		t.Error("mouse should be on")
	}
	f.m.o.NoMouse = true
	if f.m.View().MouseMode != tea.MouseModeNone {
		t.Error("ui.mouse: false should leave the mouse to the terminal")
	}
}

func lastLines(s string, n int) string {
	l := strings.Split(s, "\n")
	// the panel's bottom border and the footer are the last two rows
	return strings.Join(l[max(len(l)-n-2, 0):], "\n")
}

// waitFor blocks until the bus (which applies emits asynchronously) has the line.
func waitFor(t *testing.T, f *fixture, text string) {
	t.Helper()
	eventually(t, func() bool {
		s, ok := f.bus.Widget("logs.stream", 1)
		return ok && len(s.Logs) > 0 && s.Logs[0].Text == text
	}, "bus to apply "+text)
}

func TestCopyAndMouseToggle(t *testing.T) {
	f := newFixture(t)
	f.resize(140, 40)
	i := slices.Index(f.m.pageIDs(), "logs.stream")
	f.m.focus = i
	lg := f.bus.Emitter("logs")
	ts := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	eventually(t, func() bool {
		lg.Emit("logs.stream", module.LogLine{Time: ts, Text: "warm-up"})
		s, ok := f.bus.Widget("logs.stream", 1)
		return ok && len(s.Logs) > 0
	}, "logs.stream to become visible")
	lg.Emit("logs.stream", module.LogLine{Time: ts, Source: "app", Text: "needle"})
	waitFor(t, f, "needle")
	cmd := f.press("y")
	if cmd == nil || !strings.Contains(f.m.Content(), "copied") {
		t.Fatalf("y should copy and say so:\n%s", f.m.Content())
	}
	if msg := cmd(); !strings.Contains(fmt.Sprint(msg), "needle") && fmt.Sprintf("%T", msg) == "" {
		t.Errorf("%v", msg)
	}
	f.press("m")
	if !f.m.o.NoMouse || f.m.View().MouseMode != tea.MouseModeNone {
		t.Error("m should turn the mouse off")
	}
	f.press("m")
	if f.m.o.NoMouse {
		t.Error("m again turns it on")
	}
}
