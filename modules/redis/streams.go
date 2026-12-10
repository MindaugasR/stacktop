package redis

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

const (
	streamScanEvery = 10 * time.Second
	streamScanKeys  = 5000 // SCAN COUNT work per refresh at most
)

type streamInfo struct {
	name   string
	length int64
	groups int64
	last   string
	first  string
}

// pairs turns a flat RESP2 reply [k, v, k, v …] into a map.
func pairs(v any) map[string]any {
	list, _ := v.([]any)
	m := map[string]any{}
	for i := 0; i+1 < len(list); i += 2 {
		m[asString(list[i])] = list[i+1]
	}
	return m
}

// findStreams lists keys of type stream, either the ones named in `streams` or
// found by scanning. The scan is bounded and incremental on the server (SCAN),
// and repeated only every few seconds.
func (p *poller) findStreams() ([]string, error) {
	if names := p.m.rt.Config.Strings("streams"); len(names) > 0 {
		return names, nil
	}
	if time.Since(p.streamsAt) < streamScanEvery && p.streamNames != nil {
		return p.streamNames, nil
	}
	var out []string
	cursor, seen := "0", 0
	filter := !p.noScanType
	for {
		args := []string{"SCAN", cursor, "COUNT", "500"}
		if filter {
			args = append(args, "TYPE", "stream")
		}
		raw, err := p.c.Do(args...)
		var se serverError
		if err != nil && filter && errors.As(err, &se) && strings.Contains(string(se), "syntax") {
			// Redis before 6.0 has no SCAN ... TYPE: scan everything and ask each key
			p.noScanType, filter = true, false
			cursor, seen, out = "0", 0, nil
			continue
		}
		if err != nil {
			return nil, err
		}
		r, _ := raw.([]any)
		if len(r) < 2 {
			break
		}
		cursor = asString(r[0])
		keys, _ := r[1].([]any)
		for _, k := range keys {
			if !filter {
				if typ, err := p.c.Do("TYPE", asString(k)); err != nil || asString(typ) != "stream" {
					continue
				}
			}
			out = append(out, asString(k))
		}
		seen += 500
		if cursor == "0" || seen >= streamScanKeys || len(out) >= 200 {
			break
		}
	}
	sort.Strings(out)
	p.streamNames, p.streamsAt = out, time.Now()
	return out, nil
}

func (p *poller) pollStreams() {
	names, err := p.findStreams()
	if err != nil {
		td := refused("streams", err)
		p.emit(idStreams, td)
		p.emit(idConsumers, td)
		return
	}
	st := module.TableData{Columns: []module.Column{{Title: "STREAM"}, {Title: "LENGTH", Align: module.AlignRight},
		{Title: "GROUPS", Align: module.AlignRight}, {Title: "FIRST ID"}, {Title: "LAST ID"}, {Title: "LAST ENTRY", Align: module.AlignRight}}}
	cg := module.TableData{Columns: []module.Column{{Title: "STREAM"}, {Title: "GROUP"}, {Title: "CONSUMERS", Align: module.AlignRight},
		{Title: "PENDING", Align: module.AlignRight}, {Title: "LAG", Align: module.AlignRight}, {Title: "LAST DELIVERED"}}}
	for _, name := range names {
		raw, err := p.c.Do("XINFO", "STREAM", name)
		if err != nil {
			continue // gone since the scan, or not a stream
		}
		m := pairs(raw)
		si := streamInfo{name: name, length: asInt(m["length"]), groups: asInt(m["groups"]), last: asString(m["last-generated-id"])}
		if fe, ok := m["first-entry"].([]any); ok && len(fe) > 0 {
			si.first = asString(fe[0])
		}
		age := ""
		if ms := idMillis(si.last); ms > 0 {
			age = fmtDur(time.Since(time.UnixMilli(ms))) + " ago"
		}
		st.Rows = append(st.Rows, []module.Cell{{Text: si.name}, {Text: fmtCount(float64(si.length))}, {Text: fmt.Sprint(si.groups)},
			{Text: si.first}, {Text: si.last}, {Text: age}})
		if si.groups == 0 {
			continue
		}
		graw, err := p.c.Do("XINFO", "GROUPS", name)
		if err != nil {
			continue
		}
		gl, _ := graw.([]any)
		for _, g := range gl {
			gm := pairs(g)
			lag := "-"
			if v, ok := gm["lag"]; ok && v != nil {
				lag = fmtCount(float64(asInt(v)))
			}
			pending := asInt(gm["pending"])
			sev := module.SevNone
			if pending > 1000 {
				sev = module.SevWarn
			}
			cg.Rows = append(cg.Rows, []module.Cell{{Text: name}, {Text: asString(gm["name"])}, {Text: fmt.Sprint(asInt(gm["consumers"]))},
				{Text: fmtCount(float64(pending)), Severity: sev}, {Text: lag}, {Text: asString(gm["last-delivered-id"])}})
		}
	}
	if len(st.Rows) == 0 {
		st.Rows = [][]module.Cell{{{Text: "no streams found"}, {}, {}, {}, {}, {}}}
	}
	if len(cg.Rows) == 0 {
		cg.Rows = [][]module.Cell{{{Text: "no consumer groups"}, {}, {}, {}, {}, {}}}
	}
	p.emit(idStreams, st)
	p.emit(idConsumers, cg)
}

// idMillis is the millisecond timestamp at the front of a stream id ("1700000000000-0").
func idMillis(id string) int64 {
	ms, _, _ := strings.Cut(id, "-")
	var n int64
	if _, err := fmt.Sscan(ms, &n); err != nil {
		return 0
	}
	return n
}
