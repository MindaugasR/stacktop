package phpfpm

import (
	"bufio"
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// A plainFollower tails one log file line by line into one widget. The access
// and error logs need no record assembly, unlike the slow log.
type plainFollower struct {
	path   string
	show   bool
	cancel context.CancelFunc
	done   chan struct{}
}

// followPlain keeps a follower on path for widget id while that widget is
// visible. A changed path (another pool was selected) restarts it and drops
// the old lines. empty is shown when the pool has no such log.
func (s *state) followPlain(ctx context.Context, id, path, source, empty string, parse func(line, source string) module.LogLine, skip func(line string) bool, observe func(line string)) {
	show := s.visible(id)
	if !show && observe == nil {
		return
	}
	if f := s.tails[id]; f != nil && f.path == path && f.show == show {
		return
	}
	s.stopPlain(id)
	if show {
		s.m.rt.Emit.Clear(id)
	}
	if s.tails == nil {
		s.tails = map[string]*plainFollower{}
	}
	if path == "" {
		if show {
			s.m.rt.Emit.Emit(id, module.LogLine{Level: module.LevelInfo, Source: source, Text: empty})
		}
		s.tails[id] = &plainFollower{path: path, show: show, cancel: func() {}, done: closedChan()}
		return
	}
	fctx, cancel := context.WithCancel(ctx)
	f := &plainFollower{path: path, show: show, cancel: cancel, done: make(chan struct{})}
	s.tails[id] = f
	lines, err := s.m.rt.Services.Tail(fctx, path, module.TailOptions{})
	if err != nil {
		cancel()
		close(f.done)
		s.m.rt.Emit.Emit(id, module.LogLine{Level: module.LevelWarn, Source: source, Text: services.DescribeFileError(path, err)})
		return
	}
	go func() {
		defer close(f.done)
		for l := range lines {
			if strings.TrimSpace(l.Text) == "" || skip != nil && skip(l.Text) {
				continue
			}
			if observe != nil {
				observe(l.Text)
			}
			if show {
				s.m.rt.Emit.Emit(id, parse(l.Text, source))
			}
		}
	}()
}

func (s *state) stopPlain(id string) {
	if f := s.tails[id]; f != nil {
		f.cancel()
		<-f.done
		delete(s.tails, id)
	}
}

var (
	accessStatusRe = regexp.MustCompile(`"\s+(\d{3})(?:\s|$)`)
	accessTimeRe   = regexp.MustCompile(`\[(\d{2}/\w{3}/\d{4}:\d{2}:\d{2}:\d{2} [+-]\d{4})\]`)
)

// parseAccess turns a pool access-log line into a log line. The level follows
// the HTTP status when the format has one (the default %s after the request).
func parseAccess(line, pool string) module.LogLine {
	line = strings.TrimRight(line, "\r")
	l := module.LogLine{Time: time.Now(), Level: module.LevelInfo, Source: pool, Text: line}
	if m := accessTimeRe.FindStringSubmatchIndex(line); m != nil {
		if t, err := time.Parse("02/Jan/2006:15:04:05 -0700", line[m[2]:m[3]]); err == nil {
			l.Time = t
			l.Text = strings.TrimSpace(line[:m[0]] + line[m[1]:])
		}
	}
	if m := accessStatusRe.FindStringSubmatch(line); m != nil {
		switch m[1][0] {
		case '5':
			l.Level = module.LevelError
		case '4':
			l.Level = module.LevelWarn
		}
	}
	return l
}

var (
	errorStampRe = regexp.MustCompile(`^\[(\d{2}-\w{3}-\d{4} \d{2}:\d{2}:\d{2})(?: [^\]]+)?\]\s*`)
	errorFpmRe   = regexp.MustCompile(`^(ERROR|ALERT|CRITICAL|WARNING|NOTICE|DEBUG):\s*`)
	errorPHPRe   = regexp.MustCompile(`^PHP (Fatal error|Parse error|Warning|Notice|Deprecated|Strict Standards)`)
)

// parseError handles both php-fpm's own messages ("WARNING: [pool www] ...")
// and PHP errors written to the same file ("PHP Fatal error: ...").
func parseError(line, pool string) module.LogLine {
	line = strings.TrimRight(line, "\r")
	l := module.LogLine{Time: time.Now(), Level: module.LevelInfo, Source: pool, Text: line}
	rest := line
	if m := errorStampRe.FindStringSubmatch(line); m != nil {
		if t, err := time.ParseInLocation("02-Jan-2006 15:04:05", m[1], time.Local); err == nil {
			l.Time = t
		}
		rest = line[len(m[0]):]
		l.Text = rest
	}
	if m := errorFpmRe.FindStringSubmatch(rest); m != nil {
		switch m[1] {
		case "ERROR", "ALERT", "CRITICAL":
			l.Level = module.LevelError
		case "WARNING":
			l.Level = module.LevelWarn
		case "DEBUG":
			l.Level = module.LevelDebug
		}
	} else if m := errorPHPRe.FindStringSubmatch(rest); m != nil {
		switch m[1] {
		case "Fatal error", "Parse error":
			l.Level = module.LevelError
		case "Warning":
			l.Level = module.LevelWarn
		}
	}
	return l
}

// parseGlobalErrorLog finds `error_log` in the [global] section of php-fpm.conf.
// "syslog" and relative paths (relative to a build-time prefix) are not files
// we can follow, so they yield "".
func parseGlobalErrorLog(data []byte) string {
	inGlobal := false
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inGlobal = strings.EqualFold(line, "[global]")
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && inGlobal && strings.TrimSpace(k) == "error_log" {
			v = unquote(stripComment(v))
			if strings.HasPrefix(v, "/") {
				return v
			}
			return ""
		}
	}
	return ""
}

// statusPoll reports whether an access-log line is stacktop's own status request.
func statusPoll(statusPath string) func(string) bool {
	if statusPath == "" {
		return nil
	}
	re := regexp.MustCompile(`"\w+ ` + regexp.QuoteMeta(statusPath) + `[?"\s]`)
	return re.MatchString
}

// followAccess tails the access log for the log widget and for the top table.
func (s *state) followAccess(ctx context.Context, p pool) {
	var observe func(string)
	if s.visible(idTop) {
		if s.topPath != p.AccessLog {
			s.top.reset()
			s.topPath = p.AccessLog
		}
		observe = s.top.add
	}
	s.followPlain(ctx, idAccess, p.AccessLog, p.Name, "this pool has no access.log; set `access.log = /var/log/php-fpm-$pool.access.log` in its pool file", parseAccess, statusPoll(p.StatusPath), observe)
}
