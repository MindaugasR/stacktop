package core

import (
	"context"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type stubMod struct {
	name    string
	widgets []module.WidgetSpec
	detect  func(ctx context.Context, env module.DetectEnv) module.Detection
	started chan []string
	stopped chan struct{}
	startFn func(ctx context.Context, rt module.Runtime) error
	gotRT   chan module.Runtime
}

func (s *stubMod) Name() string                 { return s.name }
func (s *stubMod) Widgets() []module.WidgetSpec { return s.widgets }
func (s *stubMod) Detect(ctx context.Context, env module.DetectEnv) module.Detection {
	if s.detect != nil {
		return s.detect(ctx, env)
	}
	return module.Detection{Found: true}
}
func (s *stubMod) Start(ctx context.Context, rt module.Runtime) error {
	if s.gotRT != nil {
		s.gotRT <- rt
	}
	if s.started != nil {
		s.started <- rt.Widgets
	}
	if s.startFn != nil {
		return s.startFn(ctx, rt)
	}
	return nil
}
func (s *stubMod) Stop() error {
	if s.stopped != nil {
		s.stopped <- struct{}{}
	}
	return nil
}

func spec(id string, t module.WidgetType) module.WidgetSpec {
	return module.WidgetSpec{ID: id, Title: id, Type: t}
}

func mustReg(t *testing.T, mods ...module.Module) *Registry {
	t.Helper()
	r, err := NewRegistry(mods...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRegistryValidation(t *testing.T) {
	if _, err := NewRegistry(&stubMod{name: "a", widgets: []module.WidgetSpec{spec("b.x", module.Gauge)}}); err == nil {
		t.Error("widget id without module prefix must fail")
	}
	if _, err := NewRegistry(&stubMod{name: "a"}, &stubMod{name: "a"}); err == nil {
		t.Error("duplicate module must fail")
	}
	r := mustReg(t, &stubMod{name: "a", widgets: []module.WidgetSpec{spec("a.x", module.Gauge)}})
	if w, ok := r.Widget("a.x"); !ok || w.Module != "a" {
		t.Errorf("%+v %v", w, ok)
	}
}

func TestRunDetectors(t *testing.T) {
	fast := &stubMod{name: "fast", detect: func(context.Context, module.DetectEnv) module.Detection {
		return module.Detection{Found: true, Version: "1"}
	}}
	slow := &stubMod{name: "slow", detect: func(ctx context.Context, _ module.DetectEnv) module.Detection {
		<-ctx.Done()
		return module.Detection{Found: true}
	}}
	boom := &stubMod{name: "boom", detect: func(context.Context, module.DetectEnv) module.Detection { panic("x") }}
	start := time.Now()
	res := RunDetectors(context.Background(), mustReg(t, fast, slow, boom), services.FakeEnv{}, 100*time.Millisecond)
	if time.Since(start) > 2*time.Second {
		t.Fatal("did not honor timeout")
	}
	if !res[0].Detection.Found || res[0].Detection.Version != "1" {
		t.Errorf("fast: %+v", res[0])
	}
	if !res[1].TimedOut || res[1].Detection.Found {
		t.Errorf("slow: %+v", res[1])
	}
	if res[2].Err == nil {
		t.Errorf("boom: %+v", res[2])
	}
}
