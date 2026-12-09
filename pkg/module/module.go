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
	// Detail lists companion widgets (ids of this module's own widgets, with no
	// DefaultIn) that the UI shows below this widget when it is zoomed with
	// Enter. They are only visible, and so only collected, while zoomed.
	Detail []string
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
