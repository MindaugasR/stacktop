package phpfpm

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

const (
	topWindow = 5 * time.Minute
	topMax    = 50000 // entries kept; the oldest go first on a very busy pool
	topRows   = 20
)

var (
	topReqRe = regexp.MustCompile(`"([A-Z]+) (\S+)(?: [^"]*)?"\s+(\d{3})`)
	topMsRe  = regexp.MustCompile(`\s(\d+(?:\.\d+)?)\s*ms\b`)
	idSegRe  = regexp.MustCompile(`^(\d+|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|[0-9a-fA-F]{24,})$`)
)

type topEntry struct {
	at     time.Time
	key    string
	status int
	ms     float64 // -1 when the log format has no duration
}

// topAgg counts access-log lines of the last few minutes by path.
type topAgg struct {
	mu      sync.Mutex
	entries []topEntry
}

func (a *topAgg) reset() {
	a.mu.Lock()
	a.entries = nil
	a.mu.Unlock()
}

// normalizePath drops the query string and folds numeric, uuid and long hex
// path segments into {id}, so /users/1 and /users/2 are one row.
func normalizePath(p string) string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if idSegRe.MatchString(s) {
			segs[i] = "{id}"
		}
	}
	return strings.Join(segs, "/")
}

// add parses one access-log line; lines that are not requests are ignored.
func (a *topAgg) add(line string) {
	m := topReqRe.FindStringSubmatch(line)
	if m == nil {
		return
	}
	status, _ := strconv.Atoi(m[3])
	e := topEntry{at: time.Now(), key: m[1] + " " + normalizePath(m[2]), status: status, ms: -1}
	if d := topMsRe.FindStringSubmatch(line); d != nil {
		e.ms, _ = strconv.ParseFloat(d[1], 64)
	}
	a.mu.Lock()
	a.entries = append(a.entries, e)
	if len(a.entries) > topMax {
		a.entries = a.entries[len(a.entries)-topMax:]
	}
	a.mu.Unlock()
}

// table summarises the window: busiest by total time when durations are
// logged (what costs the most), else by count.
func (a *topAgg) table(now time.Time) module.TableData {
	a.mu.Lock()
	cut := 0
	for cut < len(a.entries) && now.Sub(a.entries[cut].at) > topWindow {
		cut++
	}
	a.entries = a.entries[cut:]
	type row struct {
		key        string
		n, errs    int
		total, max float64
		timed      int
	}
	rows := map[string]*row{}
	for _, e := range a.entries {
		r := rows[e.key]
		if r == nil {
			r = &row{key: e.key}
			rows[e.key] = r
		}
		r.n++
		if e.status >= 500 {
			r.errs++
		}
		if e.ms >= 0 {
			r.timed++
			r.total += e.ms
			r.max = max(r.max, e.ms)
		}
	}
	a.mu.Unlock()
	list := make([]*row, 0, len(rows))
	anyTimed := false
	for _, r := range rows {
		list = append(list, r)
		anyTimed = anyTimed || r.timed > 0
	}
	sort.Slice(list, func(i, j int) bool {
		if anyTimed && list[i].total != list[j].total {
			return list[i].total > list[j].total
		}
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].key < list[j].key
	})
	td := module.TableData{Columns: []module.Column{{Title: "REQUEST"}, {Title: "COUNT", Align: module.AlignRight},
		{Title: "AVG", Align: module.AlignRight}, {Title: "MAX", Align: module.AlignRight}, {Title: "5XX", Align: module.AlignRight}}}
	if len(list) > topRows {
		list = list[:topRows]
	}
	for _, r := range list {
		avg, mx := "-", "-"
		sev := module.SevNone
		if r.timed > 0 {
			avgMs := r.total / float64(r.timed)
			avg, mx = fmtMs(avgMs), fmtMs(r.max)
			if avgMs > 1000 {
				sev = module.SevWarn
			}
		}
		errSev := module.SevNone
		if r.errs > 0 {
			errSev = module.SevError
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: r.key}, {Text: fmt.Sprint(r.n)}, {Text: avg, Severity: sev},
			{Text: mx}, {Text: fmt.Sprint(r.errs), Severity: errSev}})
	}
	return td
}

func fmtMs(ms float64) string {
	if ms >= 1000 {
		return fmt.Sprintf("%.1fs", ms/1000)
	}
	return fmt.Sprintf("%.0fms", ms)
}
