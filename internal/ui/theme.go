// Package ui is the Bubble Tea application and the standard widget renderers.
// Modules never render: everything visual, including colors, lives here.
package ui

import (
	"charm.land/lipgloss/v2"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Theme maps semantic roles to styles (SPEC §6.2). ANSI palette colors are
// used on purpose so the dashboard follows the terminal's own color scheme.
// NO_COLOR is honored by the output layer of Bubble Tea.
type Theme struct {
	Name        string
	Accent      lipgloss.Style // titles
	Muted       lipgloss.Style // metadata
	OK          lipgloss.Style
	Warn        lipgloss.Style
	Error       lipgloss.Style
	Text        lipgloss.Style
	Border      lipgloss.Style
	FocusBorder lipgloss.Style
}

// ThemeNames are the themes selectable by configuration.
var ThemeNames = []string{"dark", "light", "tv"}

// NewTheme returns a built-in theme; unknown names fall back to dark. The
// internal name "plain" has no styling at all and is used by tests.
func NewTheme(name string) Theme {
	fg := func(n int, bold bool) lipgloss.Style {
		return lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(uint8(n))).Bold(bold)
	}
	switch name {
	case "plain":
		p := lipgloss.NewStyle()
		return Theme{Name: name, Accent: p, Muted: p, OK: p, Warn: p, Error: p, Text: p, Border: p, FocusBorder: p}
	case "light":
		return Theme{Name: name, Accent: fg(4, true), Muted: fg(8, false), OK: fg(2, false), Warn: fg(3, false),
			Error: fg(1, false), Text: lipgloss.NewStyle(), Border: fg(8, false), FocusBorder: fg(4, true)}
	case "tv":
		return Theme{Name: name, Accent: fg(14, true), Muted: fg(7, false), OK: fg(10, true), Warn: fg(11, true),
			Error: fg(9, true), Text: fg(15, false), Border: fg(7, false), FocusBorder: fg(14, true)}
	default:
		return Theme{Name: "dark", Accent: fg(6, true), Muted: fg(8, false), OK: fg(2, false), Warn: fg(3, false),
			Error: fg(1, false), Text: lipgloss.NewStyle(), Border: fg(8, false), FocusBorder: fg(6, true)}
	}
}

// Sev maps a severity to its style.
func (t Theme) Sev(s module.Severity) lipgloss.Style {
	switch s {
	case module.SevOK:
		return t.OK
	case module.SevWarn:
		return t.Warn
	case module.SevError:
		return t.Error
	}
	return t.Text
}

// StateStyle maps a module state to its style.
func (t Theme) StateStyle(s module.State) lipgloss.Style {
	switch s {
	case module.OK:
		return t.OK
	case module.Warn:
		return t.Warn
	}
	return t.Error
}

// levelSeverity derives a severity from a log level.
func levelSeverity(l module.Level) module.Severity {
	switch l {
	case module.LevelError:
		return module.SevError
	case module.LevelWarn:
		return module.SevWarn
	}
	return module.SevNone
}
