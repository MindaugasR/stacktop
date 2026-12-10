package ui

import (
	"fmt"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// The traffic map. Modules report services and the traffic between them
// (module.FlowData); this file decides how they are laid out, so the picture
// follows whatever was detected: a web server in front of an application in
// front of stores and queues, whichever ones they are.
//
// The layout is the classic layered one. Services that receive nothing are
// the first column, every other service sits one column right of the furthest
// service that feeds it, and a link that skips columns passes through the
// columns in between as a plain line. Links run along vertical lanes in the
// gaps between columns, which keeps them readable without routing.

// fcell is one cell of the picture: a rune and how to color it, or the
// segments of a line that a later pass turns into a box-drawing rune.
type fcell struct {
	ch         rune
	sty        module.Severity // color of a line or text; SevNone is neutral
	muted      bool            // dim text (borders, labels)
	accent     bool            // titles
	n, s, e, w bool            // line segments through this cell
	heavy      bool            // the line is a busy one
}

type fnode struct {
	id      string
	virtual bool // a link passing through a column
	n       module.FlowNode
	layer   int
	x, y    int // top-left of the box
	wd, ht  int
	lines   []fline
}

// fline is one line of a box: pieces of text, or the outcome bar.
type fline struct {
	segs []fseg
	bar  bool
}

type fseg struct {
	text  string
	sty   module.Severity
	muted bool
}

func (n *fnode) mid() int { return n.y + n.ht/2 }

type flink struct {
	from, to *fnode
	l        module.FlowLink
	lane     int // x of the vertical run
}

type flowLayout struct {
	nodes []*fnode
	links []*flink
	cols  [][]*fnode
	colX  []int
	colW  []int
	gapX  []int // left x of the gap after column i
	W, H  int
}

// flowRate formats a rate compactly.
func flowRate(v float64) string {
	switch {
	case v < 0:
		return "·"
	case v < 10:
		return fmt.Sprintf("%.1f", v)
	case v < 1000:
		return fmt.Sprintf("%.0f", v)
	case v < 100000:
		return fmt.Sprintf("%.1fk", v/1000)
	}
	return fmt.Sprintf("%.0fk", v/1000)
}

func nodeLabel(n module.FlowNode) string {
	if n.Label != "" {
		return n.Label
	}
	return n.ID
}

// layers assigns every node a column. Links that would close a cycle are left
// out of the layering (they are still drawn, going backwards, as a note).
func layerNodes(ids []string, links []module.FlowLink) (layer map[string]int, kept []module.FlowLink) {
	out := map[string][]string{}
	for _, l := range links {
		out[l.From] = append(out[l.From], l.To)
	}
	for k := range out {
		sort.Strings(out[k])
	}
	// depth-first from the nodes nobody feeds, then from the rest, to find back edges
	indeg := map[string]int{}
	for _, l := range links {
		indeg[l.To]++
	}
	state := map[string]int{} // 0 new, 1 on the stack, 2 done
	back := map[[2]string]bool{}
	var visit func(string)
	visit = func(u string) {
		state[u] = 1
		for _, v := range out[u] {
			switch state[v] {
			case 0:
				visit(v)
			case 1:
				back[[2]string{u, v}] = true
			}
		}
		state[u] = 2
	}
	order := append([]string(nil), ids...)
	sort.SliceStable(order, func(i, j int) bool { return (indeg[order[i]] == 0) && (indeg[order[j]] != 0) })
	for _, id := range order {
		if state[id] == 0 {
			visit(id)
		}
	}
	for _, l := range links {
		if !back[[2]string{l.From, l.To}] {
			kept = append(kept, l)
		}
	}
	layer = map[string]int{}
	var depth func(string) int
	in := map[string][]string{}
	for _, l := range kept {
		in[l.To] = append(in[l.To], l.From)
	}
	depth = func(id string) int {
		if d, ok := layer[id]; ok {
			return d
		}
		d := 0
		for _, p := range in[id] {
			d = max(d, depth(p)+1)
		}
		layer[id] = d
		return d
	}
	for _, id := range ids {
		depth(id)
	}
	return layer, kept
}

// buildLayout places the nodes and the links of d, or returns false when the
// picture cannot fit w x h.
func buildLayout(d module.FlowData, w, h int) (*flowLayout, bool) {
	if len(d.Nodes) == 0 {
		return nil, false
	}
	ids := make([]string, 0, len(d.Nodes))
	byID := map[string]*fnode{}
	for _, n := range d.Nodes {
		fn := &fnode{id: n.ID, n: n}
		byID[n.ID] = fn
		ids = append(ids, n.ID)
	}
	var links []module.FlowLink
	for _, l := range d.Links {
		if byID[l.From] != nil && byID[l.To] != nil {
			links = append(links, l)
		}
	}
	layer, kept := layerNodes(ids, links)
	// a service nothing is known about links to is shown in the last column
	linked := map[string]bool{}
	last := 0
	for id, l := range layer {
		last = max(last, l)
		_ = id
	}
	for _, l := range kept {
		linked[l.From], linked[l.To] = true, true
	}
	for _, id := range ids {
		byID[id].layer = layer[id]
		if !linked[id] {
			byID[id].layer = last
		}
	}
	lo := &flowLayout{}
	for _, id := range ids {
		lo.nodes = append(lo.nodes, byID[id])
	}
	// links between neighbouring columns, with pass-through nodes for the long ones
	for _, l := range kept {
		a, b := byID[l.From], byID[l.To]
		if b.layer <= a.layer { // can happen for an unlinked node moved to the last column
			continue
		}
		prev := a
		for c := a.layer + 1; c < b.layer; c++ {
			v := &fnode{id: fmt.Sprintf("~%s>%s~%d", l.From, l.To, c), virtual: true, layer: c, wd: 1, ht: 1}
			lo.nodes = append(lo.nodes, v)
			lo.links = append(lo.links, &flink{from: prev, to: v, l: l})
			prev = v
		}
		lo.links = append(lo.links, &flink{from: prev, to: b, l: l})
	}
	ncol := 0
	for _, n := range lo.nodes {
		ncol = max(ncol, n.layer+1)
	}
	lo.cols = make([][]*fnode, ncol)
	for _, n := range lo.nodes {
		lo.cols[n.layer] = append(lo.cols[n.layer], n)
	}
	for _, c := range lo.cols {
		sort.SliceStable(c, func(i, j int) bool { return c[i].id < c[j].id })
	}
	lo.order()
	// Squeeze until it fits: first the room for rate labels, then the width of the
	// boxes (their text wraps or is cut), then the margins around the lines.
	for _, lv := range []flowLevel{{cap: 30, pad: 4, label: 11}, {cap: 30, pad: 4}, {cap: 22, pad: 3}, {cap: 16, pad: 3}, {cap: 12, pad: 2}} {
		for _, n := range lo.nodes {
			if !n.virtual {
				n.content(lv.cap)
			}
		}
		if placed, ok := lo.place(w, h, lv); ok {
			return placed, true
		}
	}
	return nil, false
}

// flowLevel is how generous the layout is: the widest text inside a box (cap), the
// margin around the lines of a gap and the room for rate labels.
type flowLevel struct{ cap, pad, label int }

// order sorts every column by the average position of the neighbours, which
// pulls linked services next to each other and removes most crossings.
func (lo *flowLayout) order() {
	pos := map[*fnode]float64{}
	reset := func() {
		for _, c := range lo.cols {
			for i, n := range c {
				pos[n] = float64(i)
			}
		}
	}
	reset()
	neighbours := func(n *fnode, forward bool) []*fnode {
		var out []*fnode
		for _, l := range lo.links {
			switch {
			case forward && l.to == n:
				out = append(out, l.from)
			case !forward && l.from == n:
				out = append(out, l.to)
			}
		}
		return out
	}
	sweep := func(col int, forward bool) {
		c := lo.cols[col]
		bary := map[*fnode]float64{}
		for _, n := range c {
			ns := neighbours(n, forward)
			if len(ns) == 0 {
				bary[n] = pos[n]
				continue
			}
			s := 0.0
			for _, m := range ns {
				s += pos[m]
			}
			bary[n] = s / float64(len(ns))
		}
		sort.SliceStable(c, func(i, j int) bool { return bary[c[i]] < bary[c[j]] })
		for i, n := range c {
			pos[n] = float64(i)
		}
	}
	for i := 0; i < 4; i++ {
		for col := 1; col < len(lo.cols); col++ {
			sweep(col, true)
		}
		for col := len(lo.cols) - 2; col >= 0; col-- {
			sweep(col, false)
		}
	}
}

// content prepares the text of a service box, no wider than cap inside.
func (n *fnode) content(limit int) {
	rate := "·"
	if n.n.Rate >= 0 {
		rate = flowRate(n.n.Rate)
		if n.n.Unit != "" {
			rate += " " + n.n.Unit
		}
	}
	n.lines = []fline{{segs: []fseg{{text: cutText(rate, limit)}}}}
	if n.n.Note != "" {
		n.lines = append(n.lines, fline{segs: []fseg{{text: cutText(n.n.Note, limit), muted: true}}})
	}
	if len(n.n.Outcomes) > 0 {
		n.lines = append(n.lines, fline{bar: true})
		n.lines = append(n.lines, legendLines(n.n.Outcomes, limit)...)
	}
	inner := min(lipgloss.Width(nodeLabel(n.n))+2, limit)
	for _, l := range n.lines {
		w := 0
		for _, sg := range l.segs {
			w += lipgloss.Width(sg.text)
		}
		inner = max(inner, w)
	}
	if n.lines[len(n.lines)-1].bar || hasBar(n.lines) {
		inner = max(inner, min(limit, 12)) // a bar needs some width to be a bar
	}
	n.wd = inner + 4
	n.ht = len(n.lines) + 2
}

func hasBar(ls []fline) bool {
	for _, l := range ls {
		if l.bar {
			return true
		}
	}
	return false
}

// cutText shortens s to n cells with an ellipsis.
func cutText(s string, n int) string {
	if lipgloss.Width(s) <= n || n < 2 {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && lipgloss.Width(string(r))+1 > n {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// legendLines writes "2xx 88%  4xx 10%  5xx 2%" in the color of each slice,
// continuing on the next line when it would be wider than cap.
func legendLines(ps []module.FlowPart, limit int) []fline {
	t := outcomeTotal(ps)
	var out []fline
	var cur fline
	width := 0
	for _, p := range ps {
		if p.Rate <= 0 || t <= 0 {
			continue
		}
		pct := 100 * p.Rate / t
		txt := fmt.Sprintf("%s %.0f%%", p.Label, pct)
		if pct < 0.5 {
			txt = p.Label + " <1%"
		}
		w := lipgloss.Width(txt)
		if width > 0 && width+2+w > limit {
			out = append(out, cur)
			cur, width = fline{}, 0
		}
		if width > 0 {
			cur.segs = append(cur.segs, fseg{text: "  "})
			width += 2
		}
		cur.segs = append(cur.segs, fseg{text: cutText(txt, limit), sty: p.Severity})
		width += w
	}
	if len(cur.segs) > 0 {
		out = append(out, cur)
	}
	return out
}

func outcomeTotal(ps []module.FlowPart) float64 {
	t := 0.0
	for _, p := range ps {
		t += p.Rate
	}
	return t
}

func outcomeLegend(ps []module.FlowPart) string {
	t := outcomeTotal(ps)
	var parts []string
	for _, p := range ps {
		if p.Rate <= 0 || t <= 0 {
			continue
		}
		pct := 100 * p.Rate / t
		if pct < 0.5 {
			parts = append(parts, p.Label+" <1%")
		} else {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", p.Label, pct))
		}
	}
	return strings.Join(parts, "  ")
}

// place gives every box a position and every link a lane. It tries to leave
// room for rate labels on the links and drops them when the width is short.
func (lo *flowLayout) place(w, h int, lv flowLevel) (*flowLayout, bool) {
	lo.colW = make([]int, len(lo.cols))
	lanes := make([]int, len(lo.cols)) // links that cross the gap after column i
	for _, l := range lo.links {
		lanes[l.from.layer]++
	}
	for i, c := range lo.cols {
		lo.colW[i] = 1
		for _, n := range c {
			lo.colW[i] = max(lo.colW[i], n.wd)
		}
	}
	x := 0
	lo.colX, lo.gapX = make([]int, len(lo.cols)), make([]int, len(lo.cols))
	for i := range lo.cols {
		lo.colX[i] = x
		x += lo.colW[i]
		lo.gapX[i] = x
		if i < len(lo.cols)-1 {
			x += lanes[i] + lv.pad + lv.label
		}
	}
	lo.W = x
	if lo.W > w {
		return nil, false
	}
	// rows: stack each column, then centre it
	colH := make([]int, len(lo.cols))
	for _, gap := range []int{3, 2, 1, 0} {
		tallest := 0
		for i, c := range lo.cols {
			y := 0
			for _, n := range c {
				n.y = y
				y += n.ht + gap
			}
			colH[i] = max(y-gap, 0)
			tallest = max(tallest, colH[i])
		}
		lo.H = tallest
		if tallest <= h {
			break
		}
	}
	if lo.H > h {
		return nil, false
	}
	for i, c := range lo.cols {
		off := (lo.H - colH[i]) / 2
		for _, n := range c {
			n.y += off
			n.x = lo.colX[i]
			if !n.virtual {
				n.x += (lo.colW[i] - n.wd) / 2 // narrower boxes sit centred in the column
			}
		}
	}
	// lanes: in each gap, links going down take the lanes in order of their source row, so they nest
	for i := range lo.cols {
		var gap []*flink
		for _, l := range lo.links {
			if l.from.layer == i {
				gap = append(gap, l)
			}
		}
		sort.SliceStable(gap, func(a, b int) bool {
			da, db := gap[a].to.mid()-gap[a].from.mid(), gap[b].to.mid()-gap[b].from.mid()
			if (da > 0) != (db > 0) {
				return da > 0 // links that go down first, the rest after
			}
			if da > 0 {
				return gap[a].from.mid() > gap[b].from.mid() // lowest source gets the leftmost lane
			}
			return gap[a].from.mid() < gap[b].from.mid()
		})
		for k, l := range gap {
			l.lane = lo.gapX[i] + lv.pad/2 + k
		}
	}
	return lo, true
}

// ---- drawing ----

type fgrid [][]fcell

func newGrid(w, h int) fgrid {
	g := make(fgrid, h)
	for y := range g {
		g[y] = make([]fcell, w)
	}
	return g
}

func (g fgrid) put(x, y int, c fcell) {
	if y >= 0 && y < len(g) && x >= 0 && x < len(g[y]) {
		g[y][x] = c
	}
}

func (g fgrid) text(x, y int, s string, c fcell) {
	for _, r := range s {
		c.ch = r
		g.put(x, y, c)
		x += max(lipgloss.Width(string(r)), 1)
	}
}

// seg adds line segments to a cell, keeping what is already there.
func (g fgrid) seg(x, y int, n, s, e, w bool, sev module.Severity, heavy bool) {
	if y < 0 || y >= len(g) || x < 0 || x >= len(g[y]) {
		return
	}
	c := &g[y][x]
	if c.ch != 0 && !c.n && !c.s && !c.e && !c.w { // text is not overwritten by a line
		return
	}
	c.n, c.s, c.e, c.w = c.n || n, c.s || s, c.e || e, c.w || w
	c.sty = max(c.sty, sev)
	c.heavy = c.heavy || heavy
}

var lightGlyph = map[[4]bool]rune{
	{true, true, false, false}: '│', {false, false, true, true}: '─',
	{false, true, true, false}: '┌', {false, true, false, true}: '┐', {true, false, true, false}: '└', {true, false, false, true}: '┘',
	{true, true, true, false}: '├', {true, true, false, true}: '┤', {false, true, true, true}: '┬', {true, false, true, true}: '┴',
	{true, true, true, true}:    '┼',
	{true, false, false, false}: '╵', {false, true, false, false}: '╷', {false, false, true, false}: '╶', {false, false, false, true}: '╴',
}

var heavyGlyph = map[[4]bool]rune{
	{true, true, false, false}: '┃', {false, false, true, true}: '━',
	{false, true, true, false}: '┏', {false, true, false, true}: '┓', {true, false, true, false}: '┗', {true, false, false, true}: '┛',
	{true, true, true, false}: '┣', {true, true, false, true}: '┫', {false, true, true, true}: '┳', {true, false, true, true}: '┻',
	{true, true, true, true}:    '╋',
	{true, false, false, false}: '╹', {false, true, false, false}: '╻', {false, false, true, false}: '╺', {false, false, false, true}: '╸',
}

// drawLink draws one hop between neighbouring columns.
func (lo *flowLayout) drawLink(g fgrid, l *flink, maxRate float64) {
	heavy := maxRate > 0 && l.l.Rate >= maxRate*0.25 // an unmeasured link (Rate < 0) is never heavy
	y1, y2 := l.from.mid(), l.to.mid()
	xs := l.from.x + l.from.wd // first cell right of the source
	xt := l.to.x - 1           // last cell left of the target
	sev := l.l.Severity
	hz := func(x0, x1, y int) {
		for x := x0; x <= x1; x++ {
			g.seg(x, y, false, false, true, true, sev, heavy)
		}
	}
	if l.from.virtual { // the cell of a pass-through node is part of the line
		g.seg(l.from.x, y1, false, false, true, true, sev, heavy)
	}
	if l.to.virtual {
		g.seg(l.to.x, y2, false, false, true, true, sev, heavy)
	}
	if y1 == y2 {
		hz(xs, xt, y1)
	} else {
		hz(xs, l.lane-1, y1)
		hz(l.lane+1, xt, y2)
		top, bot := min(y1, y2), max(y1, y2)
		for y := top + 1; y < bot; y++ {
			g.seg(l.lane, y, true, true, false, false, sev, heavy)
		}
		if y2 > y1 { // down
			g.seg(l.lane, y1, false, true, false, true, sev, heavy)
			g.seg(l.lane, y2, true, false, true, false, sev, heavy)
		} else {
			g.seg(l.lane, y1, true, false, false, true, sev, heavy)
			g.seg(l.lane, y2, false, true, true, false, sev, heavy)
		}
	}
	if !l.to.virtual {
		g.put(xt, y2, fcell{ch: '▶', sty: sev})
	}
}

// label writes the rate above the last run of a link, if that part of the
// picture is still empty. Only the hop into a real service gets one.
func (lo *flowLayout) label(g fgrid, l *flink) {
	if l.to.virtual || l.l.Rate < 0 { // nothing to say about an unmeasured link
		return
	}
	y2 := l.to.mid()
	xt := l.to.x - 1
	start := l.lane + 2
	if l.from.mid() == y2 {
		start = l.from.x + l.from.wd + 1
	}
	txt := flowRate(l.l.Rate)
	if l.l.Unit != "" {
		txt += " " + l.l.Unit
	}
	if len(txt)+1 > xt-start+1 || y2-1 < 0 {
		return
	}
	for x := start; x < start+len(txt); x++ {
		if g[y2-1][x].ch != 0 || g[y2-1][x].n || g[y2-1][x].s || g[y2-1][x].e || g[y2-1][x].w {
			return
		}
	}
	g.text(start, y2-1, txt, fcell{sty: l.l.Severity, muted: l.l.Severity == module.SevNone})
}

func (lo *flowLayout) drawNode(g fgrid, n *fnode) {
	if n.virtual {
		return
	}
	bs := fcell{sty: n.n.Severity, muted: n.n.Severity == module.SevNone}
	top, bot := n.y, n.y+n.ht-1
	for x := n.x; x < n.x+n.wd; x++ {
		g.put(x, top, fcell{ch: '─', sty: bs.sty, muted: bs.muted})
		g.put(x, bot, fcell{ch: '─', sty: bs.sty, muted: bs.muted})
	}
	for y := top + 1; y < bot; y++ {
		g.put(n.x, y, fcell{ch: '│', sty: bs.sty, muted: bs.muted})
		g.put(n.x+n.wd-1, y, fcell{ch: '│', sty: bs.sty, muted: bs.muted})
	}
	g.put(n.x, top, fcell{ch: '╭', sty: bs.sty, muted: bs.muted})
	g.put(n.x+n.wd-1, top, fcell{ch: '╮', sty: bs.sty, muted: bs.muted})
	g.put(n.x, bot, fcell{ch: '╰', sty: bs.sty, muted: bs.muted})
	g.put(n.x+n.wd-1, bot, fcell{ch: '╯', sty: bs.sty, muted: bs.muted})
	g.text(n.x+2, top, cutText(nodeLabel(n.n), n.wd-4), fcell{accent: true})
	inner := n.wd - 4
	for i, line := range n.lines {
		y := top + 1 + i
		if line.bar {
			lo.bar(g, n.x+2, y, inner, n.n.Outcomes)
			continue
		}
		x := n.x + 2
		for _, sg := range line.segs {
			g.text(x, y, sg.text, fcell{sty: sg.sty, muted: sg.muted})
			x += lipgloss.Width(sg.text)
		}
	}
}

// bar draws the outcomes as a bar split in proportion, every non-empty slice at least one cell wide.
func (lo *flowLayout) bar(g fgrid, x, y, w int, ps []module.FlowPart) {
	t := outcomeTotal(ps)
	if t <= 0 {
		return
	}
	cells := make([]int, len(ps))
	used := 0
	for i, p := range ps {
		if p.Rate <= 0 {
			continue
		}
		cells[i] = max(1, int(p.Rate/t*float64(w)+0.5))
		used += cells[i]
	}
	for used > w { // rounding up the small ones can overshoot: take it from the largest
		big := 0
		for i := range cells {
			if cells[i] > cells[big] {
				big = i
			}
		}
		cells[big]--
		used--
	}
	for i, p := range ps {
		for k := 0; k < cells[i]; k++ {
			g.put(x, y, fcell{ch: '█', sty: p.Severity})
			x++
		}
	}
}

// render draws the layout.
func (lo *flowLayout) render() fgrid {
	g := newGrid(lo.W, lo.H)
	maxRate := 0.0
	for _, l := range lo.links {
		maxRate = max(maxRate, l.l.Rate)
	}
	for _, n := range lo.nodes {
		lo.drawNode(g, n)
	}
	for _, l := range lo.links {
		lo.drawLink(g, l, maxRate)
	}
	for _, l := range lo.links {
		lo.label(g, l)
	}
	return g
}

// styled turns a cell grid into lines of w x h.
func styled(th Theme, g fgrid, w, h int) []string {
	out := make([]string, 0, h)
	for _, row := range g {
		var b strings.Builder
		for _, c := range row {
			ch := c.ch
			if c.n || c.s || c.e || c.w {
				tab := lightGlyph
				if c.heavy {
					tab = heavyGlyph
				}
				if r, ok := tab[[4]bool{c.n, c.s, c.e, c.w}]; ok {
					ch = r
				}
			}
			if ch == 0 {
				b.WriteByte(' ')
				continue
			}
			st := th.Sev(c.sty)
			switch {
			case c.accent:
				st = th.Accent
			case c.muted:
				st = th.Muted
			case c.sty == module.SevNone && (c.n || c.s || c.e || c.w || ch == '▶'):
				st = th.Border
			}
			b.WriteString(st.Render(string(ch)))
		}
		out = append(out, b.String())
	}
	return normalize(out, w, h)
}

// renderFlow draws the map; when it does not fit it falls back to a list of
// links, which reads fine in a small panel.
func renderFlow(th Theme, d module.FlowData, w, h int) []string {
	if len(d.Nodes) == 0 {
		return renderWaiting(th, w, h)
	}
	lo, ok := buildLayout(d, w, h)
	if !ok {
		return flowList(th, d, w, h)
	}
	lines := styled(th, lo.render(), lo.W, lo.H)
	// centre the picture in the panel
	left := (w - lo.W) / 2
	top := (h - lo.H) / 2
	pad := strings.Repeat(" ", max(left, 0))
	out := make([]string, 0, h)
	for i := 0; i < top; i++ {
		out = append(out, strings.Repeat(" ", w))
	}
	for _, l := range lines {
		out = append(out, pad+l)
	}
	return normalize(out, w, h)
}

// flowList is the map as text: one line per link, with the outcomes of the
// services. Used when the panel is too small to draw the picture; zoom the
// widget (enter) for room.
func flowList(th Theme, d module.FlowData, w, h int) []string {
	label := map[string]string{}
	for _, n := range d.Nodes {
		label[n.ID] = nodeLabel(n)
	}
	var lines []string
	lines = append(lines, th.Muted.Render(fit("too small to draw the map: zoom with enter, or widen the terminal", w)))
	for _, l := range d.Links {
		rate := flowRate(l.Rate)
		if l.Unit != "" {
			rate += " " + l.Unit
		}
		lines = append(lines, th.Sev(l.Severity).Render(fit(fmt.Sprintf("%s → %s  %s", label[l.From], label[l.To], rate), w)))
	}
	for _, n := range d.Nodes {
		if len(n.Outcomes) > 0 {
			lines = append(lines, th.Muted.Render(fit(fmt.Sprintf("%s: %s", nodeLabel(n), outcomeLegend(n.Outcomes)), w)))
		}
	}
	return normalize(lines, w, h)
}
