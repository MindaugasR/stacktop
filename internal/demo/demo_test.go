package demo

import (
	"context"
	"sync"
	"testing"
	"time"

	_ "github.com/MindaugasR/stacktop/modules/all"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type sink struct {
	mu  sync.Mutex
	got map[string]module.WidgetData
}

func (s *sink) Emit(id string, d module.WidgetData) {
	s.mu.Lock()
	s.got[id] = d
	s.mu.Unlock()
}
func (s *sink) Status(module.ModuleStatus)                  {}
func (s *sink) Control(string, string, module.ControlState) {}
func (s *sink) Clear(string)                                {}

// Every widget of every module gets data of the type it declares, so no panel
// in the demo stays empty or shows the wrong kind of thing.
func TestEveryWidgetHasDemoData(t *testing.T) {
	for _, m := range Modules(module.Registered()) {
		var ids []string
		types := map[string]module.WidgetType{}
		for _, w := range m.Widgets() {
			if w.Merge { // a map is made by the core from the feeders' reports
				continue
			}
			ids = append(ids, w.ID)
			types[w.ID] = w.Type
		}
		s := &sink{got: map[string]module.WidgetData{}}
		if err := m.Start(context.Background(), module.Runtime{Widgets: ids, Emit: s}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		if err := m.Stop(); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		for _, id := range ids {
			d, ok := s.got[id]
			if !ok {
				t.Errorf("%s: no demo data", id)
				continue
			}
			if d.WidgetType() != types[id] {
				t.Errorf("%s: data of type %v for a %v widget", id, d.WidgetType(), types[id])
			}
		}
		s.mu.Unlock()
	}
}
