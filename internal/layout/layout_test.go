package layout

import (
	"reflect"
	"strings"
	"testing"

	"github.com/MindaugasR/stacktop/internal/config"
	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type fakeReg struct {
	w     map[string]core.WidgetInfo
	order []string
}

func (f fakeReg) Widget(id string) (core.WidgetInfo, bool) { w, ok := f.w[id]; return w, ok }
func (f fakeReg) WidgetIDs() []string                      { return f.order }

func newReg() fakeReg {
	r := fakeReg{w: map[string]core.WidgetInfo{}}
	add := func(mod, id string, defaultIn ...string) {
		r.w[id] = core.WidgetInfo{Module: mod, WidgetSpec: module.WidgetSpec{ID: id, DefaultIn: defaultIn}}
		r.order = append(r.order, id)
	}
	add("system", "system.cpu", "default")
	add("system", "system.memory", "default")
	add("system", "system.processes")
	add("nginx", "nginx.requests", "default")
	return r
}

func cfgOf(fromUser bool, rows ...[]string) config.Config {
	p := config.Page{Name: "p"}
	for _, r := range rows {
		p.Rows = append(p.Rows, config.Row{Widgets: r})
	}
	return config.Config{Preset: "default", Pages: []config.Page{p}, PagesFromUser: fromUser}
}

func only(mods ...string) func(string) bool {
	return func(m string) bool {
		for _, x := range mods {
			if x == m {
				return true
			}
		}
		return false
	}
}

func TestPresetSkipsUndetectedModules(t *testing.T) {
	l := Build(cfgOf(false, []string{"system.cpu", "system.memory:2"}, []string{"nginx.requests"}), newReg(), only("system"))
	if len(l.Pages) != 1 || len(l.Pages[0].Rows) != 1 {
		t.Fatalf("%+v", l.Pages)
	}
	want := []Cell{{"system.cpu", 1}, {"system.memory", 2}}
	if !reflect.DeepEqual(l.Pages[0].Rows[0].Cells, want) {
		t.Errorf("%+v", l.Pages[0].Rows[0].Cells)
	}
	if len(l.Warnings) != 0 {
		t.Errorf("preset must not warn: %v", l.Warnings)
	}
}

func TestUserLayoutKeepsUndetectedAndWarnsUnknown(t *testing.T) {
	l := Build(cfgOf(true, []string{"nginx.requests", "bogus.widget", "bad"}), newReg(), only("system"))
	if !reflect.DeepEqual(l.Pages[0].WidgetIDs(), []string{"nginx.requests"}) {
		t.Errorf("%v", l.Pages[0].WidgetIDs())
	}
	if len(l.Warnings) != 2 || !strings.Contains(l.Warnings[0], "bogus.widget") && !strings.Contains(l.Warnings[1], "bogus.widget") {
		t.Errorf("warnings %v", l.Warnings)
	}
}

func TestEmptyPagesDisappearAndFallback(t *testing.T) {
	l := Build(cfgOf(false, []string{"nginx.requests"}), newReg(), only("system", "nginx"))
	_ = l
	l = Build(cfgOf(false, []string{"nginx.requests"}), newReg(), only("system"))
	if len(l.Pages) != 1 {
		t.Fatalf("fallback expected: %+v", l.Pages)
	}
	if got := l.Pages[0].WidgetIDs(); !reflect.DeepEqual(got, []string{"system.cpu", "system.memory"}) {
		t.Errorf("fallback widgets %v", got)
	}
	if l := Build(config.Config{Preset: "default"}, newReg(), only()); len(l.Pages) != 0 {
		t.Errorf("nothing detected -> no pages, got %+v", l.Pages)
	}
}

func TestZoomViewsResolve(t *testing.T) {
	cfg := cfgOf(true, []string{"system.cpu"})
	cfg.Zoom = map[string]config.ZoomView{
		"nginx.requests": {Pages: []config.Page{{Name: "now", Rows: []config.Row{{Widgets: []string{"nginx.requests", "system.cpu:2", "nope.nothing"}}}}}},
		"system":         {Rows: []config.Row{{Widgets: []string{"system.memory"}}}},
		"ghost.widget":   {Rows: []config.Row{{Widgets: []string{"system.cpu"}}}},
		"empty.row":      {Rows: []config.Row{{Widgets: []string{"nope.nothing"}}}},
	}
	l := Build(cfg, newReg(), func(string) bool { return false }) // nothing detected: the user's views stay
	if got := l.Zoom["nginx.requests"]; len(got) != 1 || len(got[0].Rows[0].Cells) != 2 || got[0].Rows[0].Cells[1].Weight != 2 {
		t.Errorf("%+v", got)
	}
	if got := l.Zoom["system"]; len(got) != 1 || got[0].Name != "system" {
		t.Errorf("a module key, rows only: %+v", got)
	}
	if _, ok := l.Zoom["ghost.widget"]; ok {
		t.Error("a key that names no widget or module is dropped")
	}
	if _, ok := l.Zoom["empty.row"]; ok {
		t.Error("a view with nothing left is dropped")
	}
	warn := strings.Join(l.Warnings, "\n")
	for _, w := range []string{`zoom "ghost.widget": no such widget or module`, `zoom "empty.row"`, `unknown widget "nope.nothing"`} {
		if !strings.Contains(warn, w) {
			t.Errorf("missing warning %q in:\n%s", w, warn)
		}
	}

	// widget beats module
	l.Zoom["system.cpu"] = l.Zoom["nginx.requests"]
	if key, _, ok := l.ZoomFor("system.cpu", "system"); !ok || key != "system.cpu" {
		t.Errorf("the widget's own view wins: %q", key)
	}
	if key, _, ok := l.ZoomFor("system.disk", "system"); !ok || key != "system" {
		t.Errorf("the module's view covers the rest: %q", key)
	}
	if _, _, ok := l.ZoomFor("nginx.status", "nginx"); ok {
		t.Error("no view, no ok")
	}
}
