package redis

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// info is a parsed INFO reply: every "key:value" line, by name.
type info map[string]string

func parseInfo(s string) info {
	m := info{}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' {
			continue
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			m[k] = v
		}
	}
	return m
}

func (i info) str(k string) string { return i[k] }

func (i info) num(k string) float64 {
	f, _ := strconv.ParseFloat(i[k], 64)
	return f
}

func (i info) int(k string) int64 { return int64(i.num(k)) }

// fields splits "a=1,b=2" values (keyspace, commandstats, replica lines).
func fields(v string) map[string]string {
	out := map[string]string{}
	for _, p := range strings.Split(v, ",") {
		if k, val, ok := strings.Cut(p, "="); ok {
			out[k] = val
		}
	}
	return out
}

func fnum(m map[string]string, k string) float64 {
	f, _ := strconv.ParseFloat(m[k], 64)
	return f
}

type dbStat struct {
	name          string
	keys, expires int64
	avgTTL        time.Duration
}

// keyspace lists the databases that hold keys, in numeric order.
func (i info) keyspace() []dbStat {
	var out []dbStat
	for k, v := range i {
		if !strings.HasPrefix(k, "db") || len(k) < 3 || k[2] < '0' || k[2] > '9' {
			continue
		}
		f := fields(v)
		out = append(out, dbStat{name: k, keys: int64(fnum(f, "keys")), expires: int64(fnum(f, "expires")),
			avgTTL: time.Duration(fnum(f, "avg_ttl")) * time.Millisecond})
	}
	sort.Slice(out, func(a, b int) bool {
		x, _ := strconv.Atoi(out[a].name[2:])
		y, _ := strconv.Atoi(out[b].name[2:])
		return x < y
	})
	return out
}

func (i info) totalKeys() int64 {
	var n int64
	for _, d := range i.keyspace() {
		n += d.keys
	}
	return n
}

type cmdStat struct {
	name          string
	calls, usec   float64
	failed, rejec float64
}

// commandStats are the per-command counters since the server started (INFO commandstats).
func (i info) commandStats() []cmdStat {
	var out []cmdStat
	for k, v := range i {
		name, ok := strings.CutPrefix(k, "cmdstat_")
		if !ok {
			continue
		}
		f := fields(v)
		out = append(out, cmdStat{name: name, calls: fnum(f, "calls"), usec: fnum(f, "usec"),
			failed: fnum(f, "failed_calls"), rejec: fnum(f, "rejected_calls")})
	}
	return out
}

type errStat struct {
	name  string
	count float64
}

func (i info) errorStats() []errStat {
	var out []errStat
	for k, v := range i {
		if name, ok := strings.CutPrefix(k, "errorstat_"); ok {
			out = append(out, errStat{name, fnum(fields(v), "count")})
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].count != out[b].count {
			return out[a].count > out[b].count
		}
		return out[a].name < out[b].name
	})
	return out
}

// replicas are the "slaveN:ip=…,port=…,state=…,offset=…,lag=…" lines of a primary.
func (i info) replicas() []string {
	var keys []string
	for k := range i {
		if strings.HasPrefix(k, "slave") && len(k) > 5 && k[5] >= '0' && k[5] <= '9' {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		f := fields(i[k])
		out = append(out, fmt.Sprintf("%s:%s %s lag %ss", f["ip"], f["port"], f["state"], f["lag"]))
	}
	return out
}

// clientLine is one line of CLIENT LIST: space separated key=value pairs.
func clientLine(l string) map[string]string {
	m := map[string]string{}
	for _, p := range strings.Fields(l) {
		if k, v, ok := strings.Cut(p, "="); ok {
			m[k] = v
		}
	}
	return m
}

func fmtDur(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

func fmtMicros(us float64) string {
	switch {
	case us >= 1e6:
		return fmt.Sprintf("%.2fs", us/1e6)
	case us >= 1e3:
		return fmt.Sprintf("%.1fms", us/1e3)
	}
	return fmt.Sprintf("%.0fµs", us)
}

func fmtCount(v float64) string {
	switch {
	case v >= 1e9:
		return fmt.Sprintf("%.1fG", v/1e9)
	case v >= 1e6:
		return fmt.Sprintf("%.1fM", v/1e6)
	case v >= 1e4:
		return fmt.Sprintf("%.1fk", v/1e3)
	}
	return fmt.Sprintf("%.0f", v)
}

// publishCalls counts PUBLISH and SPUBLISH calls since the server started.
func publishCalls(in info) float64 {
	var n float64
	for _, c := range in.commandStats() {
		if c.name == "publish" || c.name == "spublish" {
			n += c.calls
		}
	}
	return n
}
