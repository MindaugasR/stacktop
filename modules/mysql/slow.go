package mysql

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/stacktop/stacktop/internal/services"
	"github.com/stacktop/stacktop/pkg/module"
)

const slowIdle = 500 * time.Millisecond

var (
	slowTimeRe   = regexp.MustCompile(`^# Time: (\S+)`)
	slowHostRe   = regexp.MustCompile(`^# User@Host: ([^\[\s]*)\[[^\]]*\]\s*@\s*(\S*)`)
	slowQueryRe  = regexp.MustCompile(`^# Query_time: ([\d.]+)\s+Lock_time: ([\d.]+)\s+Rows_sent: (\d+)\s+Rows_examined: (\d+)`)
	slowSchemaRe = regexp.MustCompile(`Schema: (\S+)`)
	slowUseRe    = regexp.MustCompile(`(?i)^use (\S+);$`)
)

// slowEntry assembles one slow-log record: "# Time", "# User@Host",
// "# Query_time ...", then the SQL. A record ends at the next "# User@Host"
// (or a moment of silence: the shared tailer drops blank lines).
type slowEntry struct {
	at       time.Time
	pendTime time.Time
	user     string
	schema   string
	secs     float64
	sent     string
	examined string
	sql      []string
	open     bool
	redact   bool
}

func (e *slowEntry) feed(line string) (module.LogLine, bool) {
	line = strings.TrimRight(line, "\r")
	switch {
	case slowTimeRe.MatchString(line):
		out, done := e.finish()
		if t, err := time.Parse(time.RFC3339Nano, slowTimeRe.FindStringSubmatch(line)[1]); err == nil {
			e.pendTime = t
		}
		return out, done
	case slowHostRe.MatchString(line):
		out, done := e.finish()
		pend, red := e.pendTime, e.redact
		*e = slowEntry{open: true, at: pend, redact: red, user: slowHostRe.FindStringSubmatch(line)[1]}
		return out, done
	}
	if !e.open {
		return module.LogLine{}, false
	}
	if m := slowQueryRe.FindStringSubmatch(line); m != nil {
		e.secs = parseFloat(m[1])
		e.sent, e.examined = m[3], m[4]
		return module.LogLine{}, false
	}
	switch {
	case strings.HasPrefix(line, "# "):
		if m := slowSchemaRe.FindStringSubmatch(line); m != nil {
			e.schema = m[1]
		}
	case strings.HasPrefix(line, "SET timestamp="):
	default:
		if m := slowUseRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			e.schema = strings.Trim(m[1], "`")
		} else if strings.TrimSpace(line) != "" {
			e.sql = append(e.sql, strings.TrimSpace(line))
		}
	}
	return module.LogLine{}, false
}

func (e *slowEntry) finish() (module.LogLine, bool) {
	if !e.open || len(e.sql) == 0 && e.secs == 0 {
		*e = slowEntry{pendTime: e.pendTime, redact: e.redact}
		return module.LogLine{}, false
	}
	defer func() { *e = slowEntry{redact: e.redact} }()
	text := strings.Join(e.sql, " ")
	if e.redact {
		text = redact(text)
	}
	who := e.user
	if e.schema != "" {
		who += "@" + e.schema
	}
	lvl := module.LevelWarn
	if e.secs >= 10 {
		lvl = module.LevelError
	}
	at := e.at
	if at.IsZero() {
		at = time.Now()
	}
	return module.LogLine{Time: at, Level: lvl, Source: who,
		Text: fmt.Sprintf("%s  rows %s/%s  %s", fmtSecs(e.secs), e.sent, e.examined, oneLine(text, 400))}, true
}

func parseFloat(s string) float64 {
	var f float64
	fmt.Sscanf(s, "%g", &f)
	return f
}

func fmtSecs(s float64) string {
	if s < 1 {
		return fmt.Sprintf("%.0fms", s*1000)
	}
	return fmt.Sprintf("%.2fs", s)
}

// slowFollower tails the slow log into mysql.slow.
type slowFollower struct {
	path   string
	cancel context.CancelFunc
	done   chan struct{}
}

func (m *Module) followSlow(ctx context.Context, path string, redactSQL bool) *slowFollower {
	fctx, cancel := context.WithCancel(ctx)
	f := &slowFollower{path: path, cancel: cancel, done: make(chan struct{})}
	lines, err := m.rt.Services.Tail(fctx, path, module.TailOptions{})
	if err != nil {
		cancel()
		close(f.done)
		m.rt.Emit.Emit(idSlow, module.LogLine{Level: module.LevelWarn, Text: services.DescribeFileError(path, err)})
		return f
	}
	go func() {
		defer close(f.done)
		e := slowEntry{redact: redactSQL}
		emit := func(l module.LogLine, ok bool) {
			if ok {
				l.Text = m.rt.Services.Mask(l.Text)
				m.rt.Emit.Emit(idSlow, l)
			}
		}
		idle := time.NewTimer(time.Hour)
		defer idle.Stop()
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					return
				}
				emit(e.feed(l.Text))
				idle.Reset(slowIdle)
			case <-idle.C:
				emit(e.finish())
			}
		}
	}()
	return f
}

func (f *slowFollower) stop() {
	if f != nil {
		f.cancel()
		<-f.done
	}
}
