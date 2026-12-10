package core

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// Default ring sizes (SPEC §3.6).
const (
	DefaultLogCap   = 2000
	DefaultSparkCap = 600 // 10 minutes at one point a second; wide terminals draw one column per point
	defaultQueue    = 1024
)

// BusOptions configure NewBus. All fields are optional.
type BusOptions struct {
	Registry  *Registry           // validates widget ids and types when set
	Mask      func(string) string // applied to log text, table cells, stat values
	Clock     module.Clock        // default: wall clock
	QueueSize int                 // pending emits before drops begin
	LogCap    int
	SparkCap  int
	Log       module.Logger
}

// Bus receives Emit calls from modules, keeps the latest state per widget in
// bounded rings and lets the UI read consistent snapshots. Emit never blocks:
// when the queue is full the update is dropped and counted.
type Bus struct {
	opt BusOptions

	queue   chan event
	dropped atomic.Uint64
	version atomic.Uint64

	mu      sync.RWMutex
	widgets map[string]*widgetState
	status  map[string]module.ModuleStatus
	ctls    map[string]module.ControlState // widget id + "\x00" + control id

	startOnce sync.Once
	stop      chan struct{}
	done      chan struct{}
}

type event struct {
	id      string
	data    module.WidgetData
	barrier chan struct{}
	clear   bool
	ctl     *ctlUpdate
}

type ctlUpdate struct {
	id    string
	state module.ControlState
}

type widgetState struct {
	typ       module.WidgetType
	updated   time.Time
	gauge     module.GaugeData
	stat      module.StatData
	table     module.TableData
	sparkMeta module.SparklineData
	spark     *Ring[float64]
	logs      *Ring[module.LogLine]
	flow      module.FlowData
}

// NewBus creates a bus. Call Start to begin applying events.
func NewBus(o BusOptions) *Bus {
	if o.Clock == nil {
		o.Clock = services.RealClock{}
	}
	if o.QueueSize <= 0 {
		o.QueueSize = defaultQueue
	}
	if o.LogCap <= 0 {
		o.LogCap = DefaultLogCap
	}
	if o.SparkCap <= 0 {
		o.SparkCap = DefaultSparkCap
	}
	if o.Log == nil {
		o.Log = module.NopLogger{}
	}
	return &Bus{
		opt:     o,
		queue:   make(chan event, o.QueueSize),
		widgets: map[string]*widgetState{},
		status:  map[string]module.ModuleStatus{},
		ctls:    map[string]module.ControlState{},
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
}

// Start launches the applying goroutine. Idempotent.
func (b *Bus) Start() {
	b.startOnce.Do(func() { go b.loop() })
}

// Close stops the goroutine; pending events are discarded.
func (b *Bus) Close() {
	b.Start() // ensures done is eventually closed
	select {
	case <-b.stop:
	default:
		close(b.stop)
	}
	<-b.done
}

func (b *Bus) loop() {
	defer close(b.done)
	for {
		select {
		case ev := <-b.queue:
			if ev.barrier != nil {
				close(ev.barrier)
				continue
			}
			b.apply(ev)
		case <-b.stop:
			return
		}
	}
}

// Sync blocks until everything emitted before the call has been applied.
// Meant for tests and orderly shutdown, not for the UI.
func (b *Bus) Sync() {
	bar := make(chan struct{})
	select {
	case b.queue <- event{barrier: bar}:
	case <-b.stop:
		return
	}
	select {
	case <-bar:
	case <-b.stop:
	}
}

// Version increases whenever visible state changes; the UI compares it to the
// last rendered version to decide whether to redraw (coalescing).
func (b *Bus) Version() uint64 { return b.version.Load() }

// Dropped is the number of updates discarded because the queue was full.
func (b *Bus) Dropped() uint64 { return b.dropped.Load() }

// Emitter returns the emitter handed to the named module's Runtime.
func (b *Bus) Emitter(moduleName string) module.Emitter {
	return &busEmitter{b: b, mod: moduleName, prefix: moduleName + "."}
}

type busEmitter struct {
	b      *Bus
	mod    string
	prefix string
}

func (e *busEmitter) Emit(id string, data module.WidgetData) {
	if data == nil || !strings.HasPrefix(id, e.prefix) {
		return
	}
	select {
	case e.b.queue <- event{id: id, data: data}:
	default:
		e.b.dropped.Add(1)
	}
}

func (e *busEmitter) Status(s module.ModuleStatus) { e.b.SetStatus(e.mod, s) }

// Control and Clear go through the same queue as Emit so they stay ordered
// with the data around them.
func (e *busEmitter) Control(widgetID, controlID string, st module.ControlState) {
	if !strings.HasPrefix(widgetID, e.prefix) {
		return
	}
	st.Options = append([]string(nil), st.Options...)
	e.push(event{id: widgetID, ctl: &ctlUpdate{id: controlID, state: st}})
}

func (e *busEmitter) Clear(widgetID string) {
	if strings.HasPrefix(widgetID, e.prefix) {
		e.push(event{id: widgetID, clear: true})
	}
}

func (e *busEmitter) push(ev event) {
	select {
	case e.b.queue <- ev:
	default:
		e.b.dropped.Add(1)
	}
}

// Control returns the last published state of a widget's control.
func (b *Bus) Control(widgetID, controlID string) (module.ControlState, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	st, ok := b.ctls[widgetID+"\x00"+controlID]
	return st, ok
}

// SetStatus records a module's status (also used by the core itself).
func (b *Bus) SetStatus(name string, s module.ModuleStatus) {
	if s.Message != "" && b.opt.Mask != nil {
		s.Message = b.opt.Mask(s.Message)
	}
	b.mu.Lock()
	old, ok := b.status[name]
	b.status[name] = s
	b.mu.Unlock()
	if !ok || old != s {
		b.version.Add(1)
	}
}

// ModuleStatus returns the last status of a module.
func (b *Bus) ModuleStatus(name string) (module.ModuleStatus, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	s, ok := b.status[name]
	return s, ok
}

func (b *Bus) mask(s string) string {
	if b.opt.Mask == nil {
		return s
	}
	return b.opt.Mask(s)
}

// maskFlow redacts secrets from the free text of a flow report.
// flowStale is how long a part of the traffic map stays on it without news.
const flowStale = 30 * time.Second

func (b *Bus) maskFlow(d module.FlowData) module.FlowData {
	out := module.FlowData{Links: append([]module.FlowLink(nil), d.Links...)}
	for _, n := range d.Nodes {
		n.Label, n.Note = b.mask(n.Label), b.mask(n.Note)
		n.Outcomes = append([]module.FlowPart(nil), n.Outcomes...)
		out.Nodes = append(out.Nodes, n)
	}
	return out
}

// mergedFlow is the map of a Merge widget: what every feeder reported, joined.
// The caller holds b.mu.
func (b *Bus) mergedFlow(id string) WidgetSnapshot {
	s := WidgetSnapshot{ID: id, Type: module.Flow}
	var parts []module.FlowData
	for _, fid := range b.opt.Registry.Feeders() {
		// a module that stopped reporting (it crashed, or was stopped) must not leave its part of the map behind
		if ws, ok := b.widgets[fid]; ok && ws.typ == module.Flow && b.opt.Clock.Now().Sub(ws.updated) < flowStale {
			parts = append(parts, ws.flow)
			if ws.updated.After(s.Updated) {
				s.Updated = ws.updated
			}
		}
	}
	s.Flow = MergeFlows(parts...)
	return s
}

func (b *Bus) apply(ev event) {
	switch {
	case ev.clear:
		b.mu.Lock()
		delete(b.widgets, ev.id)
		b.mu.Unlock()
		b.version.Add(1)
		return
	case ev.ctl != nil:
		b.mu.Lock()
		b.ctls[ev.id+"\x00"+ev.ctl.id] = ev.ctl.state
		b.mu.Unlock()
		b.version.Add(1)
		return
	}
	typ := ev.data.WidgetType()
	if b.opt.Registry != nil {
		info, ok := b.opt.Registry.Widget(ev.id)
		if !ok {
			b.opt.Log.Debugf("bus: drop emit for unknown widget %q", ev.id)
			return
		}
		if info.Type != typ {
			b.opt.Log.Debugf("bus: drop %s data for %s widget %q", typ, info.Type, ev.id)
			return
		}
	}
	now := b.opt.Clock.Now()

	b.mu.Lock()
	ws := b.widgets[ev.id]
	if ws == nil || ws.typ != typ {
		ws = &widgetState{typ: typ}
		switch typ {
		case module.Sparkline:
			ws.spark = NewRing[float64](b.opt.SparkCap)
		case module.LogStream:
			ws.logs = NewRing[module.LogLine](b.opt.LogCap)
		}
		b.widgets[ev.id] = ws
	}
	ws.updated = now
	switch d := ev.data.(type) {
	case module.GaugeData:
		ws.gauge = d
	case module.SparklineData:
		ws.sparkMeta = module.SparklineData{Label: d.Label, Unit: d.Unit}
		ws.spark.Push(d.Point)
	case module.StatData:
		items := make([]module.KV, len(d.Items))
		for i, kv := range d.Items {
			kv.Value = b.mask(kv.Value)
			items[i] = kv
		}
		ws.stat = module.StatData{Items: items}
	case module.TableData:
		rows := make([][]module.Cell, len(d.Rows))
		for i, r := range d.Rows {
			nr := make([]module.Cell, len(r))
			for j, c := range r {
				c.Text = b.mask(c.Text)
				nr[j] = c
			}
			rows[i] = nr
		}
		ws.table = module.TableData{Columns: append([]module.Column(nil), d.Columns...), Rows: rows}
	case module.FlowData:
		ws.flow = b.maskFlow(d)
	case module.LogLine:
		d.Text = b.mask(cleanText(d.Text))
		if d.Time.IsZero() {
			d.Time = now
		}
		ws.logs.Push(d)
	}
	b.mu.Unlock()
	b.version.Add(1)
}

// WidgetSnapshot is an immutable view of one widget. Table and Stat contents
// must be treated as read-only.
type WidgetSnapshot struct {
	ID      string
	Type    module.WidgetType
	Updated time.Time
	Gauge   module.GaugeData
	Stat    module.StatData
	Table   module.TableData
	Spark   SparkSnapshot
	Logs    []module.LogLine // oldest first
	Flow    module.FlowData
}

// SparkSnapshot is the sparkline ring contents plus label metadata.
type SparkSnapshot struct {
	Label, Unit string
	Points      []float64 // oldest first
}

// Widget returns the current state of a widget. maxLogs limits how many of the
// newest log lines are copied (<=0 means all).
func (b *Bus) Widget(id string, maxLogs int) (WidgetSnapshot, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.opt.Registry != nil {
		if info, ok := b.opt.Registry.Widget(id); ok && info.Merge {
			snap := b.mergedFlow(id)
			return snap, len(snap.Flow.Nodes) > 0
		}
	}
	ws, ok := b.widgets[id]
	if !ok {
		return WidgetSnapshot{}, false
	}
	s := WidgetSnapshot{ID: id, Type: ws.typ, Updated: ws.updated, Gauge: ws.gauge, Stat: ws.stat, Table: ws.table, Flow: ws.flow}
	if ws.spark != nil {
		s.Spark = SparkSnapshot{Label: ws.sparkMeta.Label, Unit: ws.sparkMeta.Unit, Points: ws.spark.Last(0)}
	}
	if ws.logs != nil {
		s.Logs = ws.logs.Last(maxLogs)
	}
	return s, true
}
