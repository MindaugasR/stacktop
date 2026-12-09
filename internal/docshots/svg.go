package main

import (
	"fmt"
	"strconv"
	"strings"
)

// A tiny ANSI-to-SVG renderer for the dashboard's output: SGR colours, bold,
// reverse, and the box and block characters drawn as shapes so lines meet and
// bars are solid whatever font the viewer has.

const (
	cw, ch   = 9.0, 19.0 // cell size in px
	fontSize = 15.0
)

var palette = [16]string{
	"#1d2330", "#e06c75", "#7fbf7f", "#e5c07b", "#61afef", "#c678dd", "#56b6c2", "#c8ccd4",
	"#6b7385", "#ff7b86", "#98d998", "#f0d08c", "#7ec0ff", "#d79bef", "#73d0dc", "#ffffff",
}

var (
	defFg = "#c8ccd4"
	defBg = "#161a23"
)

// useLight switches to a light terminal palette for the light theme.
func useLight() {
	palette = [16]string{
		"#24292f", "#cf222e", "#1a7f37", "#9a6700", "#0969da", "#8250df", "#1b7c83", "#6e7781",
		"#57606a", "#a40e26", "#116329", "#7d4e00", "#0550ae", "#6639ba", "#136061", "#8c959f",
	}
	defFg, defBg = "#24292f", "#fafbfc"
}

type cell struct {
	r        rune
	fg, bg   string
	bold     bool
	hasFg    bool
	hasBg    bool
	reversed bool
}

// parse turns ANSI text into rows of cells.
func parse(s string) [][]cell {
	var rows [][]cell
	var cur []cell
	var st cell
	rs := []rune(s)
	flush := func() { rows = append(rows, cur); cur = nil }
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\x1b' && i+1 < len(rs) && rs[i+1] == '[':
			j := i + 2
			for j < len(rs) && (rs[j] < '@' || rs[j] > '~') {
				j++
			}
			if j < len(rs) && rs[j] == 'm' {
				st = sgr(st, string(rs[i+2:j]))
			}
			i = j
		case c == '\n':
			flush()
		case c == '\r':
		default:
			x := st
			x.r = c
			cur = append(cur, x)
		}
	}
	if len(cur) > 0 {
		flush()
	}
	return rows
}

func sgr(st cell, params string) cell {
	if params == "" {
		return cell{}
	}
	p := strings.Split(params, ";")
	num := func(k int) int {
		if k < len(p) {
			n, _ := strconv.Atoi(p[k])
			return n
		}
		return 0
	}
	for k := 0; k < len(p); k++ {
		n := num(k)
		switch {
		case n == 0:
			st = cell{}
		case n == 1:
			st.bold = true
		case n == 22:
			st.bold = false
		case n == 7:
			st.reversed = true
		case n == 27:
			st.reversed = false
		case n >= 30 && n <= 37:
			st.fg, st.hasFg = palette[n-30], true
		case n >= 90 && n <= 97:
			st.fg, st.hasFg = palette[n-90+8], true
		case n >= 40 && n <= 47:
			st.bg, st.hasBg = palette[n-40], true
		case n >= 100 && n <= 107:
			st.bg, st.hasBg = palette[n-100+8], true
		case n == 39:
			st.hasFg = false
		case n == 49:
			st.hasBg = false
		case n == 38 || n == 48:
			col := ""
			if num(k+1) == 5 {
				col = xterm(num(k + 2))
				k += 2
			} else if num(k+1) == 2 {
				col = fmt.Sprintf("#%02x%02x%02x", num(k+2), num(k+3), num(k+4))
				k += 4
			}
			if n == 38 {
				st.fg, st.hasFg = col, true
			} else {
				st.bg, st.hasBg = col, true
			}
		}
	}
	return st
}

func xterm(n int) string {
	switch {
	case n < 16:
		return palette[n]
	case n < 232:
		n -= 16
		lv := func(v int) int {
			if v == 0 {
				return 0
			}
			return 55 + v*40
		}
		return fmt.Sprintf("#%02x%02x%02x", lv(n/36), lv(n/6%6), lv(n%6))
	}
	g := 8 + (n-232)*10
	return fmt.Sprintf("#%02x%02x%02x", g, g, g)
}

// svg renders the ANSI text as an image.
func svg(ansi string, title string) string {
	rows := parse(ansi)
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	w, h := float64(cols)*cw+24, float64(len(rows))*ch+24+22
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f" role="img" aria-label="%s">`+"\n", w, h, w, h, esc(title))
	fmt.Fprintf(&b, `<rect width="100%%" height="100%%" rx="8" fill="%s"/>`+"\n", defBg)
	for i, c := range []string{"#ff5f57", "#febc2e", "#28c840"} {
		fmt.Fprintf(&b, `<circle cx="%d" cy="14" r="5" fill="%s"/>`+"\n", 16+i*18, c)
	}
	fmt.Fprintf(&b, `<g transform="translate(12 30)" font-family="'DejaVu Sans Mono','Menlo','Consolas',monospace" font-size="%.0f" xml:space="preserve">`+"\n", fontSize)
	for y, row := range rows {
		py := float64(y) * ch
		// backgrounds
		for x, c := range row {
			bg, fg := colors(c)
			_ = fg
			if bg != defBg {
				fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`, float64(x)*cw, py, cw+0.5, ch, bg)
			}
		}
		// shapes and text
		var run strings.Builder
		runX, runFg, runBold, runN := 0, "", false, 0
		flush := func() {
			if run.Len() > 0 {
				txt := strings.TrimRight(run.String(), " ")
				run.Reset()
				run.WriteString(txt)
				runN = len([]rune(txt))
				wt := ""
				if runBold {
					wt = ` font-weight="bold"`
				}
				fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" fill="%s"%s textLength="%.1f" lengthAdjust="spacing" style="white-space:pre">%s</text>`, float64(runX)*cw, py+ch-5, runFg, wt, float64(runN)*cw, esc(run.String()))
				run.Reset()
			}
		}
		for x, c := range row {
			_, fg := colors(c)
			if shape(&b, c.r, float64(x)*cw, py, fg) {
				flush()
				continue
			}
			if c.r == ' ' {
				if run.Len() > 0 {
					run.WriteRune(' ')
				}
				continue
			}
			if run.Len() == 0 {
				runX, runFg, runBold = x, fg, c.bold
			} else if runFg != fg || runBold != c.bold {
				flush()
				runX, runFg, runBold = x, fg, c.bold
			}
			run.WriteRune(c.r)
		}
		flush()
		b.WriteString("\n")
	}
	b.WriteString("</g>\n</svg>\n")
	return b.String()
}

func colors(c cell) (bg, fg string) {
	bg, fg = defBg, defFg
	if c.hasBg {
		bg = c.bg
	}
	if c.hasFg {
		fg = c.fg
	}
	if c.reversed {
		bg, fg = fg, bg
		if !c.hasFg {
			bg = defFg
		}
		if !c.hasBg {
			fg = defBg
		}
	}
	return
}

// shape draws box-drawing and block characters as geometry; it reports whether
// it handled r.
func shape(b *strings.Builder, r rune, x, y float64, fg string) bool {
	mx, my := x+cw/2, y+ch/2
	line := func(x1, y1, x2, y2 float64) {
		fmt.Fprintf(b, `<path d="M%.1f %.1fL%.1f %.1f" stroke="%s" stroke-width="1.3" fill="none"/>`, x1, y1, x2, y2, fg)
	}
	switch r {
	case '│':
		line(mx, y, mx, y+ch)
	case '─':
		line(x, my, x+cw, my)
	case '╭':
		fmt.Fprintf(b, `<path d="M%.1f %.1fQ%.1f %.1f %.1f %.1f" stroke="%s" stroke-width="1.3" fill="none"/>`, x+cw, my, mx, my, mx, y+ch, fg)
	case '╮':
		fmt.Fprintf(b, `<path d="M%.1f %.1fQ%.1f %.1f %.1f %.1f" stroke="%s" stroke-width="1.3" fill="none"/>`, x, my, mx, my, mx, y+ch, fg)
	case '╰':
		fmt.Fprintf(b, `<path d="M%.1f %.1fQ%.1f %.1f %.1f %.1f" stroke="%s" stroke-width="1.3" fill="none"/>`, x+cw, my, mx, my, mx, y, fg)
	case '╯':
		fmt.Fprintf(b, `<path d="M%.1f %.1fQ%.1f %.1f %.1f %.1f" stroke="%s" stroke-width="1.3" fill="none"/>`, x, my, mx, my, mx, y, fg)
	case '█':
		fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`, x, y-0.3, cw+0.4, ch+0.6, fg)
	case '░':
		fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s" fill-opacity="0.22"/>`, x, y, cw, ch, fg)
	case '▒':
		fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s" fill-opacity="0.45"/>`, x, y, cw, ch, fg)
	default:
		if r >= '▁' && r <= '▇' {
			hh := ch * float64(r-'▁'+1) / 8
			fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`, x, y+ch-hh, cw+0.4, hh+0.3, fg)
			return true
		}
		return false
	}
	return true
}

func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}
