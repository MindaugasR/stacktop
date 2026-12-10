package nginx

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/webflow"
	"github.com/MindaugasR/stacktop/pkg/module"
)

const (
	recentCap     = 100 // rows kept for the requests table
	slowWindow    = 5 * time.Minute
	slowCap       = 2000 // entries kept for the slowest table
	slowRows      = 15
	statWindow    = 60 // seconds covered by the status widget
	parseProbeMax = 20 // lines inspected before warning about a wrong log_format
)

type bucket struct { // one second of traffic
	n, c2, c3, c4, c5 int
	static            int // requests for static files
	durSum, durMax    time.Duration
	durN              int
}

type recent struct {
	at       time.Time
	e        entry
	duration time.Duration
	hasDur   bool
}

// aggregator turns parsed log lines into widget data. It is driven by a single
// goroutine (run), so it needs no locking; add and tick are also called
// directly by tests.
type aggregator struct {
	rt     module.Runtime
	format *logFormat
	show   map[string]bool

	ignore    []string
	slowAfter time.Duration

	cur     bucket
	total   int // all requests since start
	lastTot int
	lastAt  time.Time
	window  [statWindow]bucket
	wpos    int
	wfilled int

	recent []recent // newest last
	slow   []recent
	dirty  bool

	probed, probeFail int
	warned            bool
}

func newAggregator(rt module.Runtime, f *logFormat, widgets []string) *aggregator {
	a := &aggregator{
		rt: rt, format: f, show: map[string]bool{},
		ignore:    rt.Config.Strings("ignore_paths"),
		slowAfter: rt.Config.Duration("slow_threshold", time.Second),
	}
	for _, w := range widgets {
		a.show[w] = true
	}
	a.lastAt = rt.Services.Clock().Now()
	return a
}

func (a *aggregator) run(ctx context.Context, lines <-chan module.Line, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case l, ok := <-lines:
			if !ok {
				return
			}
			a.add(l.Text, l.Time)
		case <-t.C:
			a.tick(a.rt.Services.Clock().Now())
		}
	}
}

func (a *aggregator) ignored(p string) bool {
	for _, pat := range a.ignore {
		if pat == p {
			return true
		}
		if strings.HasSuffix(pat, "*") && strings.HasPrefix(p, strings.TrimSuffix(pat, "*")) {
			return true
		}
		if ok, _ := path.Match(pat, p); ok {
			return true
		}
	}
	return false
}

// add handles one log line.
func (a *aggregator) add(line string, read time.Time) {
	e, ok := a.format.parse(line)
	if a.probed < parseProbeMax {
		a.probed++
		if !ok {
			a.probeFail++
		}
		if a.probed == parseProbeMax && a.probeFail*2 > a.probed && !a.warned {
			a.warned = true
			a.rt.Emit.Status(module.ModuleStatus{State: module.Warn,
				Message: "log lines do not match log_format; set modules.nginx.log_format"})
		}
	}
	if !ok || a.ignored(e.path) {
		return
	}
	if e.time.IsZero() {
		e.time = read
	}
	a.total++
	a.cur.n++
	if webflow.IsStatic(e.path) {
		a.cur.static++
	}
	switch {
	case e.status >= 500:
		a.cur.c5++
	case e.status >= 400:
		a.cur.c4++
	case e.status >= 300:
		a.cur.c3++
	case e.status >= 200:
		a.cur.c2++
	}
	if e.hasDur {
		a.cur.durSum += e.duration
		a.cur.durN++
		a.cur.durMax = max(a.cur.durMax, e.duration)
	}
	r := recent{at: read, e: e, duration: e.duration, hasDur: e.hasDur}
	a.recent = append(a.recent, r)
	if len(a.recent) > recentCap {
		a.recent = slices.Delete(a.recent, 0, len(a.recent)-recentCap)
	}
	if e.hasDur {
		a.slow = append(a.slow, r)
		if len(a.slow) > slowCap {
			a.slow = slices.Delete(a.slow, 0, len(a.slow)-slowCap)
		}
	}
	a.dirty = true
}

// tick closes the current second, rotates the status window and emits.
func (a *aggregator) tick(now time.Time) {
	secs := now.Sub(a.lastAt).Seconds()
	if secs <= 0 {
		secs = 1
	}
	rate := float64(a.total-a.lastTot) / secs
	a.lastTot, a.lastAt = a.total, now

	a.window[a.wpos] = a.cur
	a.wpos = (a.wpos + 1) % statWindow
	a.wfilled = min(a.wfilled+1, statWindow)
	a.cur = bucket{}

	if a.show["nginx.traffic"] {
		a.rt.Emit.Emit("nginx.traffic", module.SparklineData{
			Label: fmt.Sprintf("%.1f req/s", rate), Point: rate, Unit: "req/s",
		})
	}
	if a.show["nginx.status"] {
		a.rt.Emit.Emit("nginx.status", a.statusData())
	}
	if a.show["nginx.flow"] {
		a.rt.Emit.Emit("nginx.flow", a.flowData())
	}
	if a.dirty {
		a.dirty = false
		if a.show["nginx.requests"] {
			a.rt.Emit.Emit("nginx.requests", a.requestsTable())
		}
		if a.show["nginx.slowest"] {
			a.rt.Emit.Emit("nginx.slowest", a.slowestTable(now))
		}
	}
}

func (a *aggregator) statusData() module.StatData {
	var sum bucket
	for i := range a.wfilled {
		b := a.window[i]
		sum.n += b.n
		sum.c2 += b.c2
		sum.c3 += b.c3
		sum.c4 += b.c4
		sum.c5 += b.c5
		sum.durSum += b.durSum
		sum.durN += b.durN
		sum.durMax = max(sum.durMax, b.durMax)
	}
	sev := func(n int, s module.Severity) module.Severity {
		if n > 0 {
			return s
		}
		return module.SevNone
	}
	items := []module.KV{
		{Key: "requests", Value: fmt.Sprint(sum.n)},
		{Key: "2xx", Value: fmt.Sprint(sum.c2)},
		{Key: "3xx", Value: fmt.Sprint(sum.c3)},
		{Key: "4xx", Value: fmt.Sprint(sum.c4), Severity: sev(sum.c4, module.SevWarn)},
		{Key: "5xx", Value: fmt.Sprint(sum.c5), Severity: sev(sum.c5, module.SevError)},
	}
	if a.format.hasRequestTime && sum.durN > 0 {
		avg := sum.durSum / time.Duration(sum.durN)
		items = append(items,
			module.KV{Key: "avg", Value: formatMs(avg)},
			module.KV{Key: "max", Value: formatMs(sum.durMax), Severity: a.durSeverity(sum.durMax)},
		)
	}
	return module.StatData{Items: items}
}

// flowData is nginx's part of the traffic map, from the last minute.
func (a *aggregator) flowData() module.FlowData {
	var sum bucket
	for i := range a.wfilled {
		b := a.window[i]
		sum.n += b.n
		sum.c2 += b.c2
		sum.c3 += b.c3
		sum.c4 += b.c4
		sum.c5 += b.c5
		sum.static += b.static
		sum.durSum += b.durSum
		sum.durN += b.durN
	}
	secs := float64(max(a.wfilled, 1))
	t := webflow.Traffic{Node: "nginx", Total: float64(sum.n) / secs, C2: float64(sum.c2) / secs, C3: float64(sum.c3) / secs,
		C4: float64(sum.c4) / secs, C5: float64(sum.c5) / secs, Static: float64(sum.static) / secs, AvgMs: -1,
		Upstreams: decodeUpstreams(a.rt.Config.String("upstreams", ""))}
	if a.format.hasRequestTime && sum.durN > 0 {
		t.AvgMs = float64(sum.durSum.Milliseconds()) / float64(sum.durN)
	}
	return webflow.Build(t)
}

func (a *aggregator) durSeverity(d time.Duration) module.Severity {
	if d >= a.slowAfter {
		return module.SevWarn
	}
	return module.SevNone
}

func formatMs(d time.Duration) string { return fmt.Sprintf("%d ms", d.Milliseconds()) }

func statusSeverity(s int) module.Severity {
	switch {
	case s >= 500:
		return module.SevError
	case s >= 400:
		return module.SevWarn
	}
	return module.SevNone
}

func (a *aggregator) row(r recent) []module.Cell {
	cells := []module.Cell{
		{Text: r.e.time.Local().Format("15:04:05")},
		{Text: fmt.Sprint(r.e.status), Severity: statusSeverity(r.e.status)},
		{Text: r.e.method},
		{Text: r.e.path},
	}
	if a.format.hasRequestTime {
		c := module.Cell{Text: "-"}
		if r.hasDur {
			c = module.Cell{Text: fmt.Sprint(r.duration.Milliseconds()), Severity: a.durSeverity(r.duration)}
		}
		cells = append(cells, c)
	}
	return cells
}

func (a *aggregator) columns() []module.Column {
	cols := []module.Column{{Title: "time"}, {Title: "status", Align: module.AlignRight}, {Title: "method"}, {Title: "path"}}
	if a.format.hasRequestTime {
		cols = append(cols, module.Column{Title: "ms", Align: module.AlignRight})
	}
	return cols
}

// requestsTable lists the latest requests, newest first.
func (a *aggregator) requestsTable() module.TableData {
	td := module.TableData{Columns: a.columns()}
	for i := len(a.recent) - 1; i >= 0; i-- {
		td.Rows = append(td.Rows, a.row(a.recent[i]))
	}
	return td
}

// slowestTable lists the slowest requests seen in the last slowWindow.
func (a *aggregator) slowestTable(now time.Time) module.TableData {
	var in []recent
	for _, r := range a.slow {
		if now.Sub(r.at) <= slowWindow {
			in = append(in, r)
		}
	}
	sort.SliceStable(in, func(i, j int) bool { return in[i].duration > in[j].duration })
	if len(in) > slowRows {
		in = in[:slowRows]
	}
	td := module.TableData{Columns: a.columns()}
	for _, r := range in {
		td.Rows = append(td.Rows, a.row(r))
	}
	return td
}
