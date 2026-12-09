package module

import (
	"context"
	"testing"
	"time"
)

type fake struct{ name string }

func (f fake) Name() string                                  { return f.name }
func (fake) Detect(_ context.Context, _ DetectEnv) Detection { return Detection{} }
func (fake) Widgets() []WidgetSpec                           { return nil }
func (fake) Start(_ context.Context, _ Runtime) error        { return nil }
func (fake) Stop() error                                     { return nil }

func TestRegistry(t *testing.T) {
	Register(fake{"b"})
	Register(fake{"a"})
	got := Registered()
	if len(got) != 2 || got[0].Name() != "a" || got[1].Name() != "b" {
		t.Fatalf("unexpected order: %v", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate registration must panic")
		}
	}()
	Register(fake{"a"})
}

func TestConfig(t *testing.T) {
	c := Config{"a": "x", "d": "2s", "l": []any{"p", 1}, "b": true, "sub": map[string]any{"cpu": "1s"}}
	if c.String("a", "") != "x" || c.String("zz", "def") != "def" {
		t.Error("String")
	}
	if c.Duration("d", 0) != 2*time.Second || c.Duration("zz", time.Second) != time.Second {
		t.Error("Duration")
	}
	if l := c.Strings("l"); len(l) != 2 || l[1] != "1" {
		t.Error("Strings", l)
	}
	if !c.Bool("b", false) {
		t.Error("Bool")
	}
	if c.Sub("sub").Duration("cpu", 0) != time.Second {
		t.Error("Sub")
	}
}

func TestCPUTimes(t *testing.T) {
	c := CPUTimes{User: 1, System: 2, Idle: 10, IOWait: 3}
	if c.Total() != 16 || c.Busy() != 3 {
		t.Errorf("total=%d busy=%d", c.Total(), c.Busy())
	}
}

func TestWidgetTypes(t *testing.T) {
	cases := map[WidgetType]WidgetData{
		Gauge: GaugeData{}, Sparkline: SparklineData{}, Stat: StatData{}, Table: TableData{}, LogStream: LogLine{},
	}
	for want, d := range cases {
		if d.WidgetType() != want {
			t.Errorf("%T: got %v want %v", d, d.WidgetType(), want)
		}
	}
}

func TestConfigInt(t *testing.T) {
	c := Config{"a": 5, "b": 7.0, "c": "9", "d": "x", "e": int64(3)}
	if c.Int("a", 0) != 5 || c.Int("b", 0) != 7 || c.Int("c", 0) != 9 || c.Int("e", 0) != 3 || c.Int("d", 1) != 1 || c.Int("missing", 2) != 2 {
		t.Errorf("%v", c)
	}
}
