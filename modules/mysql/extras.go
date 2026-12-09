package mysql

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// pollExtras feeds the widgets that need their own queries. Each one runs only
// while its widget is on screen.
func (s *session) pollExtras(ctx context.Context) {
	s.pollTables(ctx)
	s.pollHistory(ctx)
	s.pollProcess(ctx)
	emit := s.m.rt.Emit.Emit
	if s.m.visible(idLocks) {
		ls, err := s.d.Locks(ctx)
		if err != nil {
			emit(idLocks, messageTable("LOCK WAITS", "cannot read lock waits: "+err.Error()+" (needs PROCESS and SELECT on performance_schema)"))
		} else {
			emit(idLocks, lockTable(ls, s.m.rt.Config.Bool("redact_literals", true), s.m.rt.Services.Mask))
		}
	}
	now := time.Now()
	if s.m.visible(idRepl) && now.Sub(s.lastRepl) >= 5*time.Second {
		s.lastRepl = now
		m, err := s.d.Replication(ctx)
		emit(idRepl, module.StatData{Items: replicationItems(m, err)})
	}
	if s.m.visible(idSizes) && now.Sub(s.lastSizes) >= time.Minute {
		s.lastSizes = now
		ts, err := s.d.Sizes(ctx, 15)
		if err != nil {
			emit(idSizes, messageTable("TABLE", "cannot read information_schema.TABLES: "+err.Error()))
		} else {
			if len(ts) == 0 {
				emit(idSizes, messageTable("TABLE", "no tables visible: information_schema lists only tables this user has a privilege on (e.g. GRANT SELECT ON shop.* TO …)"))
			} else {
				emit(idSizes, sizeTable(ts))
			}
		}
	}
}

func messageTable(col, msg string) module.TableData {
	return module.TableData{Columns: []module.Column{{Title: col}}, Rows: [][]module.Cell{{{Text: msg, Severity: module.SevWarn}}}}
}

func lockTable(ls []lockWait, redactSQL bool, mask func(string) string) module.TableData {
	td := module.TableData{Columns: []module.Column{{Title: "WAIT", Align: module.AlignRight}, {Title: "WAITING", Align: module.AlignRight},
		{Title: "BLOCKED BY", Align: module.AlignRight}, {Title: "WAITING QUERY"}, {Title: "BLOCKING QUERY"}}}
	clean := func(q string) string {
		if redactSQL {
			q = redact(q)
		}
		return mask(oneLine(q, 200))
	}
	for _, l := range ls {
		sev := module.SevNone
		switch {
		case l.AgeSecs >= 10:
			sev = module.SevError
		case l.AgeSecs >= 2:
			sev = module.SevWarn
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: fmt.Sprintf("%ds", l.AgeSecs), Severity: sev}, {Text: strconv.FormatInt(l.WaitingPID, 10)},
			{Text: strconv.FormatInt(l.BlockingPID, 10)}, {Text: clean(l.WaitingQuery)}, {Text: clean(l.BlockingQuery)}})
	}
	return td
}

func sizeTable(ts []tableSize) module.TableData {
	td := module.TableData{Columns: []module.Column{{Title: "TABLE"}, {Title: "ROWS", Align: module.AlignRight},
		{Title: "DATA", Align: module.AlignRight}, {Title: "INDEX", Align: module.AlignRight}, {Title: "TOTAL", Align: module.AlignRight}}}
	for _, t := range ts {
		td.Rows = append(td.Rows, []module.Cell{{Text: t.Schema + "." + t.Table}, {Text: "~" + strconv.FormatInt(t.Rows, 10)},
			{Text: module.FormatBytes(float64(t.Data))}, {Text: module.FormatBytes(float64(t.Index))}, {Text: module.FormatBytes(float64(t.Data + t.Index))}})
	}
	return td
}

// replicationItems turns SHOW REPLICA STATUS into lines. The column names
// changed from Slave/Master to Replica/Source in 8.0.22; both are understood.
func replicationItems(m map[string]string, err error) []module.KV {
	if err != nil {
		return []module.KV{{Key: "replication", Value: "cannot read: " + err.Error() + " (needs REPLICATION CLIENT)", Severity: module.SevWarn}}
	}
	if len(m) == 0 {
		return []module.KV{{Key: "role", Value: "not a replica"}}
	}
	pick := func(names ...string) string {
		for _, n := range names {
			if v, ok := m[n]; ok {
				return v
			}
		}
		return ""
	}
	io, sqlT := pick("Replica_IO_Running", "Slave_IO_Running"), pick("Replica_SQL_Running", "Slave_SQL_Running")
	running := func(v string) module.Severity { return sevIf(!strings.EqualFold(v, "Yes"), module.SevError) }
	lag := pick("Seconds_Behind_Source", "Seconds_Behind_Master")
	var lagSev module.Severity
	if n, err := strconv.Atoi(lag); err != nil {
		lag, lagSev = "unknown (replication is not running)", module.SevError
	} else {
		lag += " s"
		lagSev = sevIf(n >= 5, module.SevWarn)
		lagSev = max(lagSev, sevIf(n >= 30, module.SevError))
	}
	items := []module.KV{
		{Key: "source", Value: fmt.Sprintf("%s:%s", pick("Source_Host", "Master_Host"), pick("Source_Port", "Master_Port"))},
		{Key: "io thread", Value: io, Severity: running(io)},
		{Key: "sql thread", Value: sqlT, Severity: running(sqlT)},
		{Key: "lag", Value: lag, Severity: lagSev},
	}
	if e := pick("Last_Error", "Last_SQL_Error", "Last_IO_Error"); e != "" {
		items = append(items, module.KV{Key: "last error", Value: oneLine(e, 200), Severity: module.SevError})
	}
	return items
}

// ---- the mysqld process ----

// pollProcess feeds the memory and CPU graphs. With mysqld on this machine they
// show the real process; otherwise memory falls back to what the server
// accounts for itself, and CPU is not available.
func (s *session) pollProcess(ctx context.Context) {
	if !s.m.visible(idMem) && !s.m.visible(idCPU) {
		return
	}
	var best module.Process
	if all, err := s.m.rt.Services.Proc().Processes(); err == nil {
		for _, p := range all {
			if (p.Comm == "mysqld" || p.Comm == "mariadbd") && p.RSSPages >= best.RSSPages {
				best = p
			}
		}
	}
	emit := s.m.rt.Emit.Emit
	if best.PID == 0 {
		if s.m.visible(idMem) && time.Since(s.lastTracked) >= 2*time.Second {
			s.lastTracked = time.Now()
			if n, err := s.d.TrackedMemory(ctx); err == nil && n > 0 {
				emit(idMem, module.SparklineData{Label: "tracked", Point: float64(n), Unit: "B"})
			}
		}
		return
	}
	if s.m.visible(idMem) {
		emit(idMem, module.SparklineData{Label: "rss", Point: float64(best.RSSPages * uint64(os.Getpagesize())), Unit: "B"})
	}
	if s.m.visible(idCPU) {
		now := s.m.rt.Services.Clock().Now()
		cur := best.UTime + best.STime
		if s.cpuPrev != nil && cur >= s.cpuPrev[best.PID] && now.After(s.cpuAt) {
			pct := float64(cur-s.cpuPrev[best.PID]) / 100 / now.Sub(s.cpuAt).Seconds() * 100
			emit(idCPU, module.SparklineData{Label: "cpu", Point: pct, Unit: "%"})
		}
		s.cpuPrev, s.cpuAt = map[int]uint64{best.PID: cur}, now
	}
}

// histBackfill is how many already finished statements the first poll shows.
const histBackfill = 30

// pollHistory reports statements that finished since the previous poll. The
// first poll fills the widget with the latest few from before stacktop looked
// (their times are only approximate: the server does not give a wall clock
// time). After that it asks every `history_interval` (default: the poll
// interval); the query reads a small in-memory table, but statements that
// finish between two polls and are not among a connection's last ~10 are lost,
// which is the price of not touching the server's configuration.
func (s *session) pollHistory(ctx context.Context) {
	if !s.m.visible(idHistory) {
		return
	}
	every := s.m.rt.Config.Duration("history_interval", 0)
	if s.histSeen != nil && every > 0 && time.Since(s.lastHist) < every {
		return
	}
	s.lastHist = time.Now()
	rows, err := s.d.History(ctx)
	if err != nil {
		if !s.histWarned {
			s.histWarned = true
			msg := "cannot read statement history: " + err.Error() + " (needs SELECT on performance_schema)"
			if errors.Is(err, errHistoryOff) {
				msg = "the statement history is off. Turn it on (it only changes what performance_schema keeps in memory): UPDATE performance_schema.setup_consumers SET ENABLED = 'YES' WHERE NAME = 'events_statements_history';"
			}
			s.m.rt.Emit.Emit(idHistory, module.LogLine{Level: module.LevelWarn, Text: msg})
		}
		return
	}
	first := s.histSeen == nil
	if first {
		s.histSeen = map[int64]int64{}
	}
	minTime := s.m.rt.Config.Duration("history_min", 0)
	redactSQL := s.m.rt.Config.Bool("redact_literals", true)
	now := time.Now()
	var fresh []histRow
	for _, r := range rows {
		if r.Event <= s.histSeen[r.Thread] {
			continue
		}
		s.histSeen[r.Thread] = r.Event
		if time.Duration(r.Ps/1000) >= minTime {
			fresh = append(fresh, r)
		}
	}
	if first {
		if len(fresh) > histBackfill {
			fresh = fresh[len(fresh)-histBackfill:]
		}
		if len(fresh) > 0 {
			s.m.rt.Emit.Emit(idHistory, module.LogLine{Time: now, Level: module.LevelInfo, Text: "— what finished just before stacktop looked (times are approximate) —"})
		}
	}
	for _, r := range fresh {
		s.m.rt.Emit.Emit(idHistory, s.histLine(r, now, redactSQL))
	}
}
func (s *session) histLine(r histRow, at time.Time, redactSQL bool) module.LogLine {
	secs := float64(r.Ps) / 1e12
	text := r.SQL
	if redactSQL {
		text = redact(text)
	}
	who := r.User
	if r.Schema != "" {
		who += "@" + r.Schema
	}
	lvl := module.LevelInfo
	switch {
	case secs >= 10:
		lvl = module.LevelError
	case secs >= 1:
		lvl = module.LevelWarn
	}
	line := fmt.Sprintf("%7s  rows %d/%d  %s", fmtSecs(secs), r.Sent, r.Examined, oneLine(text, logSQLMax))
	if r.Errno != 0 {
		lvl = module.LevelError
		line = fmt.Sprintf("%7s  ERROR %d: %s  %s", fmtSecs(secs), r.Errno, oneLine(r.ErrText, 120), oneLine(text, logSQLMax))
	}
	return module.LogLine{Time: at, Level: lvl, Source: who, Text: s.m.rt.Services.Mask(line)}
}
