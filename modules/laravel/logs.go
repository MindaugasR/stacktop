package laravel

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// A Monolog line starts with [2026-12-09 10:14:02] production.ERROR: ... and an
// exception continues over many lines (the stack trace).
var headerRe = regexp.MustCompile(`^\[(\d{4}-\d\d-\d\d[ T]\d\d:\d\d:\d\d(?:\.\d+)?(?:[+-]\d\d:\d\d|Z)?)\] ([\w.-]+)\.([A-Za-z]+): (.*)$`)

// exceptionRe finds `[object] (Illuminate\Database\QueryException(code: 23000): message at /app/x.php:12)`.
var exceptionRe = regexp.MustCompile(`\[object\] \(([\w\\]+)(?:\(code: -?\d+\))?: (.*?) at (/[^\s:]+:\d+)\)`)

type entry struct {
	Time    time.Time
	Env     string
	Level   string
	Message string // first line of the message, without the JSON context (what exceptions are grouped by)
	Context string // the JSON context Monolog appended: {"url":...} {"uid":...}
	Class   string // exception class, when there is one
	Where   string // file:line of the exception
	Lines   int    // continuation lines (stack trace)
}

// text is what the log widget shows: the exception's class and location are
// worth more than "Server Error".
func (e *entry) text() string {
	t := e.Message
	if e.Context != "" && e.Class == "" {
		t += " " + e.Context // a plain message keeps its context: that is where the data is
	}
	if e.Class != "" {
		short := e.Class[strings.LastIndexByte(e.Class, '\\')+1:]
		t = short + ": " + e.Message
		if e.Where != "" {
			t += " at " + e.Where
		}
	}
	if e.Lines > 0 {
		t += fmt.Sprintf("  (+%d trace lines)", e.Lines)
	}
	return t
}

func levelOf(s string) module.Level {
	switch strings.ToLower(s) {
	case "debug":
		return module.LevelDebug
	case "info", "notice":
		return module.LevelInfo
	case "warning":
		return module.LevelWarn
	case "error", "critical", "alert", "emergency":
		return module.LevelError
	}
	return module.LevelUnknown
}

// levelRank orders levels for "error or worse" checks.
func levelRank(s string) int {
	switch strings.ToLower(s) {
	case "debug":
		return 0
	case "info":
		return 1
	case "notice":
		return 2
	case "warning":
		return 3
	case "error":
		return 4
	case "critical":
		return 5
	case "alert":
		return 6
	case "emergency":
		return 7
	}
	return 1
}

// assembler joins continuation lines to the entry they belong to. An entry is
// complete when the next header arrives, or when flush is called after the
// writer went quiet.
type assembler struct {
	cur *entry
	loc *time.Location
}

// feed adds one line and returns the entry it completed, if any.
func (a *assembler) feed(line string) *entry {
	if m := headerRe.FindStringSubmatch(line); m != nil {
		done := a.cur
		e := &entry{Env: m[2], Level: strings.ToLower(m[3]), Message: m[4]}
		e.Time = parseTime(m[1], a.loc)
		a.cur = e
		return finish(done)
	}
	if a.cur == nil {
		return nil // a stray continuation before any header
	}
	a.cur.Lines++
	if a.cur.Class == "" {
		if m := exceptionRe.FindStringSubmatch(line); m != nil {
			a.cur.Class, a.cur.Where = unescape(m[1]), m[3]
			if a.cur.Message == "" || a.cur.Message == m[2] {
				a.cur.Message = m[2]
			}
		}
	}
	return nil
}

// The exception also sits inside the header line's JSON context: look there too.
func finish(e *entry) *entry {
	if e == nil {
		return nil
	}
	if e.Class == "" {
		if m := exceptionRe.FindStringSubmatch(e.Message); m != nil {
			e.Class, e.Where = unescape(m[1]), m[3]
			if i := strings.Index(e.Message, ` {"exception"`); i > 0 {
				e.Message = e.Message[:i]
			}
		}
	}
	// The context blob is kept apart: it must not make every message unique when grouping.
	if i := strings.Index(e.Message, " {\""); i > 0 && e.Class == "" {
		e.Message, e.Context = e.Message[:i], strings.TrimSpace(e.Message[i:])
	}
	e.Message = strings.TrimSpace(e.Message)
	return e
}

// flush completes the pending entry (the log went quiet).
func (a *assembler) flush() *entry {
	done := a.cur
	a.cur = nil
	return finish(done)
}

func parseTime(s string, loc *time.Location) time.Time {
	s = strings.Replace(s, "T", " ", 1)
	for _, layout := range []string{"2006-01-02 15:04:05.999999-07:00", "2006-01-02 15:04:05.999999Z07:00", "2006-01-02 15:04:05.999999", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t
		}
	}
	return time.Time{}
}

// ---- aggregation for the exceptions / levels / errors widgets ----

const (
	windowDefault = time.Hour
	maxKept       = 20000
)

var (
	numRe   = regexp.MustCompile(`\b\d+\b`)
	uuidRe  = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	hexRe   = regexp.MustCompile(`\b[0-9a-f]{16,}\b`)
	quoteRe = regexp.MustCompile(`'[^']*'`)
)

// groupKey folds quoted values, ids, numbers and uuids so "User 12 not found" and "User 98
// not found" count as one problem.
func groupKey(e *entry) string {
	m := e.Message
	if e.Class != "" {
		m = e.Class + ": " + m
	}
	m = quoteRe.ReplaceAllString(m, "'?'")
	m = uuidRe.ReplaceAllString(m, "{uuid}")
	m = hexRe.ReplaceAllString(m, "{hex}")
	m = numRe.ReplaceAllString(m, "{n}")
	return strings.ToLower(e.Level) + "|" + m
}

type seen struct {
	at  time.Time
	key string
	e   *entry
}

type stats struct {
	window time.Duration
	kept   []seen
}

func (s *stats) add(e *entry) {
	s.kept = append(s.kept, seen{at: e.Time, key: groupKey(e), e: e})
	if len(s.kept) > maxKept {
		s.kept = s.kept[len(s.kept)-maxKept:]
	}
}

// within returns the entries inside the window ending at now. Entries stamped
// in the future (a wrong timezone) are kept rather than silently dropped.
func (s *stats) within(now time.Time) []seen {
	cut := now.Add(-s.window)
	i := sort.Search(len(s.kept), func(i int) bool { return !s.kept[i].at.Before(cut) })
	if i > 0 {
		s.kept = s.kept[i:]
	}
	return s.kept
}

func (s *stats) levels(now time.Time) module.StatData {
	count := map[string]int{}
	for _, k := range s.within(now) {
		count[k.e.Level]++
	}
	var items []module.KV
	for _, lv := range []string{"emergency", "alert", "critical", "error", "warning", "notice", "info", "debug"} {
		n := count[lv]
		if n == 0 && lv != "error" && lv != "warning" && lv != "info" {
			continue // only the levels worth seeing at zero
		}
		kv := module.KV{Key: lv, Value: fmt.Sprint(n)}
		if n > 0 {
			switch {
			case levelRank(lv) >= 4:
				kv.Severity = module.SevError
			case levelRank(lv) == 3:
				kv.Severity = module.SevWarn
			}
		}
		items = append(items, kv)
	}
	return module.StatData{Items: items}
}

// errorsSince counts entries of level error or worse newer than cut.
func (s *stats) errorsSince(cut time.Time) int {
	n := 0
	for i := len(s.kept) - 1; i >= 0; i-- {
		if s.kept[i].at.Before(cut) {
			break
		}
		if levelRank(s.kept[i].e.Level) >= 4 {
			n++
		}
	}
	return n
}

func (s *stats) exceptions(now time.Time, limit int, minRank int) module.TableData {
	type grp struct {
		count int
		last  time.Time
		e     *entry
		key   string
	}
	groups := map[string]*grp{}
	for _, k := range s.within(now) {
		if levelRank(k.e.Level) < minRank {
			continue
		}
		g := groups[k.key]
		if g == nil {
			g = &grp{key: k.key}
			groups[k.key] = g
		}
		g.count++
		if !k.at.Before(g.last) {
			g.last, g.e = k.at, k.e
		}
	}
	list := make([]*grp, 0, len(groups))
	for _, g := range groups {
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		return list[i].last.After(list[j].last)
	})
	t := module.TableData{Columns: []module.Column{{Title: "LEVEL"}, {Title: "COUNT", Align: module.AlignRight}, {Title: "LAST", Align: module.AlignRight}, {Title: "WHAT"}}}
	for i, g := range list {
		if i >= limit {
			break
		}
		sev := module.SevWarn
		if levelRank(g.e.Level) >= 4 {
			sev = module.SevError
		}
		ago := ""
		if !g.last.IsZero() {
			ago = shortAgo(now.Sub(g.last))
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: g.e.Level, Severity: sev}, {Text: fmt.Sprint(g.count)}, {Text: ago}, {Text: g.e.text()}})
	}
	return t
}

func shortAgo(d time.Duration) string {
	switch {
	case d < 0:
		return "now"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// unescape turns the JSON-escaped namespace separators (\\) back into single ones.
func unescape(class string) string { return strings.ReplaceAll(class, `\\`, `\`) }
