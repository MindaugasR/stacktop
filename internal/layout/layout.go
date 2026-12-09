// Package layout turns configuration pages into a concrete layout by checking
// them against the registered widgets and the detection results.
package layout

import (
	"fmt"
	"slices"

	"github.com/MindaugasR/stacktop/internal/config"
	"github.com/MindaugasR/stacktop/internal/core"
)

// Cell is one widget placed in a row with a relative width.
type Cell struct {
	WidgetID string
	Weight   int
}

// Row is a horizontal band of cells.
type Row struct{ Cells []Cell }

// Page is a named screen.
type Page struct {
	Name string
	Rows []Row
}

// WidgetIDs lists the widgets on the page in reading order.
func (p Page) WidgetIDs() []string {
	var out []string
	for _, r := range p.Rows {
		for _, c := range r.Cells {
			out = append(out, c.WidgetID)
		}
	}
	return out
}

// Layout is the resolved set of pages. It always has at least one page unless
// no module offers any widget.
type Layout struct {
	Pages    []Page
	Zoom     map[string][]Page // screens opened by enter, by widget id or module name
	Warnings []string          // problems in user-written layouts, e.g. unknown widget ids
}

// Registry is the part of core.Registry the engine needs.
type Registry interface {
	Widget(id string) (core.WidgetInfo, bool)
	WidgetIDs() []string
}

// Build resolves cfg.Pages:
//   - widgets unknown to the registry are dropped (with a warning when the
//     layout was written by the user);
//   - widgets of modules that were not detected are dropped for preset layouts
//     but kept for user layouts, since the user asked for them explicitly;
//   - empty rows and pages disappear;
//   - if nothing is left, a layout is generated from the DefaultIn lists of
//     the detected modules.
func Build(cfg config.Config, reg Registry, detected func(module string) bool) Layout {
	var l Layout
	for _, p := range cfg.Pages {
		if page, ok := buildPage(p, reg, cfg.PagesFromUser, detected, &l.Warnings); ok {
			l.Pages = append(l.Pages, page)
		}
	}
	if len(l.Pages) == 0 {
		if p, ok := fallback(cfg.Preset, reg, detected); ok {
			l.Pages = append(l.Pages, p)
		}
	}
	l.Zoom = buildZoom(cfg, reg, detected, &l.Warnings)
	return l
}

// buildPage resolves one page; false when nothing is left on it.
func buildPage(p config.Page, reg Registry, fromUser bool, detected func(string) bool, warnings *[]string) (Page, bool) {
	page := Page{Name: p.Name}
	for _, r := range p.Rows {
		var row Row
		for _, ref := range r.Widgets {
			id, weight, err := config.ParseWidgetRef(ref)
			if err != nil {
				*warnings = append(*warnings, err.Error())
				continue
			}
			info, ok := reg.Widget(id)
			if !ok {
				if fromUser {
					*warnings = append(*warnings, fmt.Sprintf("page %q: unknown widget %q", p.Name, id))
				}
				continue
			}
			if !fromUser && !detected(info.Module) {
				continue
			}
			row.Cells = append(row.Cells, Cell{WidgetID: id, Weight: weight})
		}
		if len(row.Cells) > 0 {
			page.Rows = append(page.Rows, row)
		}
	}
	return page, len(page.Rows) > 0
}

// buildZoom resolves the zoom screens. They are always the user's own, so
// widgets of modules that were not detected stay (they will say they are
// waiting). A key that names neither a widget nor a module is dropped with a
// warning.
func buildZoom(cfg config.Config, reg Registry, detected func(string) bool, warnings *[]string) map[string][]Page {
	if len(cfg.Zoom) == 0 {
		return nil
	}
	modules := map[string]bool{}
	for _, id := range reg.WidgetIDs() {
		if info, ok := reg.Widget(id); ok {
			modules[info.Module] = true
		}
	}
	out := map[string][]Page{}
	for key, z := range cfg.Zoom {
		if _, isWidget := reg.Widget(key); !isWidget && !modules[key] {
			*warnings = append(*warnings, fmt.Sprintf("zoom %q: no such widget or module", key))
			continue
		}
		var pages []Page
		for _, p := range z.ResolvedPages(key) {
			if page, ok := buildPage(p, reg, true, detected, warnings); ok {
				pages = append(pages, page)
			}
		}
		if len(pages) == 0 {
			*warnings = append(*warnings, fmt.Sprintf("zoom %q: nothing left to show", key))
			continue
		}
		out[key] = pages
	}
	return out
}

// ZoomFor finds the screen enter opens for a widget: one written for the
// widget itself wins over one written for its module.
func (l Layout) ZoomFor(widgetID, moduleName string) (key string, pages []Page, ok bool) {
	if p, found := l.Zoom[widgetID]; found {
		return widgetID, p, true
	}
	if p, found := l.Zoom[moduleName]; found {
		return moduleName, p, true
	}
	return "", nil, false
}

// fallback builds one page with a row per detected module from the widgets
// that list the preset in DefaultIn.
func fallback(preset string, reg Registry, detected func(string) bool) (Page, bool) {
	page := Page{Name: "overview"}
	byModule := map[string]*Row{}
	var order []string
	for _, id := range reg.WidgetIDs() {
		info, _ := reg.Widget(id)
		if !detected(info.Module) || !slices.Contains(info.DefaultIn, preset) {
			continue
		}
		row := byModule[info.Module]
		if row == nil {
			row = &Row{}
			byModule[info.Module] = row
			order = append(order, info.Module)
		}
		row.Cells = append(row.Cells, Cell{WidgetID: id, Weight: 1})
	}
	for _, m := range order {
		page.Rows = append(page.Rows, *byModule[m])
	}
	return page, len(page.Rows) > 0
}
