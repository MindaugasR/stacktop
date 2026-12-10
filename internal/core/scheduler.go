package core

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// SchedulerOptions configure NewScheduler.
type SchedulerOptions struct {
	Registry *Registry
	Bus      *Bus
	Services module.Services
	// ModuleConfig returns the user's YAML section for a module (may be nil).
	ModuleConfig func(name string) module.Config
	Log          module.Logger

	StartTimeout time.Duration // default 2s
	StopTimeout  time.Duration // default 1s (SPEC §5.2)
}

// Scheduler starts a module while at least one of its widgets is visible and
// stops it when the last one disappears (SPEC §3 rule 3, §5.2). Collection
// intervals are owned by the modules (read from their config); the scheduler
// only controls their lifetime.
type Scheduler struct {
	o SchedulerOptions

	mu         sync.Mutex
	root       context.Context
	cancelRoot context.CancelFunc
	detections map[string]module.Detection
	running    map[string]*instance
	overrides  map[string]map[string]any // set while running (`:interval`): module -> config key -> value
}

type instance struct {
	mod     module.Module
	cancel  context.CancelFunc
	widgets []string
	ctl     chan module.ControlEvent // nil unless the module is Controllable
}

const controlQueue = 16

// NewScheduler creates a scheduler. Modules run under a context that is
// cancelled by StopAll.
func NewScheduler(o SchedulerOptions) *Scheduler {
	if o.Log == nil {
		o.Log = module.NopLogger{}
	}
	if o.StartTimeout <= 0 {
		o.StartTimeout = 2 * time.Second
	}
	if o.StopTimeout <= 0 {
		o.StopTimeout = time.Second
	}
	root, cancel := context.WithCancel(context.Background())
	return &Scheduler{
		o: o, root: root, cancelRoot: cancel,
		detections: map[string]module.Detection{},
		running:    map[string]*instance{},
		overrides:  map[string]map[string]any{},
	}
}

// ApplyDetections records detection results and publishes the initial header
// status for every detected module.
func (s *Scheduler) ApplyDetections(results []DetectResult) {
	s.mu.Lock()
	for _, r := range results {
		s.detections[r.Module] = r.Detection
	}
	s.mu.Unlock()
	for _, r := range results {
		switch {
		case r.Err != nil:
			s.o.Bus.SetStatus(r.Module, module.ModuleStatus{State: module.Warn, Message: "detection failed"})
		case r.TimedOut:
			s.o.Bus.SetStatus(r.Module, module.ModuleStatus{State: module.Warn, Message: "detection timed out"})
		case r.Detection.Found && r.Detection.Hint != "":
			s.o.Bus.SetStatus(r.Module, module.ModuleStatus{State: module.Warn, Message: r.Detection.Hint})
		case r.Detection.Found:
			s.o.Bus.SetStatus(r.Module, module.ModuleStatus{State: module.OK, Message: "detected"})
		}
	}
}

// Detection returns the stored detection of a module.
func (s *Scheduler) Detection(name string) (module.Detection, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.detections[name]
	return d, ok
}

// SetVisible declares which widgets are on screen now and reconciles running
// modules: start those that gained widgets, restart those whose widget set
// changed, stop those with none left. Unknown widget ids are ignored. It may
// block for up to the start/stop timeouts per module; call it off the UI
// goroutine.
func (s *Scheduler) SetVisible(widgetIDs []string) {
	want := map[string][]string{}
	for _, id := range widgetIDs {
		if info, ok := s.o.Registry.Widget(id); ok && !slices.Contains(want[info.Module], id) {
			want[info.Module] = append(want[info.Module], id)
		}
	}
	for _, ids := range want {
		slices.Sort(ids)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root.Err() != nil {
		return
	}
	s.addFeeders(want)
	for name, inst := range s.running { // stop first so restarts see a clean slate
		if w := want[name]; len(w) == 0 || !slices.Equal(w, inst.widgets) {
			s.stopLocked(name, inst)
		}
	}
	for _, m := range s.o.Registry.Modules() { // registry order keeps starts deterministic
		name := m.Name()
		if _, up := s.running[name]; up || len(want[name]) == 0 {
			continue
		}
		s.startLocked(m, want[name])
	}
}

// addFeeders makes the modules that feed a traffic map run while the map is on
// screen: those detected on this machine or configured by the user. A module
// that is neither is not started just to be asked about traffic it cannot see.
func (s *Scheduler) addFeeders(want map[string][]string) {
	merging := false
	for _, ids := range want {
		for _, id := range ids {
			if info, ok := s.o.Registry.Widget(id); ok && info.Merge {
				merging = true
			}
		}
	}
	if !merging {
		return
	}
	for _, id := range s.o.Registry.Feeders() {
		info, _ := s.o.Registry.Widget(id)
		configured := s.o.ModuleConfig != nil && len(s.o.ModuleConfig(info.Module)) > 0
		if !s.detections[info.Module].Found && !configured {
			continue
		}
		if !slices.Contains(want[info.Module], id) {
			want[info.Module] = append(want[info.Module], id)
			slices.Sort(want[info.Module])
		}
	}
}

func (s *Scheduler) startLocked(m module.Module, widgets []string) {
	name := m.Name()
	ctx, cancel := context.WithCancel(s.root)
	rt := module.Runtime{
		Config:   s.mergedConfig(name),
		Widgets:  slices.Clone(widgets),
		Emit:     s.o.Bus.Emitter(name),
		Services: s.o.Services,
		Log:      prefixLogger{name, s.o.Log},
	}
	err := callWithTimeout(s.o.StartTimeout, func() error { return m.Start(ctx, rt) })
	if err != nil {
		cancel()
		s.o.Log.Debugf("scheduler: start %s: %v", name, err)
		s.o.Bus.SetStatus(name, module.ModuleStatus{State: module.Down, Message: err.Error()})
		return
	}
	inst := &instance{mod: m, cancel: cancel, widgets: widgets}
	if c, ok := m.(module.Controllable); ok {
		inst.ctl = make(chan module.ControlEvent, controlQueue)
		go s.controlLoop(ctx, name, c, inst.ctl)
	}
	s.running[name] = inst
}

// controlLoop delivers control events to the module one at a time, so a slow
// module delays only its own controls and never the UI.
func (s *Scheduler) controlLoop(ctx context.Context, name string, c module.Controllable, ch <-chan module.ControlEvent) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-ch:
			if err := callWithTimeout(s.o.StopTimeout, func() error { c.Control(ev); return nil }); err != nil {
				s.o.Log.Debugf("scheduler: control %s/%s: %v", name, ev.Control, err)
			}
		}
	}
}

// Control forwards a user's control operation to the module that owns the
// widget. It never blocks: if the module is not running, is not Controllable
// or is too slow, the event is dropped.
func (s *Scheduler) Control(ev module.ControlEvent) {
	info, ok := s.o.Registry.Widget(ev.Widget)
	if !ok {
		return
	}
	s.mu.Lock()
	inst := s.running[info.Module]
	s.mu.Unlock()
	if inst == nil || inst.ctl == nil {
		return
	}
	select {
	case inst.ctl <- ev:
	default:
		s.o.Log.Debugf("scheduler: control queue of %s is full", info.Module)
	}
}

func (s *Scheduler) stopLocked(name string, inst *instance) {
	delete(s.running, name)
	s.stopInstance(name, inst)
}

// stopInstance cancels the module's context and calls Stop with a timeout. It
// does not touch s.running, so it is safe to call from goroutines.
func (s *Scheduler) stopInstance(name string, inst *instance) {
	inst.cancel()
	if err := callWithTimeout(s.o.StopTimeout, inst.mod.Stop); err != nil {
		s.o.Log.Debugf("scheduler: stop %s: %v", name, err)
	}
}

// Running lists the names of running modules, sorted.
func (s *Scheduler) Running() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.running))
	for n := range s.running {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// StopAll stops every running module (each within the stop timeout, in
// parallel so the total stays near one second) and refuses further starts.
func (s *Scheduler) StopAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelRoot()
	var wg sync.WaitGroup
	for name, inst := range s.running {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.stopInstance(name, inst)
		}()
	}
	wg.Wait()
	clear(s.running)
}

// systemIntervals are the per-widget collection intervals of the system module.
var systemIntervals = []string{"cpu", "memory", "disk", "network", "processes"}

// SetInterval changes how often a module collects, for this session. The name
// is a module (its `interval`) or one of the system module's widgets (cpu,
// memory, disk, network, processes). A running module is restarted with the
// new value; a stopped one picks it up when it starts.
func (s *Scheduler) SetInterval(name string, every time.Duration) error {
	if every < 250*time.Millisecond || every > time.Hour {
		return fmt.Errorf("interval %s: want between 250ms and 1h", every)
	}
	mod, key, nested := name, "interval", false
	if _, ok := s.o.Registry.Module(name); !ok {
		if !slices.Contains(systemIntervals, name) {
			return fmt.Errorf("%q is neither a module nor one of %v", name, systemIntervals)
		}
		mod, key, nested = "system", name, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root.Err() != nil {
		return fmt.Errorf("stopping")
	}
	o := s.overrides[mod]
	if o == nil {
		o = map[string]any{}
		s.overrides[mod] = o
	}
	if nested {
		sub, _ := o["intervals"].(map[string]any)
		if sub == nil {
			sub = map[string]any{}
		}
		sub[key] = every.String()
		o["intervals"] = sub
	} else {
		o[key] = every.String()
	}
	if inst, up := s.running[mod]; up {
		widgets := inst.widgets
		s.stopLocked(mod, inst)
		if m, ok := s.o.Registry.Module(mod); ok {
			s.startLocked(m, widgets)
		}
	}
	return nil
}

// applyOverrides lays the session's overrides over a module's config.
func (s *Scheduler) applyOverrides(name string, cfg module.Config) {
	for k, v := range s.overrides[name] {
		if sub, ok := v.(map[string]any); ok { // intervals: merge key by key
			merged := map[string]any{}
			for sk, sv := range cfg.Sub(k) {
				merged[sk] = sv
			}
			for sk, sv := range sub {
				merged[sk] = sv
			}
			cfg[k] = merged
			continue
		}
		cfg[k] = v
	}
}

// mergedConfig combines the user's section with Detection.Details. Detected
// values are defaults; user values win, except the literal "auto", which keeps
// the detected value.
func (s *Scheduler) mergedConfig(name string) module.Config {
	var user module.Config
	if s.o.ModuleConfig != nil {
		user = s.o.ModuleConfig(name)
	}
	cfg := MergeConfig(user, s.detections[name].Details)
	// Expose what every module detected under the reserved key "detected" so a
	// module can resolve references like "nginx.error" to another module's path.
	det := map[string]any{}
	for mod, d := range s.detections {
		if !d.Found || len(d.Details) == 0 {
			continue
		}
		sec := make(map[string]any, len(d.Details))
		for k, v := range d.Details {
			sec[k] = v
		}
		det[mod] = sec
	}
	if len(det) > 0 {
		cfg["detected"] = det
	}
	s.applyOverrides(name, cfg)
	return cfg
}

// MergeConfig implements the config merge rule described on mergedConfig.
func MergeConfig(user module.Config, details map[string]string) module.Config {
	out := module.Config{}
	for k, v := range details {
		out[k] = v
	}
	for k, v := range user {
		if str, ok := v.(string); ok && str == "auto" {
			if _, have := details[k]; have {
				continue
			}
		}
		out[k] = v
	}
	return out
}

func callWithTimeout(d time.Duration, fn func() error) error {
	ch := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				ch <- fmt.Errorf("panic: %v", p)
			}
		}()
		ch <- fn()
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case err := <-ch:
		return err
	case <-t.C:
		return fmt.Errorf("timed out after %s", d)
	}
}

type prefixLogger struct {
	name string
	l    module.Logger
}

func (p prefixLogger) Debugf(f string, a ...any) { p.l.Debugf("["+p.name+"] "+f, a...) }
