package ui

import (
	"regexp"
	"strings"

	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// filter is what the user typed after `/`: plain text (case-insensitive
// substring) or, with a `re:` prefix, a regular expression.
type filter struct {
	raw string
	sub string
	re  *regexp.Regexp
	err error // a regular expression that does not compile
}

func parseFilter(raw string) filter {
	f := filter{raw: raw}
	if rx, ok := strings.CutPrefix(raw, "re:"); ok {
		if rx == "" {
			return f
		}
		f.re, f.err = regexp.Compile("(?i)" + rx)
		return f
	}
	f.sub = strings.ToLower(raw)
	return f
}

// active reports whether the filter hides anything.
func (f filter) active() bool {
	return f.err == nil && (f.sub != "" || f.re != nil)
}

func (f filter) match(s string) bool {
	switch {
	case f.re != nil:
		return f.re.MatchString(s)
	case f.sub != "":
		return strings.Contains(strings.ToLower(s), f.sub)
	}
	return true
}

// apply returns the snapshot with only the rows, lines or items that match.
// Gauges and sparklines have nothing to filter.
func (f filter) apply(s core.WidgetSnapshot) core.WidgetSnapshot {
	if !f.active() {
		return s
	}
	switch s.Type {
	case module.Table:
		t := module.TableData{Columns: s.Table.Columns}
		for _, row := range s.Table.Rows {
			parts := make([]string, len(row))
			for i, c := range row {
				parts[i] = c.Text
			}
			if f.match(strings.Join(parts, " ")) {
				t.Rows = append(t.Rows, row)
			}
		}
		s.Table = t
	case module.LogStream:
		var logs []module.LogLine
		for _, l := range s.Logs {
			if f.match(l.Source + " " + l.Text) {
				logs = append(logs, l)
			}
		}
		s.Logs = logs
	case module.Stat:
		var items []module.KV
		for _, kv := range s.Stat.Items {
			if f.match(kv.Key + " " + kv.Value) {
				items = append(items, kv)
			}
		}
		s.Stat = module.StatData{Items: items}
	}
	return s
}

// empty reports whether a filtered snapshot has nothing left to draw.
func (f filter) empty(s core.WidgetSnapshot) bool {
	if !f.active() {
		return false
	}
	switch s.Type {
	case module.Table:
		return len(s.Table.Rows) == 0
	case module.LogStream:
		return len(s.Logs) == 0
	case module.Stat:
		return len(s.Stat.Items) == 0
	}
	return false
}

// prompt is the input line at the bottom: `/` for a filter, later `:` for commands.
type prompt struct {
	kind rune
	buf  []rune
	id   string // the widget a filter belongs to
}
