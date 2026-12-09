package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func tvFixture(t *testing.T) (*fixture, *time.Time) {
	f := newFixture(t)
	f.resize(140, 40)
	now := time.Date(2026, 1, 2, 14, 18, 0, 0, time.UTC)
	f.m.o.Now = func() time.Time { return now }
	f.m.o.TV, f.m.o.Rotate = true, 20*time.Second
	f.m.pageAt = now
	return f, &now
}

func tick(f *fixture, now time.Time) { f.m.Update(tickMsg(now)) }

func TestTVHasNoFooterAndNoFocusMark(t *testing.T) {
	f, _ := tvFixture(t)
	f.m.rebuild()
	c := f.m.Content()
	if strings.Contains(c, "tab focus") || strings.Contains(c, "q quit") {
		t.Errorf("no key hints in TV mode:\n%s", c)
	}
	if got := strings.Count(c, "\n") + 1; got != f.m.h {
		t.Errorf("header plus body fill the screen: %d lines of %d", got, f.m.h)
	}
	f.m.o.TV = false
	f.m.rebuild()
	if !strings.Contains(f.m.Content(), "tab focus") {
		t.Error("the normal screen keeps its footer")
	}
}

func TestTVRotatesPages(t *testing.T) {
	f, now := tvFixture(t)
	*now = now.Add(10 * time.Second)
	tick(f, *now)
	if f.m.page != 0 {
		t.Fatal("too early to rotate")
	}
	*now = now.Add(11 * time.Second)
	tick(f, *now)
	if f.m.page != 1 {
		t.Fatalf("page = %d, want 1 after 21s", f.m.page)
	}
	*now = now.Add(21 * time.Second)
	tick(f, *now)
	if f.m.page != 0 {
		t.Errorf("page = %d, rotation wraps around", f.m.page)
	}
}

func TestTVRotationWaitsForPeopleAndPause(t *testing.T) {
	f, now := tvFixture(t)
	*now = now.Add(15 * time.Second)
	f.m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"}) // any key restarts the clock
	*now = now.Add(15 * time.Second)
	tick(f, *now)
	if f.m.page != 0 {
		t.Error("a key press delays the rotation")
	}
	f.press("p")
	*now = now.Add(time.Minute)
	tick(f, *now)
	if f.m.page != 0 {
		t.Error("paused: no rotation")
	}
	f.press("p")
	f.press("enter") // zoom
	*now = now.Add(time.Minute)
	tick(f, *now)
	if f.m.page != 0 || !f.m.zoom {
		t.Error("zoomed: stay")
	}
}

func TestNoRotationOutsideTVMode(t *testing.T) {
	f, now := tvFixture(t)
	f.m.o.TV = false
	*now = now.Add(time.Hour)
	tick(f, *now)
	if f.m.page != 0 {
		t.Error("only TV mode rotates")
	}
}
