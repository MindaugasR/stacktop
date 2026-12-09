package phpfpm

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// slowIdle is how long a slow-log record may stay quiet before it is complete.
const slowIdle = 500 * time.Millisecond

// slowFollower tails one pool's slow log into phpfpm.slow.
type slowFollower struct {
	label  string
	cancel context.CancelFunc
	done   chan struct{}
}

// followSlow keeps the slow-log follower on the pool in view, while the slow
// widget is visible. Switching pools drops the other pool's entries.
func (s *state) followSlow(ctx context.Context, p pool) {
	if !slices.Contains(s.m.rt.Widgets, idSlow) {
		return
	}
	if s.slow != nil && s.slow.label == p.Label {
		return
	}
	s.stopSlow()
	s.m.rt.Emit.Clear(idSlow)
	if p.SlowLog == "" {
		s.m.rt.Emit.Emit(idSlow, module.LogLine{Level: module.LevelInfo, Source: p.Name,
			Text: "this pool has no slowlog; set `slowlog` and `request_slowlog_timeout` in its pool file"})
		s.slow = &slowFollower{label: p.Label, cancel: func() {}, done: closedChan()}
		return
	}
	fctx, cancel := context.WithCancel(ctx)
	f := &slowFollower{label: p.Label, cancel: cancel, done: make(chan struct{})}
	s.slow = f
	lines, err := s.m.rt.Services.Tail(fctx, p.SlowLog, module.TailOptions{})
	if err != nil {
		cancel()
		close(f.done)
		s.m.rt.Emit.Emit(idSlow, module.LogLine{Level: module.LevelWarn, Source: p.Name, Text: services.DescribeFileError(p.SlowLog, err)})
		return
	}
	go func() {
		defer close(f.done)
		var e slowEntry
		// The shared tailer drops empty lines, so the blank line that ends a
		// record never arrives: a record is finished by the next header, or
		// after a moment of silence.
		idle := time.NewTimer(time.Hour)
		defer idle.Stop()
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					return
				}
				if line, done := e.feed(l.Text, p.Name); done {
					s.m.rt.Emit.Emit(idSlow, line)
				}
				idle.Reset(slowIdle)
			case <-idle.C:
				if line, done := e.finish(); done {
					s.m.rt.Emit.Emit(idSlow, line)
				}
			}
		}
	}()
}

func closedChan() chan struct{} { c := make(chan struct{}); close(c); return c }

func (s *state) stopSlow() {
	if s.slow != nil {
		s.slow.cancel()
		<-s.slow.done
		s.slow = nil
	}
}

var (
	slowHeadRe  = regexp.MustCompile(`^\[(\d{2}-\w{3}-\d{4} \d{2}:\d{2}:\d{2})\]\s+\[pool ([^\]]+)\]\s+pid (\d+)`)
	slowFrameRe = regexp.MustCompile(`^\[0x[0-9a-f]+\]\s+(.*)$`)
)

// slowEntry assembles the lines of one slow-log record. A record is a header,
// the script path, a stack trace and a blank line.
type slowEntry struct {
	at     time.Time
	pool   string
	pid    string
	script string
	frames []string
	open   bool
}

// feed consumes a line and returns a finished entry when one completes.
func (e *slowEntry) feed(line, fallbackPool string) (module.LogLine, bool) {
	line = strings.TrimRight(line, "\r")
	if m := slowHeadRe.FindStringSubmatch(line); m != nil {
		out, done := e.finish()
		t, _ := time.ParseInLocation("02-Jan-2006 15:04:05", m[1], time.Local)
		*e = slowEntry{at: t, pool: m[2], pid: m[3], open: true}
		return out, done
	}
	if !e.open {
		return module.LogLine{}, false
	}
	switch {
	case strings.TrimSpace(line) == "":
		return e.finish()
	case strings.HasPrefix(line, "script_filename = "):
		e.script = strings.TrimPrefix(line, "script_filename = ")
	default:
		if m := slowFrameRe.FindStringSubmatch(line); m != nil {
			e.frames = append(e.frames, m[1])
		}
	}
	return module.LogLine{}, false
}

func (e *slowEntry) finish() (module.LogLine, bool) {
	if !e.open {
		return module.LogLine{}, false
	}
	defer func() { *e = slowEntry{} }()
	text := e.script + " (pid " + e.pid + ")"
	if len(e.frames) > 0 {
		text += ": " + strings.Join(e.frames, "  <-  ")
	}
	return module.LogLine{Time: e.at, Level: module.LevelWarn, Source: e.pool, Text: text}, true
}
