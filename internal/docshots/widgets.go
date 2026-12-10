package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/MindaugasR/stacktop/internal/core"
)

// writeWidgets regenerates docs/widgets.md from the registry, so the list
// cannot drift from the code:  go run ./internal/docshots widgets
func writeWidgets(path string) error {
	reg, err := core.DefaultRegistry()
	if err != nil {
		return err
	}
	types := []string{"", "table", "logstream", "sparkline", "gauge", "stat", "flow"}
	var b strings.Builder
	b.WriteString(`# Widgets

Every widget id you can put in ` + "`pages`" + ` or ` + "`zoom`" + `. Types: **table**, **logstream** (scrolling
lines), **sparkline** (a graph over time), **gauge** (a bar), **stat** (key/value pairs), **flow** (a map of services and the traffic between them).
*In presets* lists where it is shown by default; an empty cell means you add it yourself.

This file is generated: ` + "`go run ./internal/docshots widgets`" + `.
`)
	for _, m := range reg.Modules() {
		fmt.Fprintf(&b, "\n## %s\n\n| Widget | Type | Shows | In presets |\n|---|---|---|---|\n", m.Name())
		for _, id := range reg.ModuleWidgets(m.Name()) {
			w, _ := reg.Widget(id)
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", id, types[w.Type], w.Description, strings.Join(w.DefaultIn, ", "))
		}
	}
	b.WriteString("\nModule settings are in [configuration](configuration.md#modules).\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
