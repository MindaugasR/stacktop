package ui

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/pkg/module"
)

var plain = NewTheme("plain")

func checkBox(t *testing.T, lines []string, w, h int) {
	t.Helper()
	if len(lines) != h {
		t.Fatalf("got %d lines, want %d", len(lines), h)
	}
	for i, l := range lines {
		if got := lipgloss.Width(l); got != w {
			t.Errorf("line %d is %d cells wide, want %d: %q", i, got, w, l)
		}
	}
}

func TestGaugeBytesAndPercent(t *testing.T) {
	g := module.GaugeData{Label: "memory", Value: 8 << 30, Max: 16 << 30, Unit: "B"}
	l := renderGauge(plain, g, 40, 2)
	checkBox(t, l, 40, 2)
	if !strings.Contains(l[0], "8.0G / 16.0G (50%)") || !strings.HasPrefix(l[0], "memory") {
		t.Errorf("%q", l[0])
	}
	if strings.Count(l[1], "█") != 20 || strings.Count(l[1], "░") != 20 {
		t.Errorf("bar %q", l[1])
	}
	cpu := renderGauge(plain, module.GaugeData{Label: "cpu", Value: 37.4, Max: 100, Unit: "%"}, 30, 1)
	checkBox(t, cpu, 30, 1)
	if !strings.Contains(cpu[0], "37%") || !strings.Contains(cpu[0], "█") {
		t.Errorf("%q", cpu[0])
	}
	checkBox(t, renderGauge(plain, g, 5, 1), 5, 1) // far too narrow must not panic or overflow
}

func TestGaugeSeverity(t *testing.T) {
	cases := []struct {
		v    float64
		want module.Severity
	}{{10, module.SevOK}, {80, module.SevWarn}, {95, module.SevError}}
	for _, c := range cases {
		if got := gaugeSeverity(module.GaugeData{Value: c.v, Max: 100}); got != c.want {
			t.Errorf("%v -> %v", c.v, got)
		}
	}
	if gaugeSeverity(module.GaugeData{Value: 99, Max: 100, Severity: module.SevOK}) != module.SevOK {
		t.Error("explicit severity must win")
	}
}

func TestSparkline(t *testing.T) {
	s := core.SparkSnapshot{Label: "↓1.0K/s", Unit: "B/s", Points: []float64{0, 1, 2, 4, 8}}
	l := renderSparkline(plain, s, 20, 3)
	checkBox(t, l, 20, 3)
	if !strings.Contains(l[0], "↓1.0K/s") || !strings.Contains(l[0], "max 8B/s") {
		t.Errorf("head %q", l[0])
	}
	// The newest (largest) point is the right-most bar and reaches the top row.
	if !strings.HasSuffix(strings.TrimRight(l[1], " "), "█") {
		t.Errorf("top row %q", l[1])
	}
	// One-line collapsed form.
	c := renderSparkline(plain, s, 30, 1)
	checkBox(t, c, 30, 1)
	if !strings.Contains(c[0], "↓1.0K/s") || !strings.ContainsAny(c[0], "▁▂▃▄▅▆▇█") {
		t.Errorf("collapsed %q", c[0])
	}
	if l := renderSparkline(plain, core.SparkSnapshot{}, 20, 3); !strings.Contains(l[0], "waiting") {
		t.Error("empty sparkline must wait")
	}
}

func TestSparkRowsOnlyLastWidthPoints(t *testing.T) {
	pts := []float64{9, 9, 9, 1, 2, 3}
	row := sparkRows(plain, pts, 3, 1)[0]
	if lipgloss.Width(row) != 3 || strings.Contains(row, "███") {
		t.Errorf("%q", row)
	}
}

func TestStat(t *testing.T) {
	d := module.StatData{Items: []module.KV{{Key: "2xx", Value: "120"}, {Key: "5xx", Value: "3", Severity: module.SevError}}}
	l := renderStat(plain, d, 20, 4)
	checkBox(t, l, 20, 4)
	if !strings.HasPrefix(l[0], "2xx  120") || !strings.HasPrefix(l[1], "5xx  3") {
		t.Errorf("%q", l)
	}
}

func TestTable(t *testing.T) {
	d := module.TableData{
		Columns: []module.Column{{Title: "path"}, {Title: "ms", Align: module.AlignRight}},
		Rows: [][]module.Cell{
			{{Text: "/index.html"}, {Text: "12"}},
			{{Text: "/a/very/long/path/that/will/be/shortened"}, {Text: "1234", Severity: module.SevWarn}},
		},
	}
	l := renderTable(plain, d, 24, 5)
	checkBox(t, l, 24, 5)
	if !strings.HasPrefix(l[0], "path") || !strings.Contains(l[1], "/index.html") || !strings.HasSuffix(strings.TrimRight(l[1], " "), " 12") {
		t.Errorf("%q", l[:3])
	}
	if !strings.Contains(l[2], "…") || !strings.HasSuffix(strings.TrimRight(l[2], " "), "1234") {
		t.Errorf("long row %q", l[2])
	}
	narrow := renderTable(plain, d, 6, 3) // trailing column dropped, no overflow
	checkBox(t, narrow, 6, 3)
}

func TestLogs(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	logs := []module.LogLine{
		{Time: ts, Level: module.LevelInfo, Text: "one"},
		{Time: ts, Level: module.LevelError, Source: "nginx.error", Text: "two"},
		{Time: ts, Text: "three"},
	}
	l := renderLogs(plain, logs, 90, 2, false) // only the newest two fit
	checkBox(t, l, 90, 2)
	if !strings.Contains(l[0], "03:04:05") || !strings.Contains(l[0], "nginx.error") || !strings.Contains(l[0], "two") || !strings.Contains(l[1], "three") {
		t.Errorf("%q", l)
	}
	if l := renderLogs(plain, logs, 40, 3, false); strings.Contains(l[1], "nginx.error") {
		t.Error("source column must be hidden when narrow")
	}
}

func TestFitAndFormat(t *testing.T) {
	if fit("abcdef", 4) != "abc…" || fit("ab", 4) != "ab  " || fit("x", 0) != "" {
		t.Error("fit")
	}
	if fit("日本語", 4) != "日…" && lipgloss.Width(fit("日本語", 4)) != 4 {
		t.Errorf("wide runes: %q", fit("日本語", 4))
	}
	if humanBytes(1536) != "1.5K" || humanBytes(10) != "10B" || humanBytes(200<<20) != "200M" {
		t.Errorf("%s %s %s", humanBytes(1536), humanBytes(10), humanBytes(200<<20))
	}
	if humanDuration(50*time.Hour) != "2d2h" || humanDuration(75*time.Minute) != "1h15m" || humanDuration(5*time.Minute) != "5m" {
		t.Error("humanDuration")
	}
}

func TestPanel(t *testing.T) {
	p := renderPanel(plain, "title", []string{"hello"}, 20, 4, false)
	checkBox(t, p, 20, 4)
	if !strings.HasPrefix(p[0], "╭─ title ") || !strings.HasSuffix(p[0], "╮") || !strings.HasPrefix(p[1], "│hello") || !strings.HasPrefix(p[3], "╰") {
		t.Errorf("%q", p)
	}
	long := renderPanel(plain, "a very long title indeed", nil, 12, 3, true)
	checkBox(t, long, 12, 3)
}

func TestWrappedLogKeepsTheTimeColumn(t *testing.T) {
	long := "SELECT a, b, c FROM orders WHERE customer_id = 7 AND created_at > '2026-01-01' ORDER BY created_at DESC LIMIT 100"
	at := time.Date(2026, 12, 9, 18, 21, 14, 0, time.UTC)
	logs := []module.LogLine{
		{Time: at, Level: module.LevelInfo, Text: "short one"},
		{Time: at, Level: module.LevelWarn, Text: long},
	}
	got := renderLogs(plain, logs, 50, 6, true)
	if len(got) != 6 {
		t.Fatalf("%d rows", len(got))
	}
	text := strings.Join(got, "\n")
	if !strings.Contains(text, "short one") {
		t.Error("the older entry fits above")
	}
	var rebuilt []string
	for _, r := range got {
		if strings.HasPrefix(r, "18:21:14 ") {
			continue
		}
		if !strings.HasPrefix(r, "         ") && strings.TrimSpace(r) != "" {
			t.Errorf("continuation rows are indented under the text: %q", r)
		}
	}
	for _, r := range got[1:] {
		rebuilt = append(rebuilt, strings.TrimSpace(strings.TrimPrefix(r, "18:21:14")))
	}
	if strings.Join(strings.Fields(strings.Join(rebuilt, " ")), " ") != long {
		t.Errorf("the whole statement is shown: %q", rebuilt)
	}
	// without wrap it is one cut row
	one := renderLogs(plain, logs, 50, 6, false)
	if !strings.Contains(one[len(one)-1], "…") && !strings.Contains(strings.Join(one, ""), "…") {
		t.Error("unwrapped logs are cut")
	}
	// an entry taller than the panel shows its start
	if tall := renderLogs(plain, logs[1:], 50, 2, true); !strings.Contains(tall[0], "SELECT a, b") {
		t.Errorf("%q", tall)
	}
}

func TestWrapText(t *testing.T) {
	got := wrapText("aaa bbb ccc ddd", 7, 10)
	if len(got) != 2 || got[0] != "aaa bbb" || got[1] != "ccc ddd" {
		t.Errorf("%q", got)
	}
	if got := wrapText(strings.Repeat("x", 25), 10, 10); len(got) != 3 || got[0] != strings.Repeat("x", 10) {
		t.Errorf("words longer than the line are cut: %q", got)
	}
	if got := wrapText(strings.Repeat("word ", 40), 10, 3); len(got) != 3 || !strings.HasSuffix(got[2], "…") {
		t.Errorf("capped lines end in an ellipsis: %q", got)
	}
}
