package ui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

// fit truncates a plain (unstyled) string to w display cells, adding "…", and
// pads with spaces to exactly w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if lipgloss.Width(s) <= w {
		return s + strings.Repeat(" ", w-lipgloss.Width(s))
	}
	var b strings.Builder
	cur := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if cur+rw > w-1 {
			break
		}
		b.WriteRune(r)
		cur += rw
	}
	b.WriteString("…")
	cur++
	return b.String() + strings.Repeat(" ", max(w-cur, 0))
}

// padRight pads a possibly styled string with spaces up to w cells.
func padRight(s string, w int) string {
	if d := w - lipgloss.Width(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

// humanBytes formats a byte count with IEC units, e.g. "1.5M".
func humanBytes(v float64) string {
	units := []string{"B", "K", "M", "G", "T", "P"}
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	switch {
	case i == 0:
		return fmt.Sprintf("%.0f%s", v, units[i])
	case v >= 100:
		return fmt.Sprintf("%.0f%s", v, units[i])
	default:
		return fmt.Sprintf("%.1f%s", v, units[i])
	}
}

// formatValue renders a number according to its unit.
func formatValue(v float64, unit string) string {
	switch unit {
	case "B":
		return humanBytes(v)
	case "B/s":
		return humanBytes(v) + "/s"
	case "%":
		return fmt.Sprintf("%.0f%%", v)
	case "":
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.1f %s", v, unit)
}

// humanDuration formats an uptime: "14d", "3h12m", "5m".
func humanDuration(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
}
