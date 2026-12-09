package module

import "time"

// Severity is mapped to colors by the renderer; modules never pick colors.
type Severity int

// Severities.
const (
	SevNone Severity = iota
	SevOK
	SevWarn
	SevError
)

// Level is a log level.
type Level int

// Log levels.
const (
	LevelUnknown Level = iota
	LevelDebug
	LevelInfo
	LevelWarn
	LevelError
)

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelInfo:
		return "INFO"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	}
	return ""
}

// WidgetData is the payload of Emitter.Emit. Implemented by the types below.
type WidgetData interface {
	// WidgetType tells which widget type this payload is for.
	WidgetType() WidgetType
}

// GaugeData is a value in 0..Max.
type GaugeData struct {
	Label      string
	Value, Max float64
	Unit       string
	Severity   Severity // optional; the core may also derive it from thresholds
}

// SparklineData is one new point; the core keeps the ring buffer.
type SparklineData struct {
	Label string
	Point float64
	Unit  string
}

// KV is a key/value line of a Stat widget.
type KV struct {
	Key, Value string
	Severity   Severity
}

// StatData replaces the whole key/value list.
type StatData struct{ Items []KV }

// Align is the text alignment of a table column.
type Align int

// Alignments.
const (
	AlignLeft Align = iota
	AlignRight
)

// Column describes a table column.
type Column struct {
	Title string
	Align Align
}

// Cell is one table cell.
type Cell struct {
	Text     string
	Severity Severity
}

// TableData replaces the whole table.
type TableData struct {
	Columns []Column
	Rows    [][]Cell
}

// LogLine is appended to a LogStream widget.
type LogLine struct {
	Time     time.Time
	Level    Level
	Severity Severity // optional override; derived from Level when SevNone
	Source   string
	Text     string
}

// WidgetType implements WidgetData.
func (GaugeData) WidgetType() WidgetType { return Gauge }

// WidgetType implements WidgetData.
func (SparklineData) WidgetType() WidgetType { return Sparkline }

// WidgetType implements WidgetData.
func (StatData) WidgetType() WidgetType { return Stat }

// WidgetType implements WidgetData.
func (TableData) WidgetType() WidgetType { return Table }

// WidgetType implements WidgetData.
func (LogLine) WidgetType() WidgetType { return LogStream }
