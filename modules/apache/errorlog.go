package apache

import (
	"regexp"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Apache 2.4: [Wed Oct 11 14:32:52.123456 2023] [core:error] [pid 12:tid 3] [client 1.2.3.4:5] AH00126: message
// Apache 2.2: [Wed Oct 11 14:32:52 2023] [error] [client 1.2.3.4] message
var errorLineRe = regexp.MustCompile(`^\[([A-Za-z]{3} [A-Za-z]{3} +\d+ \d\d:\d\d:\d\d(?:\.\d+)? \d{4})\] \[([^\]]+)\] (.*)$`)

// parseErrorLine understands the error log format; other lines pass through unchanged.
func parseErrorLine(text string, read time.Time) module.LogLine {
	l := module.LogLine{Time: read, Source: "apache.error", Text: text}
	m := errorLineRe.FindStringSubmatch(text)
	if m == nil {
		return l
	}
	for _, layout := range []string{"Mon Jan _2 15:04:05.999999 2006", "Mon Jan _2 15:04:05 2006"} {
		if t, err := time.ParseInLocation(layout, m[1], time.Local); err == nil {
			l.Time = t
			break
		}
	}
	level := m[2] // "core:error" or just "error"
	if i := strings.LastIndexByte(level, ':'); i >= 0 {
		level = level[i+1:]
	}
	l.Level = errorLevel(level)
	l.Text = m[3]
	return l
}

func errorLevel(s string) module.Level {
	switch s {
	case "trace1", "trace2", "trace3", "trace4", "trace5", "trace6", "trace7", "trace8", "debug":
		return module.LevelDebug
	case "info", "notice":
		return module.LevelInfo
	case "warn":
		return module.LevelWarn
	case "error", "crit", "alert", "emerg":
		return module.LevelError
	}
	return module.LevelUnknown
}
