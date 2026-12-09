package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

// renderPanel draws a rounded frame of exactly w x h cells with the title in
// the top border. content must already be (w-2) x (h-2).
func renderPanel(th Theme, title string, content []string, w, h int, focused bool) []string {
	if w < 4 || h < 3 {
		return blank(max(w, 0), max(h, 0))
	}
	bs := th.Border
	ts := th.Accent
	if focused {
		bs = th.FocusBorder
	}
	inner := w - 2
	t := strings.TrimRight(fit(title, max(w-5, 0)), " ")
	dashes := strings.Repeat("─", max(w-5-lipgloss.Width(t), 0))
	top := bs.Render("╭─ ") + ts.Render(t) + bs.Render(" "+dashes+"╮")
	out := make([]string, 0, h)
	out = append(out, padRight(clip(top, w), w))
	for i := 0; i < h-2; i++ {
		line := strings.Repeat(" ", inner)
		if i < len(content) {
			line = padRight(clip(content[i], inner), inner)
		}
		out = append(out, bs.Render("│")+line+bs.Render("│"))
	}
	out = append(out, bs.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return out
}
