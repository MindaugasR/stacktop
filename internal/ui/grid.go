package ui

import (
	"github.com/MindaugasR/stacktop/internal/layout"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// Responsive breakpoints (SPEC §6.5).
const (
	stackBelow  = 100 // panels stack vertically
	narrowBelow = 60  // single column, short header
	minFlexH    = 5
	minPanelH   = 3
)

type placed struct {
	ID         string
	X, Y, W, H int
}

func isFlex(t module.WidgetType) bool {
	return t == module.Table || t == module.LogStream || t == module.Flow
}

// prefHeight is the preferred panel height (borders included).
func prefHeight(t module.WidgetType, stacked bool) int {
	switch t {
	case module.Gauge:
		if stacked {
			return 3 // one content line: label, bar and value together
		}
		return 4
	case module.Sparkline:
		if stacked {
			return 3 // collapsed to a one-line summary
		}
		return 6
	case module.Stat:
		return 6
	}
	return minFlexH
}

// computeGrid places the widgets of a page into a W x H area. Rows that do
// not fit are dropped from the bottom (the zoom view still shows any widget).
func computeGrid(page layout.Page, typeOf func(string) module.WidgetType, W, H int) (cells []placed, stacked bool) {
	stacked = W < stackBelow
	type row struct {
		ids     []string
		weights []int
		pref    int
		flex    bool
	}
	var rows []row
	if stacked {
		for _, id := range page.WidgetIDs() {
			t := typeOf(id)
			rows = append(rows, row{ids: []string{id}, weights: []int{1}, pref: prefHeight(t, true), flex: isFlex(t)})
		}
	} else {
		for _, r := range page.Rows {
			var rw row
			for _, c := range r.Cells {
				t := typeOf(c.WidgetID)
				rw.ids = append(rw.ids, c.WidgetID)
				rw.weights = append(rw.weights, c.Weight)
				rw.pref = max(rw.pref, prefHeight(t, false))
				rw.flex = rw.flex || isFlex(t)
			}
			rows = append(rows, rw)
		}
	}
	prefs := make([]int, len(rows))
	flex := make([]bool, len(rows))
	for i, r := range rows {
		prefs[i], flex[i] = r.pref, r.flex
	}
	heights := distribute(prefs, flex, H)
	y := 0
	for i, h := range heights {
		widths := splitWidths(W, rows[i].weights)
		x := 0
		for j, id := range rows[i].ids {
			cells = append(cells, placed{ID: id, X: x, Y: y, W: widths[j], H: h})
			x += widths[j]
		}
		y += h
	}
	return cells, stacked
}

// distribute assigns row heights summing to at most H. Fixed rows get their
// preferred height, flexible rows share what is left; when space is short the
// tallest rows shrink first and finally rows are dropped from the bottom.
func distribute(prefs []int, flex []bool, H int) []int {
	n := len(prefs)
	h := make([]int, n)
	fixed, nflex := 0, 0
	for i := range prefs {
		if flex[i] {
			nflex++
		} else {
			h[i] = prefs[i]
			fixed += prefs[i]
		}
	}
	if nflex > 0 {
		each := max((H-fixed)/nflex, minFlexH)
		extra := 0
		if (H-fixed)/nflex >= minFlexH {
			extra = (H - fixed) % nflex
		}
		for i := range h {
			if flex[i] {
				h[i] = each
				if extra > 0 {
					h[i]++
					extra--
				}
			}
		}
	}
	sum := func() int {
		s := 0
		for _, x := range h {
			s += x
		}
		return s
	}
	for sum() > H { // shrink the tallest row above the minimum
		ti := -1
		for i, x := range h {
			if x > minPanelH && (ti < 0 || x > h[ti]) {
				ti = i
			}
		}
		if ti < 0 {
			break
		}
		h[ti]--
	}
	for sum() > H && len(h) > 0 { // still too much: drop rows from the bottom
		h = h[:len(h)-1]
	}
	if nflex == 0 { // nothing flexible: spread the leftover so the screen is used
		for i := 0; sum() < H && len(h) > 0; i = (i + 1) % len(h) {
			h[i]++
		}
	}
	return h
}

// splitWidths divides total by relative weights; the remainder goes to the
// first cells so the widths always add up exactly.
func splitWidths(total int, weights []int) []int {
	sum := 0
	for _, w := range weights {
		sum += w
	}
	out := make([]int, len(weights))
	used := 0
	for i, w := range weights {
		out[i] = total * w / sum
		used += out[i]
	}
	for i := 0; used < total; i = (i + 1) % len(out) {
		out[i]++
		used++
	}
	return out
}
