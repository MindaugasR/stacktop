// Package weblog turns parsed access-log entries into the widgets every web
// server module offers: the latest requests, requests and bytes per second,
// status classes and exact codes, the slowest requests, the busiest paths and
// the busiest clients. A module supplies only the parser for its log format.
package weblog

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/webflow"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// Entry is one request from an access log.
type Entry struct {
	Time     time.Time
	Status   int
	Method   string
	Path     string
	Remote   string
	Bytes    int64
	Duration time.Duration
	HasDur   bool
}

// Widget suffixes, appended to the module's prefix: "apache" + SuffixRequests = "apache.requests".
const (
	SuffixRequests  = ".requests"
	SuffixTraffic   = ".traffic"
	SuffixBandwidth = ".bandwidth"
	SuffixStatus    = ".status"
	SuffixCodes     = ".codes"
	SuffixSlowest   = ".slowest"
	SuffixTop       = ".top"
	SuffixClients   = ".clients"
	// SuffixFlow is this server's part of the traffic map.
	SuffixFlow = ".flow"
)

// Suffixes lists every widget the aggregator can fill.
var Suffixes = []string{SuffixRequests, SuffixTraffic, SuffixBandwidth, SuffixStatus, SuffixCodes, SuffixSlowest, SuffixTop, SuffixClients, SuffixFlow}

// Options configure an Aggregator.
type Options struct {
	Prefix    string
	Widgets   []string // the module's visible widget ids
	Parse     func(line string) (Entry, bool)
	Runtime   module.Runtime
	SetupHint string // shown when lines do not parse: "set modules.apache.log_format"
	// Upstreams are where the server passes dynamic requests on to, when known:
	// the traffic map draws a link to each.
	Upstreams []webflow.Upstream
}

const (
	recentCap     = 100
	slowWindow    = 5 * time.Minute
	slowCap       = 2000
	slowRows      = 15
	statWindow    = 60
	topWindow     = 5 * time.Minute
	topCap        = 50000
	topRows       = 20
	parseProbeMax = 20
)

type bucket struct {
	n, c2, c3, c4, c5 int
	static            int // requests for static files
	bytes             int64
	durSum, durMax    time.Duration
	durN              int
}

type record struct {
	at time.Time
	e  Entry
}

// Aggregator is driven by one goroutine (Run); Add and Tick are also called by tests.
type Aggregator struct {
	o         Options
	show      map[string]bool
	ignore    []string
	slowAfter time.Duration
	clock     func() time.Time

	cur      bucket
	total    int
	lastTot  int
	lastAt   time.Time
	window   [statWindow]bucket
	wpos     int
	wfilled  int
	seenDur  bool
	recent   []record
	slow     []record
	top      []record
	dirty    bool
	probed   int
	probeBad int
	warned   bool
}

// New builds an aggregator. Config keys read from the module's section:
// ignore_paths and slow_threshold.
func New(o Options) *Aggregator {
	a := &Aggregator{
		o: o, show: map[string]bool{},
		ignore:    o.Runtime.Config.Strings("ignore_paths"),
		slowAfter: o.Runtime.Config.Duration("slow_threshold", time.Second),
		clock:     o.Runtime.Services.Clock().Now,
	}
	for _, w := range o.Widgets {
		a.show[w] = true
	}
	a.lastAt = a.clock()
	return a
}

// WantsAny reports whether any aggregator widget of the prefix is visible.
func WantsAny(prefix string, widgets []string) bool {
	for _, s := range Suffixes {
		if slices.Contains(widgets, prefix+s) {
			return true
		}
	}
	return false
}

// Run reads lines until ctx ends, emitting every `every`.
func (a *Aggregator) Run(ctx context.Context, lines <-chan module.Line, every time.Duration) {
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
			a.Add(l.Text, l.Time)
		case <-t.C:
			a.Tick(a.clock())
		}
	}
}

func (a *Aggregator) ignored(p string) bool {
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

// Add handles one log line.
func (a *Aggregator) Add(line string, read time.Time) {
	e, ok := a.o.Parse(line)
	if a.probed < parseProbeMax {
		a.probed++
		if !ok {
			a.probeBad++
		}
		if a.probed == parseProbeMax && a.probeBad*2 > a.probed && !a.warned {
			a.warned = true
			a.o.Runtime.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "log lines do not match the log format; " + a.o.SetupHint})
		}
	}
	if !ok || a.ignored(e.Path) {
		return
	}
	if e.Time.IsZero() {
		e.Time = read
	}
	a.total++
	a.cur.n++
	a.cur.bytes += e.Bytes
	if webflow.IsStatic(e.Path) {
		a.cur.static++
	}
	switch {
	case e.Status >= 500:
		a.cur.c5++
	case e.Status >= 400:
		a.cur.c4++
	case e.Status >= 300:
		a.cur.c3++
	case e.Status >= 200:
		a.cur.c2++
	}
	if e.HasDur {
		a.seenDur = true
		a.cur.durSum += e.Duration
		a.cur.durN++
		a.cur.durMax = max(a.cur.durMax, e.Duration)
	}
	r := record{at: read, e: e}
	a.recent = append(a.recent, r)
	if len(a.recent) > recentCap {
		a.recent = slices.Delete(a.recent, 0, len(a.recent)-recentCap)
	}
	if e.HasDur {
		a.slow = append(a.slow, r)
		if len(a.slow) > slowCap {
			a.slow = slices.Delete(a.slow, 0, len(a.slow)-slowCap)
		}
	}
	a.top = append(a.top, r)
	if len(a.top) > topCap {
		a.top = slices.Delete(a.top, 0, len(a.top)-topCap)
	}
	a.dirty = true
}

func (a *Aggregator) emit(suffix string, d module.WidgetData) {
	if id := a.o.Prefix + suffix; a.show[id] {
		a.o.Runtime.Emit.Emit(id, d)
	}
}

func (a *Aggregator) shown(suffix string) bool { return a.show[a.o.Prefix+suffix] }

// Tick closes the current second, rotates the status window and emits.
func (a *Aggregator) Tick(now time.Time) {
	secs := now.Sub(a.lastAt).Seconds()
	if secs <= 0 {
		secs = 1
	}
	rate := float64(a.total-a.lastTot) / secs
	bps := float64(a.cur.bytes) / secs
	a.lastTot, a.lastAt = a.total, now
	a.window[a.wpos] = a.cur
	a.wpos = (a.wpos + 1) % statWindow
	a.wfilled = min(a.wfilled+1, statWindow)
	a.cur = bucket{}

	a.emit(SuffixTraffic, module.SparklineData{Label: fmt.Sprintf("%.1f req/s", rate), Point: rate, Unit: "req/s"})
	a.emit(SuffixBandwidth, module.SparklineData{Label: formatBytes(bps) + "/s", Point: bps, Unit: "B/s"})
	if a.shown(SuffixStatus) {
		a.emit(SuffixStatus, a.statusData())
	}
	if a.shown(SuffixFlow) {
		a.emit(SuffixFlow, a.flowData())
	}
	if !a.dirty {
		return
	}
	a.dirty = false
	a.emit(SuffixRequests, a.requestsTable())
	if a.shown(SuffixSlowest) {
		a.emit(SuffixSlowest, a.slowestTable(now))
	}
	if a.shown(SuffixCodes) {
		a.emit(SuffixCodes, a.codesTable(now))
	}
	if a.shown(SuffixTop) {
		a.emit(SuffixTop, a.topTable(now))
	}
	if a.shown(SuffixClients) {
		a.emit(SuffixClients, a.clientsTable(now))
	}
}

// flowData is this server's part of the traffic map, from the last minute.
func (a *Aggregator) flowData() module.FlowData {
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
	t := webflow.Traffic{Node: a.o.Prefix, Total: float64(sum.n) / secs, C2: float64(sum.c2) / secs, C3: float64(sum.c3) / secs,
		C4: float64(sum.c4) / secs, C5: float64(sum.c5) / secs, Static: float64(sum.static) / secs, AvgMs: -1, Upstreams: a.o.Upstreams}
	if a.seenDur && sum.durN > 0 {
		t.AvgMs = float64(sum.durSum.Milliseconds()) / float64(sum.durN)
	}
	return webflow.Build(t)
}

func sev(n int, s module.Severity) module.Severity {
	if n > 0 {
		return s
	}
	return module.SevNone
}

func (a *Aggregator) statusData() module.StatData {
	var sum bucket
	for i := range a.wfilled {
		b := a.window[i]
		sum.n += b.n
		sum.c2 += b.c2
		sum.c3 += b.c3
		sum.c4 += b.c4
		sum.c5 += b.c5
		sum.bytes += b.bytes
		sum.durSum += b.durSum
		sum.durN += b.durN
		sum.durMax = max(sum.durMax, b.durMax)
	}
	items := []module.KV{
		{Key: "requests", Value: fmt.Sprint(sum.n)},
		{Key: "2xx", Value: fmt.Sprint(sum.c2)},
		{Key: "3xx", Value: fmt.Sprint(sum.c3)},
		{Key: "4xx", Value: fmt.Sprint(sum.c4), Severity: sev(sum.c4, module.SevWarn)},
		{Key: "5xx", Value: fmt.Sprint(sum.c5), Severity: sev(sum.c5, module.SevError)},
		{Key: "sent", Value: formatBytes(float64(sum.bytes))},
	}
	if a.seenDur && sum.durN > 0 {
		sevMax := module.SevNone
		if sum.durMax >= a.slowAfter {
			sevMax = module.SevWarn
		}
		items = append(items,
			module.KV{Key: "avg", Value: ms(sum.durSum / time.Duration(sum.durN))},
			module.KV{Key: "max", Value: ms(sum.durMax), Severity: sevMax})
	}
	return module.StatData{Items: items}
}

func ms(d time.Duration) string { return fmt.Sprintf("%d ms", d.Milliseconds()) }

func formatBytes(v float64) string { return module.FormatBytes(v) }

func statusSeverity(s int) module.Severity {
	switch {
	case s >= 500:
		return module.SevError
	case s >= 400:
		return module.SevWarn
	}
	return module.SevNone
}

func (a *Aggregator) cols() []module.Column {
	c := []module.Column{{Title: "time"}, {Title: "status", Align: module.AlignRight}, {Title: "method"}, {Title: "path"}}
	if a.seenDur {
		c = append(c, module.Column{Title: "ms", Align: module.AlignRight})
	}
	return c
}

func (a *Aggregator) row(r record) []module.Cell {
	cells := []module.Cell{{Text: r.e.Time.Local().Format("15:04:05")}, {Text: fmt.Sprint(r.e.Status), Severity: statusSeverity(r.e.Status)},
		{Text: r.e.Method}, {Text: r.e.Path}}
	if a.seenDur {
		c := module.Cell{Text: "-"}
		if r.e.HasDur {
			c = module.Cell{Text: fmt.Sprint(r.e.Duration.Milliseconds())}
			if r.e.Duration >= a.slowAfter {
				c.Severity = module.SevWarn
			}
		}
		cells = append(cells, c)
	}
	return cells
}

func (a *Aggregator) requestsTable() module.TableData {
	td := module.TableData{Columns: a.cols()}
	for i := len(a.recent) - 1; i >= 0; i-- {
		td.Rows = append(td.Rows, a.row(a.recent[i]))
	}
	return td
}

func (a *Aggregator) slowestTable(now time.Time) module.TableData {
	var in []record
	for _, r := range a.slow {
		if now.Sub(r.at) <= slowWindow {
			in = append(in, r)
		}
	}
	sort.SliceStable(in, func(i, j int) bool { return in[i].e.Duration > in[j].e.Duration })
	if len(in) > slowRows {
		in = in[:slowRows]
	}
	td := module.TableData{Columns: a.cols()}
	for _, r := range in {
		td.Rows = append(td.Rows, a.row(r))
	}
	return td
}

// window returns the records of the last topWindow.
func (a *Aggregator) windowed(now time.Time) []record {
	i := sort.Search(len(a.top), func(i int) bool { return now.Sub(a.top[i].at) <= topWindow })
	return a.top[i:]
}

func (a *Aggregator) codesTable(now time.Time) module.TableData {
	counts := map[int]int{}
	for _, r := range a.windowed(now) {
		counts[r.e.Status]++
	}
	var codes []int
	for c := range counts {
		codes = append(codes, c)
	}
	sort.Ints(codes)
	td := module.TableData{Columns: []module.Column{{Title: "STATUS", Align: module.AlignRight}, {Title: "COUNT", Align: module.AlignRight}}}
	for _, c := range codes {
		td.Rows = append(td.Rows, []module.Cell{{Text: fmt.Sprint(c), Severity: statusSeverity(c)}, {Text: fmt.Sprint(counts[c])}})
	}
	if len(td.Rows) == 0 {
		td.Rows = [][]module.Cell{{{Text: "no requests yet"}, {}}}
	}
	return td
}

var idSegRe = regexp.MustCompile(`^(\d+|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|[0-9a-fA-F]{24,})$`)

// NormalizePath drops the query string and folds numeric, uuid and long hex
// segments into {id}, so /users/1 and /users/2 are one row.
func NormalizePath(p string) string {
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

type agg struct {
	key       string
	n, e5     int
	dur       time.Duration
	durN      int
	bytes     int64
	status4xx int
}

func (a *Aggregator) topTable(now time.Time) module.TableData {
	m := map[string]*agg{}
	for _, r := range a.windowed(now) {
		k := r.e.Method + " " + NormalizePath(r.e.Path)
		g := m[k]
		if g == nil {
			g = &agg{key: k}
			m[k] = g
		}
		g.n++
		if r.e.Status >= 500 {
			g.e5++
		}
		if r.e.HasDur {
			g.dur += r.e.Duration
			g.durN++
		}
	}
	rows := make([]*agg, 0, len(m))
	for _, g := range m {
		rows = append(rows, g)
	}
	sort.Slice(rows, func(i, j int) bool {
		// busiest by total time when there are durations, else by count
		ti, tj := rows[i].dur, rows[j].dur
		if a.seenDur && ti != tj {
			return ti > tj
		}
		if rows[i].n != rows[j].n {
			return rows[i].n > rows[j].n
		}
		return rows[i].key < rows[j].key
	})
	if len(rows) > topRows {
		rows = rows[:topRows]
	}
	cols := []module.Column{{Title: "REQUEST"}, {Title: "COUNT", Align: module.AlignRight}}
	if a.seenDur {
		cols = append(cols, module.Column{Title: "AVG ms", Align: module.AlignRight}, module.Column{Title: "TOTAL", Align: module.AlignRight})
	}
	cols = append(cols, module.Column{Title: "5xx", Align: module.AlignRight})
	td := module.TableData{Columns: cols}
	for _, g := range rows {
		row := []module.Cell{{Text: g.key}, {Text: fmt.Sprint(g.n)}}
		if a.seenDur {
			avg := "-"
			if g.durN > 0 {
				avg = fmt.Sprint((g.dur / time.Duration(g.durN)).Milliseconds())
			}
			row = append(row, module.Cell{Text: avg}, module.Cell{Text: g.dur.Round(time.Millisecond).String()})
		}
		row = append(row, module.Cell{Text: fmt.Sprint(g.e5), Severity: sev(g.e5, module.SevError)})
		td.Rows = append(td.Rows, row)
	}
	if len(td.Rows) == 0 {
		td.Rows = [][]module.Cell{{{Text: "no requests yet"}}}
	}
	return td
}

func (a *Aggregator) clientsTable(now time.Time) module.TableData {
	m := map[string]*agg{}
	for _, r := range a.windowed(now) {
		k := r.e.Remote
		if k == "" {
			continue
		}
		g := m[k]
		if g == nil {
			g = &agg{key: k}
			m[k] = g
		}
		g.n++
		g.bytes += r.e.Bytes
		if r.e.Status >= 400 {
			g.status4xx++
		}
	}
	rows := make([]*agg, 0, len(m))
	for _, g := range m {
		rows = append(rows, g)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].n != rows[j].n {
			return rows[i].n > rows[j].n
		}
		return rows[i].key < rows[j].key
	})
	if len(rows) > topRows {
		rows = rows[:topRows]
	}
	td := module.TableData{Columns: []module.Column{{Title: "CLIENT"}, {Title: "REQUESTS", Align: module.AlignRight},
		{Title: "SENT", Align: module.AlignRight}, {Title: "4xx/5xx", Align: module.AlignRight}}}
	for _, g := range rows {
		td.Rows = append(td.Rows, []module.Cell{{Text: g.key}, {Text: fmt.Sprint(g.n)}, {Text: formatBytes(float64(g.bytes))},
			{Text: fmt.Sprint(g.status4xx), Severity: sev(g.status4xx, module.SevWarn)}})
	}
	if len(td.Rows) == 0 {
		td.Rows = [][]module.Cell{{{Text: "no requests yet"}, {}, {}, {}}}
	}
	return td
}
