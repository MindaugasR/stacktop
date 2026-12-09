package ui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/MindaugasR/stacktop/pkg/module"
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

func humanBytes(v float64) string { return module.FormatBytes(v) }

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

// wrapText breaks s into lines of at most w cells, at spaces where it can, and
// keeps at most maxLines of them (the last one then ends in "…").
func wrapText(s string, w, maxLines int) []string {
	s = strings.NewReplacer("\t", " ", "\n", " ", "\r", "").Replace(s)
	if w <= 0 {
		return []string{""}
	}
	var lines []string
	for len(s) > 0 {
		if lipgloss.Width(s) <= w {
			lines = append(lines, s)
			break
		}
		cut, cur, lastSpace := 0, 0, -1
		for i, r := range s {
			rw := lipgloss.Width(string(r))
			if cur+rw > w {
				break
			}
			cur += rw
			cut = i + len(string(r))
			if r == ' ' {
				lastSpace = i
			}
		}
		if cut == 0 { // a single cell wider than w
			cut = len(string([]rune(s)[:1]))
		}
		if cut < len(s) && s[cut] == ' ' { // the line ends exactly at a word boundary
			lines = append(lines, s[:cut])
			s = strings.TrimLeft(s[cut:], " ")
		} else if lastSpace > 0 && lastSpace > cut/2 {
			lines = append(lines, s[:lastSpace])
			s = strings.TrimLeft(s[lastSpace:], " ")
		} else {
			lines = append(lines, s[:cut])
			s = strings.TrimLeft(s[cut:], " ")
		}
	}
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		last := []rune(lines[maxLines-1])
		if len(last) > 0 {
			lines[maxLines-1] = string(last[:len(last)-1]) + "…"
		}
	}
	return lines
}
