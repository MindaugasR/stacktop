package ui

import (
	tea "charm.land/bubbletea/v2"
	"strings"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/layout"
)

func (f *fixture) command(line string) tea.Cmd {
	f.press(":")
	f.typeText(line)
	return f.press("enter")
}

func TestCommandModulesAndHelp(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	f.press(":")
	if f.m.prompt == nil || !strings.Contains(f.m.Content(), ": ▌") {
		t.Fatalf("`:` opens the command line:\n%s", f.m.Content())
	}
	f.typeText("modules")
	f.press("enter")
	if c := f.m.Content(); !strings.Contains(c, "Modules") || !strings.Contains(c, "nginx") {
		t.Errorf(":modules lists them:\n%s", c)
	}
	f.press("esc")
	if f.m.info != nil {
		t.Error("esc closes the overlay")
	}
	f.command("help")
	if !strings.Contains(f.m.Content(), ":interval") {
		t.Errorf(":help lists commands:\n%s", f.m.Content())
	}
}

func TestCommandEscCancelsAndQuitQuits(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	f.press(":")
	f.typeText("q")
	f.press("esc")
	if f.m.prompt != nil {
		t.Error("esc cancels without running")
	}
	if cmd := f.command("q"); cmd == nil {
		t.Error(":q quits")
	}
}

func TestCommandThemeAndUnknown(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	f.command("theme light")
	if !strings.Contains(f.m.Content(), "theme light") {
		t.Errorf("notice expected:\n%s", f.m.Content())
	}
	f.command("theme nope")
	if !strings.Contains(f.m.Content(), "unknown theme") {
		t.Error("bad theme is reported")
	}
	f.command("zzz")
	if !strings.Contains(f.m.Content(), "unknown command") {
		t.Error("unknown command is reported")
	}
}

func TestCommandModuleOpensItsWidgets(t *testing.T) {
	f := newFixture(t)
	f.resize(140, 40)
	f.m.o.Actions.ModuleWidgets = func(mod string) []string {
		if mod == "nginx" {
			return []string{"nginx.requests"}
		}
		return nil
	}
	f.command("nginx")
	if len(f.m.parents) != 1 || f.m.key != "nginx" {
		t.Fatalf("module view should be open: key=%q parents=%d", f.m.key, len(f.m.parents))
	}
	f.press("esc")
	if len(f.m.parents) != 0 {
		t.Error("esc returns")
	}
}

func TestCommandIntervalAndPreset(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	var gotName string
	var gotD time.Duration
	f.m.o.Actions.SetInterval = func(n string, d time.Duration) error { gotName, gotD = n, d; return nil }
	f.command("interval mysql 5s")
	if gotName != "mysql" || gotD != 5*time.Second {
		t.Errorf("interval = %q %v", gotName, gotD)
	}
	f.command("interval mysql soon")
	if !strings.Contains(f.m.Content(), "invalid duration") {
		t.Error("bad duration is reported")
	}
	f.m.focus = 1
	f.m.o.Actions.SwitchPreset = func(n string) (layout.Layout, string, error) {
		return layout.Layout{Pages: []layout.Page{{Name: n, Rows: []layout.Row{{Cells: []layout.Cell{{WidgetID: "nginx.requests", Weight: 1}}}}}}}, "", nil
	}
	f.command("preset prod")
	if f.m.page != 0 || f.m.pages()[0].Name != "prod" {
		t.Errorf("layout replaced: %+v", f.m.pages())
	}
}

func TestNoticeExpires(t *testing.T) {
	f := newFixture(t)
	f.resize(120, 30)
	now := time.Now()
	f.m.o.Now = func() time.Time { return now }
	f.command("theme tv")
	if _, ok := f.m.currentNotice(); !ok {
		t.Fatal("notice shown")
	}
	now = now.Add(noticeFor + time.Second)
	if _, ok := f.m.currentNotice(); ok {
		t.Error("notice expires")
	}
}

func TestCommandLogsOpensFilteredStream(t *testing.T) {
	f := newFixture(t)
	f.resize(140, 40)
	f.command("logs Session")
	if f.m.key != "logs.stream" {
		t.Fatalf("the log screen should be open, key=%q", f.m.key)
	}
	if got := f.m.filters["logs.stream"].raw; got != "Session" {
		t.Errorf("filter = %q", got)
	}
	f.press("esc")
	if len(f.m.parents) != 0 {
		t.Error("esc returns")
	}
}
