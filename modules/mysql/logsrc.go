package mysql

import (
	"context"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// startLogs decides, once per connection, where the slow and error logs come
// from. The file is preferred; when it cannot be opened (server in a
// container, no permission, log_output=TABLE) the log tables are used instead.
func (s *session) startLogs(ctx context.Context) {
	if s.m.visible(idSlow) {
		s.startSlow(ctx)
	}
	if s.m.visible(idErrors) {
		s.startErrors(ctx)
	}
}

func (s *session) startSlow(ctx context.Context) {
	on := strings.EqualFold(s.vars["slow_query_log"], "ON") || s.vars["slow_query_log"] == "1"
	if !on {
		s.m.rt.Emit.Emit(idSlow, module.LogLine{Level: module.LevelInfo, Text: "the slow query log is off. Turn it on: SET GLOBAL slow_query_log = 'ON'; SET GLOBAL long_query_time = 1;"})
		return
	}
	out := strings.ToUpper(s.vars["log_output"])
	file := s.vars["slow_query_log_file"]
	var fileErr error
	if strings.Contains(out, "FILE") && file != "" {
		if !path.IsAbs(file) {
			file = path.Join(s.vars["datadir"], file)
		}
		if fileErr = canRead(file); fileErr == nil {
			f, err := s.m.followSlow(ctx, file, s.m.rt.Config.Bool("redact_literals", true))
			if err == nil {
				s.slow = f
				return
			}
			fileErr = err
		}
	}
	if strings.Contains(out, "TABLE") {
		s.slowTable = true
		return
	}
	msg := "log_output is " + s.vars["log_output"] + ": no slow log to read"
	if fileErr != nil {
		msg = services.DescribeFileError(file, fileErr) + ". The server writes it on its own filesystem; SET GLOBAL log_output = 'TABLE,FILE' makes stacktop read mysql.slow_log instead"
	}
	s.m.rt.Emit.Emit(idSlow, module.LogLine{Level: module.LevelWarn, Text: msg})
}

func (s *session) startErrors(ctx context.Context) {
	file := s.vars["log_error"]
	var fileErr error
	if file != "" && path.IsAbs(file) {
		if fileErr = canRead(file); fileErr == nil {
			f, err := s.m.followLines(ctx, file, idErrors, parseErrorLine)
			if err == nil {
				s.errlog = f
				return
			}
			fileErr = err
		}
	}
	// "stderr" (containers) or a file we cannot open: MySQL 8.0.22+ keeps the
	// log in performance_schema.error_log too.
	_ = fileErr
	s.errTable = true
}

// pollTables fetches new rows of the log tables, if those are the source.
func (s *session) pollTables(ctx context.Context) {
	if s.slowTable {
		rows, err := s.d.SlowTable(ctx, s.slowAfter)
		switch {
		case err != nil:
			s.slowTable = false
			s.m.rt.Emit.Emit(idSlow, module.LogLine{Level: module.LevelWarn, Text: "cannot read mysql.slow_log: " + err.Error() + " (needs SELECT on mysql.slow_log)"})
		default:
			for _, r := range rows {
				s.slowAfter = r.Start
				s.m.rt.Emit.Emit(idSlow, s.slowRowLine(r))
			}
		}
	}
	if s.errTable {
		rows, err := s.d.ErrorTable(ctx, s.errAfter)
		switch {
		case err != nil:
			s.errTable = false
			s.m.rt.Emit.Emit(idErrors, module.LogLine{Level: module.LevelWarn,
				Text: "no error log to read: log_error is " + fallback(s.vars["log_error"], "unset") + " and performance_schema.error_log is not available (" + err.Error() + ")"})
		default:
			for _, r := range rows {
				s.errAfter = r.Logged
				s.m.rt.Emit.Emit(idErrors, errRowLine(r))
			}
		}
	}
}

// canRead reports why a log file cannot be followed: the tailer would wait
// silently for a file that never appears on this machine.
func canRead(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	return f.Close()
}

func fallback(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func (s *session) slowRowLine(r slowRow) module.LogLine {
	text := r.SQL
	if s.m.rt.Config.Bool("redact_literals", true) {
		text = redact(text)
	}
	user := r.UserHost
	if i := strings.IndexAny(user, "[@ "); i > 0 {
		user = user[:i]
	}
	if r.DB != "" {
		user += "@" + r.DB
	}
	lvl := module.LevelWarn
	if r.QuerySecs >= 10 {
		lvl = module.LevelError
	}
	return module.LogLine{Time: parseSQLTime(r.Start), Level: lvl, Source: user,
		Text: s.m.rt.Services.Mask(fmt.Sprintf("%s  rows %d/%d  %s", fmtSecs(r.QuerySecs), r.Sent, r.Examined, oneLine(text, logSQLMax)))}
}

func errRowLine(r errRow) module.LogLine {
	l := module.LogLine{Time: parseSQLTime(r.Logged), Level: prioLevel(r.Prio), Source: r.Subsystem, Text: oneLine(r.Data, 400)}
	return l
}

func prioLevel(p string) module.Level {
	switch strings.ToLower(p) {
	case "error":
		return module.LevelError
	case "warning":
		return module.LevelWarn
	}
	return module.LevelInfo // Note, System
}

var errLineRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?Z?)\s+(?:\d+\s+)?\[(\w+)\]\s*(?:\[(MY-\d+)\]\s*)?(?:\[(\w+)\]\s*)?(.*)$`)

// parseErrorLine reads the error log formats of MySQL 5.7/8.0 and MariaDB.
func parseErrorLine(line string) module.LogLine {
	m := errLineRe.FindStringSubmatch(line)
	if m == nil {
		return module.LogLine{Time: time.Now(), Level: module.LevelInfo, Text: line}
	}
	t, err := time.Parse(time.RFC3339Nano, m[1])
	if err != nil {
		t = parseSQLTime(m[1])
	}
	return module.LogLine{Time: t, Level: prioLevel(m[2]), Source: m[4], Text: strings.TrimSpace(m[5])}
}

// followLines tails a file line by line into a widget.
func (m *Module) followLines(ctx context.Context, path, id string, parse func(string) module.LogLine) (*slowFollower, error) {
	fctx, cancel := context.WithCancel(ctx)
	lines, err := m.rt.Services.Tail(fctx, path, module.TailOptions{})
	if err != nil {
		cancel()
		return nil, err
	}
	f := &slowFollower{path: path, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(f.done)
		for l := range lines {
			ll := parse(l.Text)
			ll.Text = m.rt.Services.Mask(ll.Text)
			m.rt.Emit.Emit(id, ll)
		}
	}()
	return f, nil
}
