package core

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for %s", what)
		panic("unreachable")
	}
}

func noEvent[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("unexpected %s", what)
	case <-time.After(50 * time.Millisecond):
	}
}

type schedFixture struct {
	s   *Scheduler
	bus *Bus
	a   *stubMod
	b   *stubMod
}

func newSched(t *testing.T) *schedFixture {
	a := &stubMod{name: "a", started: make(chan []string, 8), stopped: make(chan struct{}, 8),
		widgets: []module.WidgetSpec{spec("a.x", module.Gauge), spec("a.y", module.Gauge)}}
	b := &stubMod{name: "b", started: make(chan []string, 8), stopped: make(chan struct{}, 8),
		widgets: []module.WidgetSpec{spec("b.x", module.Gauge)}}
	reg := mustReg(t, a, b)
	bus := NewBus(BusOptions{Registry: reg})
	bus.Start()
	t.Cleanup(bus.Close)
	s := NewScheduler(SchedulerOptions{Registry: reg, Bus: bus, Services: services.New(services.Options{}),
		StartTimeout: 200 * time.Millisecond, StopTimeout: 200 * time.Millisecond})
	t.Cleanup(s.StopAll)
	return &schedFixture{s, bus, a, b}
}

func TestSchedulerStartsStopsByVisibility(t *testing.T) {
	f := newSched(t)

	f.s.SetVisible([]string{"a.y", "a.x", "b.x", "unknown.z"})
	if got := recv(t, f.a.started, "a start"); !reflect.DeepEqual(got, []string{"a.x", "a.y"}) {
		t.Errorf("a widgets = %v", got)
	}
	recv(t, f.b.started, "b start")
	if !reflect.DeepEqual(f.s.Running(), []string{"a", "b"}) {
		t.Errorf("running = %v", f.s.Running())
	}

	// Same set again: no restart.
	f.s.SetVisible([]string{"a.x", "a.y", "b.x"})
	noEvent(t, f.a.started, "restart of a")
	noEvent(t, f.a.stopped, "stop of a")

	// b disappears, a loses a widget -> b stops, a restarts with the new set.
	f.s.SetVisible([]string{"a.x"})
	recv(t, f.b.stopped, "b stop")
	recv(t, f.a.stopped, "a stop (restart)")
	if got := recv(t, f.a.started, "a restart"); !reflect.DeepEqual(got, []string{"a.x"}) {
		t.Errorf("a widgets after restart = %v", got)
	}
	if !reflect.DeepEqual(f.s.Running(), []string{"a"}) {
		t.Errorf("running = %v", f.s.Running())
	}

	f.s.SetVisible(nil)
	recv(t, f.a.stopped, "a stop")
	if len(f.s.Running()) != 0 {
		t.Errorf("running = %v", f.s.Running())
	}
}

func TestSchedulerStartFailureMarksDown(t *testing.T) {
	f := newSched(t)
	f.a.startFn = func(context.Context, module.Runtime) error { return errors.New("permission denied") }
	f.s.SetVisible([]string{"a.x"})
	recv(t, f.a.started, "a start")
	if st, _ := f.bus.ModuleStatus("a"); st.State != module.Down || st.Message != "permission denied" {
		t.Errorf("status %+v", st)
	}
	if len(f.s.Running()) != 0 {
		t.Error("failed module must not count as running")
	}
}

func TestSchedulerStartTimeoutDoesNotHang(t *testing.T) {
	f := newSched(t)
	block := make(chan struct{})
	defer close(block)
	f.a.startFn = func(context.Context, module.Runtime) error { <-block; return nil }
	done := make(chan struct{})
	go func() { f.s.SetVisible([]string{"a.x"}); close(done) }()
	recv(t, done, "SetVisible to return despite hung Start")
	if st, _ := f.bus.ModuleStatus("a"); st.State != module.Down {
		t.Errorf("status %+v", st)
	}
}

func TestSchedulerRuntimeAndContextCancel(t *testing.T) {
	f := newSched(t)
	f.a.gotRT = make(chan module.Runtime, 1)
	var ctxSeen context.Context
	f.a.startFn = func(ctx context.Context, _ module.Runtime) error { ctxSeen = ctx; return nil }
	f.s.cfgOverride(map[string]module.Config{"a": {"path": "auto", "mode": "fast"}})
	f.s.ApplyDetections([]DetectResult{{Module: "a", Detection: module.Detection{Found: true, Details: map[string]string{"path": "/var/log/x"}}}})
	f.s.SetVisible([]string{"a.x"})
	rt := recv(t, f.a.gotRT, "runtime")
	if rt.Config.String("path", "") != "/var/log/x" || rt.Config.String("mode", "") != "fast" {
		t.Errorf("config %v", rt.Config)
	}
	if rt.Emit == nil || rt.Services == nil || rt.Log == nil {
		t.Error("runtime incomplete")
	}
	f.s.StopAll()
	if ctxSeen.Err() == nil {
		t.Error("module ctx not cancelled on StopAll")
	}
	f.s.SetVisible([]string{"b.x"}) // refused after StopAll
	noEvent(t, f.b.started, "start after StopAll")
}

func TestApplyDetectionsStatuses(t *testing.T) {
	f := newSched(t)
	f.s.ApplyDetections([]DetectResult{
		{Module: "a", Detection: module.Detection{Found: true}},
		{Module: "b", Detection: module.Detection{Found: true, Hint: "add $request_time"}},
		{Module: "c", TimedOut: true},
		{Module: "d"},
	})
	if st, _ := f.bus.ModuleStatus("a"); st.State != module.OK {
		t.Errorf("a %+v", st)
	}
	if st, _ := f.bus.ModuleStatus("b"); st.State != module.Warn || st.Message != "add $request_time" {
		t.Errorf("b %+v", st)
	}
	if st, _ := f.bus.ModuleStatus("c"); st.State != module.Warn {
		t.Errorf("c %+v", st)
	}
	if _, ok := f.bus.ModuleStatus("d"); ok {
		t.Error("undetected module must have no status")
	}
}

func TestMergeConfig(t *testing.T) {
	got := MergeConfig(module.Config{"access_log": "auto", "ignore": []any{"/h"}, "x": "auto"},
		map[string]string{"access_log": "/var/log/nginx/access.log"})
	if got["access_log"] != "/var/log/nginx/access.log" {
		t.Errorf("auto must keep detected value: %v", got)
	}
	if got["x"] != "auto" {
		t.Errorf("auto without detection stays literal: %v", got)
	}
	if got["ignore"] == nil {
		t.Error("user key lost")
	}
	if got := MergeConfig(module.Config{"access_log": "/custom"}, map[string]string{"access_log": "/d"}); got["access_log"] != "/custom" {
		t.Errorf("user must win: %v", got)
	}
}

// cfgOverride replaces the config lookup (tests).
func (s *Scheduler) cfgOverride(m map[string]module.Config) {
	s.o.ModuleConfig = func(n string) module.Config { return m[n] }
}

func TestRuntimeConfigCarriesOtherModulesDetails(t *testing.T) {
	f := newSched(t)
	f.a.gotRT = make(chan module.Runtime, 1)
	f.s.ApplyDetections([]DetectResult{
		{Module: "a", Detection: module.Detection{Found: true}},
		{Module: "b", Detection: module.Detection{Found: true, Details: map[string]string{"error_log": "/var/log/b/error.log"}}},
		{Module: "c", Detection: module.Detection{Found: false, Details: map[string]string{"x": "y"}}},
	})
	f.s.SetVisible([]string{"a.x"})
	rt := recv(t, f.a.gotRT, "runtime")
	det := rt.Config.Sub("detected")
	if det.Sub("b").String("error_log", "") != "/var/log/b/error.log" {
		t.Errorf("detected = %v", rt.Config["detected"])
	}
	if det.Sub("c") != nil {
		t.Error("undetected modules must not be exposed")
	}
}

func TestSetIntervalOverridesAndRestarts(t *testing.T) {
	f := newSched(t)
	f.a.gotRT = make(chan module.Runtime, 4)
	f.s.cfgOverride(map[string]module.Config{"a": {"interval": "1s", "other": "x"}})
	f.s.SetVisible([]string{"a.x"})
	if rt := recv(t, f.a.gotRT, "first run"); rt.Config.String("interval", "") != "1s" {
		t.Errorf("config = %v", rt.Config)
	}
	if err := f.s.SetInterval("a", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	rt := recv(t, f.a.gotRT, "restart")
	if rt.Config.String("interval", "") != "5s" || rt.Config.String("other", "") != "x" {
		t.Errorf("override must win, rest stays: %v", rt.Config)
	}
	if err := f.s.SetInterval("a", time.Millisecond); err == nil {
		t.Error("too small an interval is refused")
	}
	if err := f.s.SetInterval("nope", time.Second); err == nil {
		t.Error("unknown name is refused")
	}
}
