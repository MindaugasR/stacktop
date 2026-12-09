package nginx

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// combinedTemplate is nginx's built-in "combined" log format.
const combinedTemplate = `$remote_addr - $remote_user [$time_local] "$request" $status $body_bytes_sent "$http_referer" "$http_user_agent"`

var varRe = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?`)

// tokenLike variables never contain spaces, so a stricter (and faster) pattern
// can be used for them.
var tokenLike = map[string]bool{
	"remote_addr": true, "status": true, "body_bytes_sent": true, "bytes_sent": true,
	"request_time": true, "request_length": true, "connection": true, "msec": true,
}

// logFormat parses access log lines written with one log_format template.
type logFormat struct {
	re             *regexp.Regexp
	vars           []string
	idx            map[string]int // variable -> capture group
	hasRequestTime bool
}

func compileFormat(template string) (*logFormat, error) {
	f := &logFormat{idx: map[string]int{}}
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, m := range varRe.FindAllStringSubmatchIndex(template, -1) {
		b.WriteString(regexp.QuoteMeta(template[last:m[0]]))
		name := template[m[2]:m[3]]
		if tokenLike[name] {
			b.WriteString(`(\S*)`)
		} else {
			b.WriteString(`(.*?)`)
		}
		if _, dup := f.idx[name]; !dup {
			f.idx[name] = len(f.vars) + 1
		}
		f.vars = append(f.vars, name)
		last = m[1]
	}
	b.WriteString(regexp.QuoteMeta(template[last:]))
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("log_format: %w", err)
	}
	if len(f.vars) == 0 {
		return nil, fmt.Errorf("log_format has no variables")
	}
	f.re = re
	_, f.hasRequestTime = f.idx["request_time"]
	return f, nil
}

// entry is one parsed access log line.
type entry struct {
	time     time.Time // zero when the format has no usable time
	remote   string
	method   string
	path     string // URI without the query string
	status   int
	bytes    int64
	duration time.Duration
	hasDur   bool
}

const timeLocalLayout = "02/Jan/2006:15:04:05 -0700"

// parse returns ok=false when the line does not match the template.
func (f *logFormat) parse(line string) (entry, bool) {
	m := f.re.FindStringSubmatch(line)
	if m == nil {
		return entry{}, false
	}
	get := func(name string) string {
		if i, ok := f.idx[name]; ok {
			return m[i]
		}
		return ""
	}
	var e entry
	e.remote = get("remote_addr")
	if r := get("request"); r != "" {
		parts := strings.SplitN(r, " ", 3)
		e.method = parts[0]
		if len(parts) > 1 {
			uri := parts[1]
			if q := strings.IndexByte(uri, '?'); q >= 0 {
				uri = uri[:q]
			}
			e.path = uri
		}
	}
	e.status, _ = strconv.Atoi(get("status"))
	e.bytes, _ = strconv.ParseInt(get("body_bytes_sent"), 10, 64)
	if s := get("request_time"); s != "" {
		if sec, err := strconv.ParseFloat(s, 64); err == nil && sec >= 0 {
			e.duration, e.hasDur = time.Duration(sec*float64(time.Second)), true
		}
	}
	switch {
	case get("time_local") != "":
		e.time, _ = time.Parse(timeLocalLayout, get("time_local"))
	case get("time_iso8601") != "":
		e.time, _ = time.Parse(time.RFC3339, get("time_iso8601"))
	case get("msec") != "":
		if sec, err := strconv.ParseFloat(get("msec"), 64); err == nil {
			e.time = time.Unix(0, int64(sec*float64(time.Second)))
		}
	}
	return e, true
}
