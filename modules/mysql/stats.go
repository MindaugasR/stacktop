package mysql

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// sample is one reading of SHOW GLOBAL STATUS against the previous one.
type sample struct {
	st   map[string]string
	cur  map[string]float64
	prev map[string]float64
	dt   float64
	have bool
}

// v is a value as it is now.
func (a *sample) v(k string) float64 { return a.cur[k] }

// d is how much a counter grew since the previous reading (0 when unknown or reset).
func (a *sample) d(k string) float64 {
	if !a.have || a.cur[k] < a.prev[k] {
		return 0
	}
	return a.cur[k] - a.prev[k]
}

// rate is d per second.
func (a *sample) rate(k string) float64 { return a.d(k) / max(a.dt, 1e-9) }

func (s *session) sample(st map[string]string) *sample {
	now := s.m.rt.Services.Clock().Now()
	cur := make(map[string]float64, len(st))
	for k, v := range st {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			cur[k] = f
		}
	}
	a := &sample{st: st, cur: cur, prev: s.prev, dt: now.Sub(s.prevAt).Seconds()}
	a.have = s.prev != nil && a.dt > 0
	s.prev, s.prevAt = cur, now
	return a
}

func sevIf(c bool, v module.Severity) module.Severity {
	if c {
		return v
	}
	return module.SevNone
}

func (s *session) emitStats(st map[string]string) {
	a := s.sample(st)
	emit := s.m.rt.Emit.Emit
	vis := s.m.visible

	connected, running := a.v("Threads_connected"), a.v("Threads_running")
	maxConn, _ := strconv.ParseFloat(s.vars["max_connections"], 64)
	threads := fmt.Sprintf("%.0f connected, %.0f running", connected, running)
	connSev := module.SevNone
	if maxConn > 0 {
		threads += fmt.Sprintf(" (max %.0f)", maxConn)
		switch {
		case connected >= maxConn*0.95:
			connSev = module.SevError
		case connected >= maxConn*0.8:
			connSev = module.SevWarn
		}
	}
	items := []module.KV{
		{Key: "server", Value: strings.TrimSpace(s.vars["version"] + " " + short(s.vars["version_comment"]))},
		{Key: "uptime", Value: humanSeconds(a.v("Uptime"))},
		{Key: "queries", Value: fmt.Sprintf("%.0f/s  (%.0f total)", a.rate("Questions"), a.v("Questions"))},
		{Key: "threads", Value: threads, Severity: connSev},
		{Key: "connections", Value: fmt.Sprintf("%.1f/s, aborted %.0f", a.rate("Connections"), a.v("Aborted_connects")),
			Severity: sevIf(a.d("Aborted_connects") > 0, module.SevWarn)},
		{Key: "slow queries", Value: fmt.Sprintf("%.0f  (long_query_time %ss)", a.v("Slow_queries"), strings.TrimRight(strings.TrimRight(s.vars["long_query_time"], "0"), ".")),
			Severity: sevIf(a.d("Slow_queries") > 0, module.SevWarn)},
	}
	if tc, _ := strconv.ParseFloat(s.vars["table_open_cache"], 64); tc > 0 {
		items = append(items, module.KV{Key: "table cache", Value: fmt.Sprintf("%.0f of %.0f open, %.1f opened/s", a.v("Open_tables"), tc, a.rate("Opened_tables")),
			Severity: sevIf(a.rate("Opened_tables") > 5, module.SevWarn)})
	}
	emit(idStats, module.StatData{Items: items})
	if a.have && vis(idFlow) {
		emit(idFlow, flowOf(a, connSev))
	}

	if a.have && vis(idQPS) {
		emit(idQPS, module.SparklineData{Label: "queries", Point: a.rate("Questions"), Unit: "/s"})
	}
	if vis(idThreads) {
		emit(idThreads, module.SparklineData{Label: "running", Point: running})
	}
	if a.have && vis(idTraffic) {
		emit(idTraffic, module.SparklineData{Label: "in+out", Point: a.rate("Bytes_received") + a.rate("Bytes_sent"), Unit: "B/s"})
	}
	if vis(idCmds) {
		emit(idCmds, module.StatData{Items: commandItems(a)})
	}
	if vis(idInnoDB) {
		emit(idInnoDB, module.StatData{Items: s.innodbItems(a)})
	}
}

func commandItems(a *sample) []module.KV {
	if !a.have {
		return []module.KV{{Key: "commands", Value: "measuring…"}}
	}
	per := func(k string) string { return fmt.Sprintf("%.1f/s", a.rate(k)) }
	return []module.KV{
		{Key: "select", Value: per("Com_select")},
		{Key: "insert", Value: per("Com_insert")},
		{Key: "update", Value: per("Com_update")},
		{Key: "delete", Value: per("Com_delete")},
		{Key: "transactions", Value: fmt.Sprintf("%.1f/s commit, %.1f/s rollback", a.rate("Com_commit"), a.rate("Com_rollback")),
			Severity: sevIf(a.rate("Com_rollback") > 1, module.SevWarn)},
		{Key: "full table scans", Value: per("Select_scan"), Severity: sevIf(a.rate("Select_scan") > 5, module.SevWarn)},
		{Key: "joins without index", Value: per("Select_full_join"), Severity: sevIf(a.rate("Select_full_join") > 0, module.SevWarn)},
		{Key: "temp tables", Value: fmt.Sprintf("%.1f/s, on disk %.1f/s", a.rate("Created_tmp_tables"), a.rate("Created_tmp_disk_tables")),
			Severity: sevIf(a.rate("Created_tmp_disk_tables") > 1, module.SevWarn)},
		{Key: "sorts", Value: fmt.Sprintf("%.1f/s, merge passes %.1f/s", a.rate("Sort_scan")+a.rate("Sort_range"), a.rate("Sort_merge_passes"))},
	}
}

func (s *session) innodbItems(a *sample) []module.KV {
	pageSize := a.v("Innodb_page_size")
	if pageSize == 0 {
		pageSize = 16384
	}
	total, free, dirty := a.v("Innodb_buffer_pool_pages_total"), a.v("Innodb_buffer_pool_pages_free"), a.v("Innodb_buffer_pool_pages_dirty")
	var items []module.KV
	if total > 0 {
		used := 100 * (total - free) / total
		items = append(items,
			module.KV{Key: "buffer pool", Value: fmt.Sprintf("%s, %.0f%% used, %.1f%% dirty", module.FormatBytes(total*pageSize), used, 100*dirty/total),
				Severity: sevIf(100*dirty/total > 50, module.SevWarn)})
	}
	if req := a.d("Innodb_buffer_pool_read_requests"); a.have && req > 0 {
		hit := 100 * (1 - a.d("Innodb_buffer_pool_reads")/req)
		items = append(items, module.KV{Key: "buffer pool hit", Value: fmt.Sprintf("%.2f%%", hit), Severity: sevIf(hit < 95, module.SevWarn)})
	}
	if a.have {
		items = append(items, module.KV{Key: "rows", Value: fmt.Sprintf("read %.0f/s, inserted %.0f/s, updated %.0f/s, deleted %.0f/s",
			a.rate("Innodb_rows_read"), a.rate("Innodb_rows_inserted"), a.rate("Innodb_rows_updated"), a.rate("Innodb_rows_deleted"))})
		items = append(items, module.KV{Key: "disk i/o", Value: fmt.Sprintf("reads %.0f/s, writes %.0f/s, fsyncs %.0f/s",
			a.rate("Innodb_data_reads"), a.rate("Innodb_data_writes"), a.rate("Innodb_data_fsyncs"))})
	}
	items = append(items, module.KV{Key: "row locks", Value: fmt.Sprintf("%.0f waiting now, avg wait %.0f ms", a.v("Innodb_row_lock_current_waits"), a.v("Innodb_row_lock_time_avg")),
		Severity: sevIf(a.v("Innodb_row_lock_current_waits") > 0, module.SevWarn)})
	if _, ok := a.cur["Innodb_deadlocks"]; ok {
		items = append(items, module.KV{Key: "deadlocks", Value: fmt.Sprintf("%.0f total", a.v("Innodb_deadlocks")), Severity: sevIf(a.d("Innodb_deadlocks") > 0, module.SevError)})
	}
	if w := a.d("Innodb_log_waits"); w > 0 {
		items = append(items, module.KV{Key: "log waits", Value: fmt.Sprintf("%.0f in the last poll: the redo log buffer is too small", w), Severity: module.SevWarn})
	}
	return items
}

// ---- seconds / durations helpers shared by the logs ----

func parseSQLTime(s string) time.Time {
	for _, layout := range []string{"2006-01-02 15:04:05.999999", "2006-01-02 15:04:05", time.RFC3339Nano} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t
		}
	}
	return time.Now()
}

// flowOf is MySQL's part of the traffic map: statements per second, split into
// those that crossed long_query_time and the rest.
func flowOf(a *sample, connSev module.Severity) module.FlowData {
	q := a.rate("Questions")
	slow := min(a.rate("Slow_queries"), q)
	n := module.FlowNode{ID: "mysql", Rate: q, Unit: "q/s", Severity: connSev,
		Note: fmt.Sprintf("%.0f running, %.0f connected", a.v("Threads_running"), a.v("Threads_connected"))}
	if q > 0 {
		n.Outcomes = []module.FlowPart{{Label: "fast", Rate: q - slow, Severity: module.SevOK}, {Label: "slow", Rate: slow, Severity: module.SevWarn}}
		if slow/q >= 0.05 {
			n.Severity = max(n.Severity, module.SevWarn)
		}
	}
	return module.FlowData{Nodes: []module.FlowNode{n}}
}
