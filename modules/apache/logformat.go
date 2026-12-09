package apache

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/weblog"
)

// Apache's two stock formats. "combined" is what Debian/Ubuntu and RHEL log with.
const (
	combinedTemplate = `%h %l %u %t "%r" %>s %O "%{Referer}i" "%{User-Agent}i"`
	commonTemplate   = `%h %l %u %t "%r" %>s %b`
	timeLayout       = "02/Jan/2006:15:04:05 -0700"
)

// directive is `%[modifiers]{arg}letter`.
var directiveRe = regexp.MustCompile(`%[<>!,0-9]*(?:\{([^}]*)\})?([A-Za-z%])`)

// logFormat parses access-log lines written with one LogFormat template.
type logFormat struct {
	re          *regexp.Regexp
	idx         map[string]int // field -> capture group
	hasDuration bool
	durUnit     time.Duration
}

// compileFormat turns a LogFormat template into a regular expression.
// Directives stacktop does not use are matched loosely and ignored.
func compileFormat(template string) (*logFormat, error) {
	f := &logFormat{idx: map[string]int{}}
	var b strings.Builder
	b.WriteString("^")
	last, groups := 0, 0
	for _, m := range directiveRe.FindAllStringSubmatchIndex(template, -1) {
		b.WriteString(regexp.QuoteMeta(template[last:m[0]]))
		last = m[1]
		arg := ""
		if m[2] >= 0 {
			arg = template[m[2]:m[3]]
		}
		letter := template[m[4]:m[5]]
		if letter == "%" {
			b.WriteString("%")
			continue
		}
		field, pattern := fieldOf(letter, arg)
		groups++
		b.WriteString("(" + pattern + ")")
		if field == "" {
			continue
		}
		if _, dup := f.idx[field]; !dup {
			f.idx[field] = groups
		}
		switch field {
		case "duration_us":
			f.durUnit = time.Microsecond
		case "duration_ms":
			f.durUnit = time.Millisecond
		case "duration_s":
			f.durUnit = time.Second
		}
	}
	if groups == 0 {
		return nil, fmt.Errorf("log_format has no directives")
	}
	b.WriteString(regexp.QuoteMeta(template[last:]))
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("log_format: %w", err)
	}
	f.re = re
	f.hasDuration = f.durUnit != 0
	return f, nil
}

// fieldOf names the stacktop field a directive fills and the pattern that matches it.
func fieldOf(letter, arg string) (field, pattern string) {
	const token = `\S*`
	switch letter {
	case "h", "a":
		return "remote", token
	case "t":
		if arg == "" || strings.HasPrefix(arg, "begin:") || arg == "%d/%b/%Y:%H:%M:%S %z" {
			return "time", `\[[^\]]*\]`
		}
		return "", `\[[^\]]*\]|\S+`
	case "r":
		return "request", `.*?`
	case "m":
		return "method", token
	case "U":
		return "path", token
	case "s":
		return "status", token
	case "b", "B", "O":
		return "bytes", token
	case "D":
		return "duration_us", token
	case "T":
		switch arg {
		case "ms":
			return "duration_ms", token
		case "us":
			return "duration_us", token
		}
		return "duration_s", token
	case "i":
		return "", `.*?`
	}
	return "", `.*?`
}

// parse returns ok=false when the line does not match the template.
func (f *logFormat) parse(line string) (weblog.Entry, bool) {
	m := f.re.FindStringSubmatch(line)
	if m == nil {
		return weblog.Entry{}, false
	}
	get := func(name string) string {
		if i, ok := f.idx[name]; ok {
			return m[i]
		}
		return ""
	}
	var e weblog.Entry
	e.Remote = get("remote")
	e.Method, e.Path = get("method"), get("path")
	if r := get("request"); r != "" {
		parts := strings.SplitN(r, " ", 3)
		e.Method = parts[0]
		if len(parts) > 1 {
			e.Path = parts[1]
		}
	}
	if q := strings.IndexByte(e.Path, '?'); q >= 0 {
		e.Path = e.Path[:q]
	}
	e.Status, _ = strconv.Atoi(get("status"))
	e.Bytes, _ = strconv.ParseInt(get("bytes"), 10, 64) // "-" means none
	if t := strings.Trim(get("time"), "[]"); t != "" {
		e.Time, _ = time.Parse(timeLayout, t)
	}
	for _, d := range []struct {
		field string
		unit  time.Duration
	}{{"duration_us", time.Microsecond}, {"duration_ms", time.Millisecond}, {"duration_s", time.Second}} {
		if s := get(d.field); s != "" {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil && n >= 0 {
				e.Duration, e.HasDur = time.Duration(n)*d.unit, true
			}
			break
		}
	}
	return e, true
}
