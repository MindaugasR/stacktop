// Package module is the public API for stacktop modules.
//
// A module detects a building block of a server (nginx, MySQL, ...), declares
// the widgets it can provide and emits data for them. Modules never render
// anything and never choose colors: the core draws.
package module

import "context"

// Module is implemented by every integration.
type Module interface {
	// Name is a unique, lowercase id: "nginx", "mysql", "system".
	Name() string

	// Detect is a cheap check whether this module applies to this server.
	// It must not require root, must finish fast and must not modify anything.
	Detect(ctx context.Context, env DetectEnv) Detection

	// Widgets lists the widgets this module can provide. Static, no I/O.
	Widgets() []WidgetSpec

	// Start begins collecting for the widgets in rt.Widgets. It is called by
	// the scheduler when at least one of the module's widgets becomes visible.
	// It must return promptly (collection runs in goroutines) and must honor
	// cancellation of ctx.
	Start(ctx context.Context, rt Runtime) error

	// Stop stops collecting and releases resources.
	Stop() error
}

// Detection is the result of Module.Detect.
type Detection struct {
	Found      bool
	Confidence float32           // 0..1, for ambiguous cases
	Version    string            // if cheaply known
	Details    map[string]string // e.g. "access_log": "/var/log/nginx/access.log"
	Hint       string            // shown when partially usable
}

// WidgetType is one of the standard widget kinds the core knows how to draw.
type WidgetType int

// Standard widget types.
const (
	Table WidgetType = iota + 1
	LogStream
	Sparkline
	Gauge
	Stat
	// Flow is a graph of services and the traffic between them (see FlowData).
	Flow
)

func (t WidgetType) String() string {
	switch t {
	case Table:
		return "table"
	case LogStream:
		return "logstream"
	case Sparkline:
		return "sparkline"
	case Gauge:
		return "gauge"
	case Stat:
		return "stat"
	case Flow:
		return "flow"
	}
	return "unknown"
}

// WidgetSpec statically describes a widget a module offers.
type WidgetSpec struct {
	ID          string // "nginx.requests"
	Title       string // "requests"
	Type        WidgetType
	Description string
	DefaultIn   []string // presets that include it by default: "default", "dev"
	// Controls are the interactive parts of the zoomed widget: selectors,
	// toggles and actions. The core draws them under the widget, handles the
	// keys and tells the module through Controllable. Modules declare *what*
	// can be controlled; they never draw it.
	Controls []ControlSpec
	// Detail lists companion widgets (ids of this module's own widgets, with no
	// DefaultIn) that the UI shows below this widget when it is zoomed with
	// Enter. They are only visible, and so only collected, while zoomed.
	Detail []string
	// Merge makes a Flow widget the map of every other Flow widget: the core
	// combines what all modules report into one graph and starts the modules
	// that report it (the ones detected on this machine, or configured) while
	// the map is on screen. Only Flow widgets may set it.
	Merge bool
}

// ControlKind is the kind of a control.
type ControlKind int

// Control kinds.
const (
	// Select picks one of ControlState.Options (network interface, database,
	// virtual host). Two keys: previous and next.
	Select ControlKind = iota + 1
	// Toggle is an on/off switch (errors only, hide idle).
	Toggle
	// Action is a one-shot command. Whether an action may change the system is
	// up to the module; the core only delivers the keypress.
	Action
)

// ControlSpec statically declares one control of a widget's zoom view.
type ControlSpec struct {
	ID    string // unique within the widget: "iface"
	Label string // shown next to the control: "interface"
	Kind  ControlKind
	// Key is the key that operates the control: for Select two keys separated
	// by a space, "previous next" ("[ ]"); for Toggle and Action one key
	// ("x"). Keys the core uses itself (q p ? 1-9 tab enter esc / : e ctrl+c)
	// are rejected when the registry is built.
	Key         string
	Description string
}

// ControlState is the live state of a control, published by the module through
// Emitter.Control. Options of a Select usually depend on the server (the list
// of interfaces), so they are data, not part of the static spec.
type ControlState struct {
	Options []string // Select: the choices, in display order
	Value   string   // Select: the current choice
	On      bool     // Toggle: the current state
}

// ControlEvent is sent to a Controllable module when the user operates a control.
type ControlEvent struct {
	Widget  string // widget id
	Control string // ControlSpec.ID
	Value   string // Select: the newly chosen option
	On      bool   // Toggle: the new state
}

// Controllable is implemented by modules that declare Controls. Control is
// called from a goroutine of its own, one event at a time per module, and must
// return promptly. The module applies the change and re-publishes the state
// with Emitter.Control (and Emitter.Clear if old data no longer applies).
type Controllable interface {
	Control(ev ControlEvent)
}

// Runtime is handed to Module.Start.
type Runtime struct {
	Config   Config   // module's own YAML section, merged with Detection.Details
	Widgets  []string // which of this module's widgets are visible right now
	Emit     Emitter
	Services Services
	Log      Logger // internal debug log, never the screen
}

// Emitter delivers data to the core. Implementations never block.
type Emitter interface {
	// Emit publishes data for a widget. Slow consumers cause drops, not stalls.
	Emit(widgetID string, data WidgetData)
	// Status reports module health; shown in the header.
	Status(s ModuleStatus)
	// Control publishes the state of one of the widget's controls.
	Control(widgetID, controlID string, st ControlState)
	// Clear drops what the core holds for a widget (history, last snapshot),
	// for when a control change makes it stale. Data emitted afterwards builds
	// it up again.
	Clear(widgetID string)
}

// State is the health of a module.
type State int

// Module states.
const (
	OK State = iota
	Warn
	Down
)

func (s State) String() string {
	switch s {
	case OK:
		return "ok"
	case Warn:
		return "warn"
	case Down:
		return "down"
	}
	return "unknown"
}

// ModuleStatus is a state plus a short message (and optional hint).
type ModuleStatus struct {
	State   State
	Message string
}

// Logger is the internal debug log. It never writes to the screen.
type Logger interface {
	Debugf(format string, args ...any)
}

// NopLogger discards everything.
type NopLogger struct{}

// Debugf implements Logger.
func (NopLogger) Debugf(string, ...any) {}

// NopControls implements the control half of Emitter as no-ops. Embed it in
// test doubles that only care about Emit and Status.
type NopControls struct{}

// Control implements Emitter.
func (NopControls) Control(string, string, ControlState) {}

// Clear implements Emitter.
func (NopControls) Clear(string) {}
