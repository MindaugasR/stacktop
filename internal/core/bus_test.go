package core

import (
	"fmt"
	"strings"
	"testing"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func newTestBus(t *testing.T, reg *Registry, mask func(string) string, queue int) *Bus {
	b := NewBus(BusOptions{Registry: reg, Mask: mask, QueueSize: queue, LogCap: 3, SparkCap: 3})
	b.Start()
	t.Cleanup(b.Close)
	return b
}

func busReg(t *testing.T) *Registry {
	return mustReg(t, &stubMod{name: "m", widgets: []module.WidgetSpec{
		spec("m.g", module.Gauge), spec("m.s", module.Sparkline), spec("m.t", module.Table),
		spec("m.st", module.Stat), spec("m.l", module.LogStream),
	}})
}

func TestBusLatestStateAndRings(t *testing.T) {
	b := newTestBus(t, busReg(t), nil, 0)
	em := b.Emitter("m")
	v0 := b.Version()
	em.Emit("m.g", module.GaugeData{Label: "cpu", Value: 1, Max: 2})
	em.Emit("m.g", module.GaugeData{Label: "cpu", Value: 2, Max: 2})
	for i := 1; i <= 5; i++ {
		em.Emit("m.s", module.SparklineData{Label: "rx", Unit: "B/s", Point: float64(i)})
		em.Emit("m.l", module.LogLine{Text: fmt.Sprint("line", i)})
	}
	em.Emit("m.t", module.TableData{Columns: []module.Column{{Title: "a"}}, Rows: [][]module.Cell{{{Text: "x"}}}})
	em.Emit("m.st", module.StatData{Items: []module.KV{{Key: "k", Value: "v"}}})
	b.Sync()

	if b.Version() == v0 {
		t.Error("version did not advance")
	}
	g, _ := b.Widget("m.g", 0)
	if g.Gauge.Value != 2 {
		t.Errorf("gauge %+v", g.Gauge)
	}
	s, _ := b.Widget("m.s", 0)
	if len(s.Spark.Points) != 3 || s.Spark.Points[0] != 3 || s.Spark.Points[2] != 5 || s.Spark.Unit != "B/s" {
		t.Errorf("spark %+v", s.Spark)
	}
	l, _ := b.Widget("m.l", 0)
	if len(l.Logs) != 3 || l.Logs[0].Text != "line3" || l.Logs[2].Text != "line5" || l.Logs[2].Time.IsZero() {
		t.Errorf("logs %+v", l.Logs)
	}
	if l2, _ := b.Widget("m.l", 2); len(l2.Logs) != 2 || l2.Logs[0].Text != "line4" {
		t.Errorf("maxLogs %+v", l2.Logs)
	}
	if tb, _ := b.Widget("m.t", 0); len(tb.Table.Rows) != 1 || tb.Table.Rows[0][0].Text != "x" {
		t.Errorf("table %+v", tb.Table)
	}
	if st, _ := b.Widget("m.st", 0); len(st.Stat.Items) != 1 {
		t.Errorf("stat %+v", st.Stat)
	}
	if _, ok := b.Widget("m.nope", 0); ok {
		t.Error("unexpected widget")
	}
}

func TestBusRejectsForeignAndMistypedEmits(t *testing.T) {
	b := newTestBus(t, busReg(t), nil, 0)
	b.Emitter("other").Emit("m.g", module.GaugeData{Value: 1}) // wrong module prefix
	b.Emitter("m").Emit("m.g", module.StatData{})              // wrong type
	b.Emitter("m").Emit("m.unknown", module.GaugeData{})       // unknown widget
	b.Sync()
	if _, ok := b.Widget("m.g", 0); ok {
		t.Error("invalid emit was stored")
	}
}

func TestBusMasksSecrets(t *testing.T) {
	mask := func(s string) string { return strings.ReplaceAll(s, "secret", "***") }
	b := newTestBus(t, busReg(t), mask, 0)
	em := b.Emitter("m")
	em.Emit("m.l", module.LogLine{Text: "a secret b"})
	em.Emit("m.t", module.TableData{Rows: [][]module.Cell{{{Text: "secret"}}}})
	em.Emit("m.st", module.StatData{Items: []module.KV{{Key: "k", Value: "secret"}}})
	em.Status(module.ModuleStatus{State: module.Warn, Message: "secret!"})
	b.Sync()
	if l, _ := b.Widget("m.l", 0); l.Logs[0].Text != "a *** b" {
		t.Errorf("log %q", l.Logs[0].Text)
	}
	if tb, _ := b.Widget("m.t", 0); tb.Table.Rows[0][0].Text != "***" {
		t.Error("table not masked")
	}
	if st, _ := b.Widget("m.st", 0); st.Stat.Items[0].Value != "***" {
		t.Error("stat not masked")
	}
	if s, _ := b.ModuleStatus("m"); s.Message != "***!" {
		t.Errorf("status %q", s.Message)
	}
}

func TestBusEmitNeverBlocks(t *testing.T) {
	// Bus not started: nothing drains the queue, so Emit must drop, not block.
	b := NewBus(BusOptions{QueueSize: 2})
	em := b.Emitter("m")
	for range 100 {
		em.Emit("m.g", module.GaugeData{})
	}
	if b.Dropped() != 98 {
		t.Errorf("dropped = %d, want 98", b.Dropped())
	}
	b.Start()
	b.Close()
}

func TestBusStatusBumpsVersionOnlyOnChange(t *testing.T) {
	b := newTestBus(t, nil, nil, 0)
	b.SetStatus("m", module.ModuleStatus{State: module.OK})
	v := b.Version()
	b.SetStatus("m", module.ModuleStatus{State: module.OK})
	if b.Version() != v {
		t.Error("unchanged status bumped version")
	}
	b.SetStatus("m", module.ModuleStatus{State: module.Down, Message: "x"})
	if b.Version() == v {
		t.Error("changed status did not bump version")
	}
}

func BenchmarkBusEmitLog(b *testing.B) {
	bus := NewBus(BusOptions{})
	bus.Start()
	defer bus.Close()
	em := bus.Emitter("m")
	line := module.LogLine{Text: "GET /index.html 200"}
	b.ReportAllocs()
	for b.Loop() {
		em.Emit("m.l", line)
	}
}
