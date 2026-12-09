package core

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// ctlMod is a stub module that is Controllable.
type ctlMod struct {
	stubMod
	events chan module.ControlEvent
	hang   chan struct{}
}

func (c *ctlMod) Control(ev module.ControlEvent) {
	if c.hang != nil {
		<-c.hang
	}
	c.events <- ev
}

func newCtlMod() *ctlMod {
	w := spec("c.net", module.Sparkline)
	w.Controls = []module.ControlSpec{{ID: "iface", Label: "interface", Kind: module.Select, Key: "[ ]"}}
	w.Detail = []string{"c.net.conns"}
	return &ctlMod{
		stubMod: stubMod{name: "c", started: make(chan []string, 4), stopped: make(chan struct{}, 4),
			widgets: []module.WidgetSpec{w, spec("c.net.conns", module.LogStream)}},
		events: make(chan module.ControlEvent, 8),
	}
}

func TestBusControlAndClear(t *testing.T) {
	m := newCtlMod()
	reg := mustReg(t, m)
	bus := NewBus(BusOptions{Registry: reg})
	bus.Start()
	defer bus.Close()
	em := bus.Emitter("c")

	em.Emit("c.net", module.SparklineData{Point: 1})
	opts := []string{"all", "eth0"}
	em.Control("c.net", "iface", module.ControlState{Options: opts, Value: "eth0"})
	opts[0] = "mutated" // the bus must hold its own copy
	bus.Sync()
	st, ok := bus.Control("c.net", "iface")
	if !ok || st.Value != "eth0" || !reflect.DeepEqual(st.Options, []string{"all", "eth0"}) {
		t.Fatalf("control state = %+v %v", st, ok)
	}
	if _, ok := bus.Widget("c.net", 0); !ok {
		t.Fatal("widget should have data")
	}

	v := bus.Version()
	em.Clear("c.net")
	bus.Sync()
	if _, ok := bus.Widget("c.net", 0); ok {
		t.Error("Clear must drop the widget's data")
	}
	if bus.Version() == v {
		t.Error("Clear must trigger a redraw")
	}
	if _, ok := bus.Control("c.net", "iface"); !ok {
		t.Error("Clear must keep control state")
	}

	// a module may only touch its own widgets
	bus.Emitter("other").Control("c.net", "iface", module.ControlState{Value: "evil"})
	bus.Emitter("other").Clear("c.net.conns")
	bus.Sync()
	if st, _ := bus.Control("c.net", "iface"); st.Value != "eth0" {
		t.Errorf("foreign control update accepted: %+v", st)
	}
}

func TestSchedulerRoutesControlEvents(t *testing.T) {
	m := newCtlMod()
	reg := mustReg(t, m)
	bus := NewBus(BusOptions{Registry: reg})
	bus.Start()
	defer bus.Close()
	s := NewScheduler(SchedulerOptions{Registry: reg, Bus: bus, StartTimeout: time.Second, StopTimeout: time.Second})
	defer s.StopAll()

	ev := func(v string) module.ControlEvent {
		return module.ControlEvent{Widget: "c.net", Control: "iface", Value: v}
	}
	s.Control(ev("dropped: module not running"))
	s.SetVisible([]string{"c.net"})
	recv(t, m.started, "start")
	s.Control(ev("eth0"))
	s.Control(ev("eth1"))
	s.Control(module.ControlEvent{Widget: "nope.x"}) // unknown widget: ignored
	if got := recv(t, m.events, "event 1").Value; got != "eth0" {
		t.Errorf("first event = %q", got) // order is preserved
	}
	if got := recv(t, m.events, "event 2").Value; got != "eth1" {
		t.Errorf("second event = %q", got)
	}
	noEvent(t, m.events, "event for a stopped module")
}

func TestSchedulerControlNeverBlocksOnSlowModule(t *testing.T) {
	m := newCtlMod()
	m.hang = make(chan struct{})
	defer close(m.hang)
	reg := mustReg(t, m)
	bus := NewBus(BusOptions{Registry: reg})
	bus.Start()
	defer bus.Close()
	s := NewScheduler(SchedulerOptions{Registry: reg, Bus: bus, StartTimeout: time.Second, StopTimeout: 50 * time.Millisecond})
	defer s.StopAll()
	s.SetVisible([]string{"c.net"})
	recv(t, m.started, "start")

	done := make(chan struct{})
	go func() {
		for range 100 { // far more than the queue holds
			s.Control(module.ControlEvent{Widget: "c.net", Control: "iface", Value: "x"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Control blocked on a module that does not answer")
	}
}

func TestRegistryValidatesViews(t *testing.T) {
	mk := func(edit func(w *module.WidgetSpec)) error {
		m := newCtlMod()
		edit(&m.widgets[0])
		_, err := NewRegistry(m)
		return err
	}
	for name, tc := range map[string]struct {
		edit func(w *module.WidgetSpec)
		want string // substring of the error, "" for valid
	}{
		"valid":          {func(w *module.WidgetSpec) {}, ""},
		"unknown detail": {func(w *module.WidgetSpec) { w.Detail = []string{"c.nothing"} }, "detail"},
		"foreign detail": {func(w *module.WidgetSpec) { w.Detail = []string{"d.x"} }, "detail"},
		"reserved key":   {func(w *module.WidgetSpec) { w.Controls[0].Key = "q ]" }, "reserved"},
		"layout key e":   {func(w *module.WidgetSpec) { w.Controls[0].Key = "e ]" }, "reserved"},
		"select 1 key":   {func(w *module.WidgetSpec) { w.Controls[0].Key = "[" }, "2 key"},
		"toggle 2 keys":  {func(w *module.WidgetSpec) { w.Controls[0].Kind = module.Toggle }, "1 key"},
		"no kind":        {func(w *module.WidgetSpec) { w.Controls[0].Kind = 0 }, "kind"},
		"empty id":       {func(w *module.WidgetSpec) { w.Controls[0].ID = "" }, "control id"},
		"duplicate key": {func(w *module.WidgetSpec) {
			w.Controls = append(w.Controls, module.ControlSpec{ID: "t", Kind: module.Toggle, Key: "]"})
		}, "both"},
		"duplicate id": {func(w *module.WidgetSpec) {
			w.Controls = append(w.Controls, module.ControlSpec{ID: "iface", Kind: module.Toggle, Key: "t"})
		}, "duplicated"},
	} {
		t.Run(name, func(t *testing.T) {
			err := mk(tc.edit)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}
