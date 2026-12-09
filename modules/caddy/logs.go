package caddy

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/weblog"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// accessRecord is the part of Caddy's JSON access log stacktop uses.
type accessRecord struct {
	Level   string   `json:"level"`
	TS      float64  `json:"ts"`
	Logger  string   `json:"logger"`
	Msg     string   `json:"msg"`
	Status  int      `json:"status"`
	Size    int64    `json:"size"`
	Dur     *float64 `json:"duration"`
	Request struct {
		RemoteIP string `json:"remote_ip"`
		ClientIP string `json:"client_ip"`
		Method   string `json:"method"`
		Host     string `json:"host"`
		URI      string `json:"uri"`
	} `json:"request"`
}

func fromUnix(ts float64) time.Time {
	if ts <= 0 {
		return time.Time{}
	}
	return time.Unix(0, int64(ts*float64(time.Second)))
}

// parseAccess understands one JSON access log line.
func parseAccess(line string) (weblog.Entry, bool) {
	if !strings.HasPrefix(line, "{") {
		return weblog.Entry{}, false
	}
	var r accessRecord
	if err := json.Unmarshal([]byte(line), &r); err != nil || r.Request.Method == "" || r.Status == 0 {
		return weblog.Entry{}, false
	}
	e := weblog.Entry{Time: fromUnix(r.TS), Status: r.Status, Method: r.Request.Method, Bytes: r.Size}
	e.Remote = r.Request.ClientIP
	if e.Remote == "" {
		e.Remote = r.Request.RemoteIP
	}
	e.Path = r.Request.URI
	if q := strings.IndexByte(e.Path, '?'); q >= 0 {
		e.Path = e.Path[:q]
	}
	if r.Dur != nil && *r.Dur >= 0 {
		e.Duration, e.HasDur = time.Duration(*r.Dur*float64(time.Second)), true
	}
	return e, true
}

func isAccessLogger(l string) bool { return strings.HasPrefix(l, "http.log.access") }

// accessLine renders an access record as one readable line for the log widget.
func accessLine(line string, read time.Time) module.LogLine {
	l := module.LogLine{Time: read, Source: "caddy.access", Text: line, Level: module.LevelInfo}
	e, ok := parseAccess(line)
	if !ok {
		return l
	}
	if !e.Time.IsZero() {
		l.Time = e.Time
	}
	switch {
	case e.Status >= 500:
		l.Level = module.LevelError
	case e.Status >= 400:
		l.Level = module.LevelWarn
	}
	var r accessRecord
	_ = json.Unmarshal([]byte(line), &r)
	l.Text = fmt.Sprintf("%s %s %s%s %d %s", e.Remote, e.Method, r.Request.Host, r.Request.URI, e.Status, module.FormatBytes(float64(e.Bytes)))
	if e.HasDur {
		l.Text += fmt.Sprintf(" %dms", e.Duration.Milliseconds())
	}
	return l
}

func level(s string) module.Level {
	switch strings.ToLower(s) {
	case "debug":
		return module.LevelDebug
	case "info":
		return module.LevelInfo
	case "warn":
		return module.LevelWarn
	case "error", "dpanic", "panic", "fatal":
		return module.LevelError
	}
	return module.LevelUnknown
}

// parseRuntimeLine understands Caddy's JSON runtime log. It reports skip=true
// for access records, which belong to the access widgets. Lines that are not
// JSON (the console encoder) pass through unchanged.
func parseRuntimeLine(text string, read time.Time) (l module.LogLine, skip bool) {
	l = module.LogLine{Time: read, Source: "caddy.error", Text: text}
	if !strings.HasPrefix(text, "{") {
		return l, false
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		return l, false
	}
	logger, _ := m["logger"].(string)
	if isAccessLogger(logger) {
		return l, true
	}
	if ts, ok := m["ts"].(float64); ok {
		l.Time = fromUnix(ts)
	}
	lv, _ := m["level"].(string)
	l.Level = level(lv)
	msg, _ := m["msg"].(string)
	var b strings.Builder
	if logger != "" {
		b.WriteString(logger + ": ")
	}
	b.WriteString(msg)
	keys := make([]string, 0, len(m))
	for k := range m {
		switch k {
		case "level", "ts", "logger", "msg":
		default:
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, _ := json.Marshal(m[k])
		fmt.Fprintf(&b, " %s=%s", k, v)
	}
	l.Text = b.String()
	return l, false
}
