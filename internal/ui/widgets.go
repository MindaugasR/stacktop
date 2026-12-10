package ui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// Every renderer returns exactly h lines, each exactly w cells wide (styled
// strings are padded by cell count, not by byte length). They are pure
// functions of (theme, data, size), which keeps them easy to test.

func blank(w, h int) []string {
	out := make([]string, h)
	for i := range out {
		out[i] = strings.Repeat(" ", w)
	}
	return out
}

// normalize pads or clips lines to exactly w x h.
func normalize(lines []string, w, h int) []string {
	out := make([]string, 0, h)
	for _, l := range lines {
		if len(out) == h {
			break
		}
		out = append(out, padRight(clip(l, w), w))
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return out
}

// clip cuts a styled string to w cells.
func clip(s string, w int) string {
	if lipgloss.Width(s) <= w {
		return s
	}
	return lipgloss.NewStyle().MaxWidth(w).Render(s)
}

func renderWaiting(th Theme, w, h int) []string {
	return normalize([]string{th.Muted.Render(fit("waiting for data…", w))}, w, h)
}

func gaugeSeverity(g module.GaugeData) module.Severity {
	if g.Severity != module.SevNone {
		return g.Severity
	}
	if g.Max <= 0 {
		return module.SevOK
	}
	switch p := g.Value / g.Max; {
	case p >= 0.9:
		return module.SevError
	case p >= 0.75:
		return module.SevWarn
	}
	return module.SevOK
}

func gaugeText(g module.GaugeData) string {
	pct := 0.0
	if g.Max > 0 {
		pct = g.Value / g.Max * 100
	}
	switch {
	case g.Unit == "B":
		return fmt.Sprintf("%s / %s (%.0f%%)", humanBytes(g.Value), humanBytes(g.Max), pct)
	case g.Unit == "%" || g.Max == 100:
		return fmt.Sprintf("%.0f%%", g.Value)
	}
	return fmt.Sprintf("%s / %s (%.0f%%)", formatValue(g.Value, g.Unit), formatValue(g.Max, g.Unit), pct)
}

func bar(th Theme, frac float64, sev module.Severity, w int) string {
	if w <= 0 {
		return ""
	}
	frac = min(max(frac, 0), 1)
	filled := int(frac*float64(w) + 0.5)
	return th.Sev(sev).Render(strings.Repeat("█", filled)) + th.Muted.Render(strings.Repeat("░", w-filled))
}

func renderGauge(th Theme, g module.GaugeData, w, h int) []string {
	sev := gaugeSeverity(g)
	frac := 0.0
	if g.Max > 0 {
		frac = g.Value / g.Max
	}
	text := gaugeText(g)
	if h <= 1 {
		labelW := min(max(w/4, 3), 12)
		valW := lipgloss.Width(text)
		barW := w - labelW - valW - 2
		if barW < 3 {
			return normalize([]string{th.Muted.Render(fit(g.Label, labelW)) + " " + th.Sev(sev).Render(text)}, w, h)
		}
		return normalize([]string{th.Muted.Render(fit(g.Label, labelW)) + " " + bar(th, frac, sev, barW) + " " + th.Sev(sev).Render(text)}, w, h)
	}
	label := th.Muted.Render(g.Label)
	val := th.Sev(sev).Render(text)
	gap := max(w-lipgloss.Width(label)-lipgloss.Width(val), 1)
	return normalize([]string{label + strings.Repeat(" ", gap) + val, bar(th, frac, sev, w)}, w, h)
}

var blocks = []rune("▁▂▃▄▅▆▇█")

// sparkRows draws points as bars rows tall and w wide, oldest on the left.
func sparkRows(th Theme, pts []float64, w, rows int) []string {
	if len(pts) > w {
		pts = pts[len(pts)-w:]
	}
	maxV := 0.0
	for _, p := range pts {
		maxV = max(maxV, p)
	}
	levels := rows * 8
	out := make([]string, rows)
	for r := range rows { // r=0 is the top row
		var b strings.Builder
		b.WriteString(strings.Repeat(" ", w-len(pts)))
		for _, p := range pts {
			lv := 0
			if maxV > 0 {
				lv = int(p / maxV * float64(levels))
				if p > 0 && lv == 0 {
					lv = 1
				}
			}
			// Level available in this row (1..8), counting from the bottom row.
			inRow := lv - (rows-1-r)*8
			switch {
			case inRow <= 0:
				b.WriteByte(' ')
			case inRow >= 8:
				b.WriteRune(blocks[7])
			default:
				b.WriteRune(blocks[inRow-1])
			}
		}
		out[r] = th.Accent.Render(b.String())
	}
	return out
}

func renderSparkline(th Theme, s core.SparkSnapshot, w, h int) []string {
	if len(s.Points) == 0 {
		return renderWaiting(th, w, h)
	}
	last := s.Points[len(s.Points)-1]
	maxV := 0.0
	for _, p := range s.Points {
		maxV = max(maxV, p)
	}
	label := s.Label
	if label == "" {
		label = formatValue(last, s.Unit)
	}
	if h <= 1 { // collapsed one-line summary
		cur := th.Text.Render(label)
		sw := w - lipgloss.Width(label) - 1
		if sw < 4 {
			return normalize([]string{cur}, w, h)
		}
		return normalize([]string{cur + " " + sparkRows(th, s.Points, sw, 1)[0]}, w, h)
	}
	head := th.Text.Render(label)
	peak := th.Muted.Render("max " + formatValue(maxV, s.Unit))
	if gap := w - lipgloss.Width(head) - lipgloss.Width(peak); gap >= 1 {
		head += strings.Repeat(" ", gap) + peak
	}
	return normalize(append([]string{head}, sparkRows(th, s.Points, w, h-1)...), w, h)
}

func renderStat(th Theme, d module.StatData, w, h int) []string {
	if len(d.Items) == 0 {
		return renderWaiting(th, w, h)
	}
	kw := 0
	for _, kv := range d.Items {
		kw = max(kw, lipgloss.Width(kv.Key))
	}
	kw = min(kw, w/2)
	lines := make([]string, 0, len(d.Items))
	for _, kv := range d.Items {
		lines = append(lines, th.Muted.Render(fit(kv.Key, kw))+"  "+th.Sev(kv.Severity).Render(fit(kv.Value, max(w-kw-2, 0))))
	}
	return normalize(lines, w, h)
}

// columnWidths gives every column the width of its widest cell (at least
// floor, which keeps columns from jittering as values change) and shrinks the
// widest columns until the table fits in w cells.
func columnWidths(d module.TableData, w int, floor []int) []int {
	n := len(d.Columns)
	widths := make([]int, n)
	for i, c := range d.Columns {
		widths[i] = lipgloss.Width(c.Title)
		if i < len(floor) {
			widths[i] = max(widths[i], floor[i])
		}
	}
	for _, r := range d.Rows {
		for i := 0; i < n && i < len(r); i++ {
			widths[i] = max(widths[i], lipgloss.Width(r[i].Text))
		}
	}
	sum := func() int {
		s := n - 1
		for _, x := range widths {
			s += x
		}
		return s
	}
	for sum() > w {
		wi, wv := 0, 0
		for i, x := range widths {
			if x > wv {
				wi, wv = i, x
			}
		}
		if wv <= 3 {
			break
		}
		widths[wi]--
	}
	return widths
}

func renderTable(th Theme, d module.TableData, w, h int) []string {
	return renderTableFloor(th, d, w, h, nil)
}

// renderTableFloor is renderTable with minimum column widths.
func renderTableFloor(th Theme, d module.TableData, w, h int, floor []int) []string {
	if len(d.Columns) == 0 {
		return renderWaiting(th, w, h)
	}
	widths := columnWidths(d, w, floor)
	// Drop trailing columns that still do not fit.
	used, cols := 0, 0
	for i, cw := range widths {
		need := cw
		if i > 0 {
			need++
		}
		if used+need > w {
			break
		}
		used += need
		cols = i + 1
	}
	cols = max(cols, 1)
	cell := func(text string, i int, a module.Align) string {
		if a == module.AlignRight {
			t := fit(text, widths[i])
			trimmed := strings.TrimRight(t, " ")
			return strings.Repeat(" ", widths[i]-lipgloss.Width(trimmed)) + trimmed
		}
		return fit(text, widths[i])
	}
	hdr := make([]string, cols)
	for i := range cols {
		hdr[i] = th.Muted.Render(cell(d.Columns[i].Title, i, d.Columns[i].Align))
	}
	lines := []string{strings.Join(hdr, " ")}
	for _, r := range d.Rows {
		if len(lines) >= h {
			break
		}
		parts := make([]string, cols)
		for i := range cols {
			txt, sev := "", module.SevNone
			if i < len(r) {
				txt, sev = r[i].Text, r[i].Severity
			}
			parts[i] = th.Sev(sev).Render(cell(txt, i, d.Columns[i].Align))
		}
		lines = append(lines, strings.Join(parts, " "))
	}
	return normalize(lines, w, h)
}

// maxWrapLines caps how many rows one log entry may take when wrapped.
const maxWrapLines = 15

// renderLogs shows the newest entries that fit. With wrap, a long entry takes
// several rows, its text kept to the right of the time (and source) so those
// columns stay intact; without it every entry is one row, cut with an ellipsis.
func renderLogs(th Theme, logs []module.LogLine, w, h int, wrap bool) []string {
	if len(logs) == 0 {
		return renderWaiting(th, w, h)
	}
	if len(logs) > h {
		logs = logs[len(logs)-h:]
	}
	block := func(l module.LogLine) []string {
		sev := l.Severity
		if sev == module.SevNone {
			sev = levelSeverity(l.Level)
		}
		prefix := l.Time.Local().Format("15:04:05") + " "
		src := ""
		if l.Source != "" && w >= 60 {
			src = fit(l.Source, 12) + " "
		}
		head := lipgloss.Width(prefix) + lipgloss.Width(src)
		textW := max(w-head, 0)
		if !wrap {
			return []string{th.Muted.Render(prefix+src) + th.Sev(sev).Render(fit(l.Text, textW))}
		}
		parts := wrapText(l.Text, textW, maxWrapLines)
		rows := make([]string, len(parts))
		for i, p := range parts {
			lead := strings.Repeat(" ", head)
			if i == 0 {
				lead = th.Muted.Render(prefix + src)
			}
			rows[i] = lead + th.Sev(sev).Render(fit(p, textW))
		}
		return rows
	}
	var out []string // newest first while collecting
	for i := len(logs) - 1; i >= 0; i-- {
		b := block(logs[i])
		if len(out)+len(b) > h {
			if len(out) == 0 { // one entry taller than the panel: show its start
				b = b[:h]
			} else {
				break
			}
		}
		for j := len(b) - 1; j >= 0; j-- {
			out = append(out, b[j])
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return normalize(out, w, h)
}

// renderWidget dispatches on the snapshot's type.
func renderWidget(th Theme, s core.WidgetSnapshot, w, h int, floor []int, wrap bool) []string {
	switch s.Type {
	case module.Gauge:
		return renderGauge(th, s.Gauge, w, h)
	case module.Sparkline:
		return renderSparkline(th, s.Spark, w, h)
	case module.Stat:
		return renderStat(th, s.Stat, w, h)
	case module.Table:
		return renderTableFloor(th, s.Table, w, h, floor)
	case module.LogStream:
		return renderLogs(th, s.Logs, w, h, wrap)
	case module.Flow:
		return renderFlow(th, s.Flow, w, h)
	}
	return blank(w, h)
}
