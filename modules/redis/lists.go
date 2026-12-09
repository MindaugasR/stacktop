package redis

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// slowEntry is one SLOWLOG GET entry.
type slowEntry struct {
	id     int64
	at     time.Time
	micros int64
	args   []string
	client string
	name   string
}

func parseSlow(v any) []slowEntry {
	list, _ := v.([]any)
	var out []slowEntry
	for _, e := range list {
		f, ok := e.([]any)
		if !ok || len(f) < 4 {
			continue
		}
		s := slowEntry{id: asInt(f[0]), at: time.Unix(asInt(f[1]), 0), micros: asInt(f[2])}
		if a, ok := f[3].([]any); ok {
			for _, x := range a {
				s.args = append(s.args, asString(x))
			}
		}
		if len(f) > 4 {
			s.client = asString(f[4])
		}
		if len(f) > 5 {
			s.name = asString(f[5])
		}
		out = append(out, s)
	}
	return out
}

// command renders the arguments. By default only the command and its key are
// shown: the rest are values that may be private.
func (s slowEntry) command(redact bool, mask func(string) string) string {
	if len(s.args) == 0 {
		return ""
	}
	cmd := strings.ToUpper(s.args[0])
	switch cmd {
	case "AUTH", "HELLO", "MIGRATE", "ACL", "CONFIG":
		return cmd + " …"
	}
	if redact {
		switch len(s.args) {
		case 1:
			return cmd
		case 2:
			return cmd + " " + s.args[1]
		}
		return fmt.Sprintf("%s %s … (%d more)", cmd, s.args[1], len(s.args)-2)
	}
	line := cmd + " " + strings.Join(s.args[1:], " ")
	if r := []rune(line); len(r) > 300 {
		line = string(r[:300]) + "…"
	}
	return mask(line)
}

func (p *poller) pollSlow() {
	raw, err := p.c.Do("SLOWLOG", "GET", strconv.Itoa(max(p.s.slowKeep, 1)))
	if err != nil {
		var se serverError
		if errors.As(err, &se) && !p.slowInit {
			p.slowInit = true
			p.m.rt.Emit.Emit(idSlow, module.LogLine{Level: module.LevelWarn, Text: "cannot read the slow log: " + string(se)})
		}
		return
	}
	es := parseSlow(raw)
	sort.Slice(es, func(i, j int) bool { return es[i].id < es[j].id }) // oldest first
	first := !p.slowInit
	p.slowInit = true
	for _, e := range es {
		if !first && e.id <= p.slowSeen {
			continue
		}
		p.slowSeen = max(p.slowSeen, e.id)
		lvl := module.LevelInfo
		if e.micros >= 100_000 {
			lvl = module.LevelWarn
		}
		src := e.client
		if e.name != "" {
			src = e.name
		}
		p.m.rt.Emit.Emit(idSlow, module.LogLine{Time: e.at, Level: lvl, Source: src,
			Text: fmt.Sprintf("%7s  %s", fmtMicros(float64(e.micros)), e.command(p.s.redact, p.m.rt.Services.Mask))})
	}
}

func (p *poller) pollClients() {
	raw, err := p.c.Do("CLIENT", "LIST")
	if err != nil {
		var se serverError
		if errors.As(err, &se) {
			p.m.rt.Emit.Emit(idClientList, module.TableData{Columns: []module.Column{{Title: "CLIENTS"}},
				Rows: [][]module.Cell{{{Text: "cannot list clients: " + string(se), Severity: module.SevWarn}}}})
		}
		return
	}
	type cl struct {
		m    map[string]string
		idle int
		id   int
	}
	var cs []cl
	for _, l := range strings.Split(asString(raw), "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		m := clientLine(l)
		idle, _ := strconv.Atoi(m["idle"])
		id, _ := strconv.Atoi(m["id"])
		cs = append(cs, cl{m, idle, id})
	}
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].idle != cs[j].idle {
			return cs[i].idle < cs[j].idle
		}
		return cs[i].id < cs[j].id
	})
	total := len(cs)
	if lim := p.s.clientsKeep; lim > 0 && len(cs) > lim {
		cs = cs[:lim]
	}
	td := module.TableData{Columns: []module.Column{{Title: "ID", Align: module.AlignRight}, {Title: "ADDRESS"}, {Title: "NAME"},
		{Title: "AGE", Align: module.AlignRight}, {Title: "IDLE", Align: module.AlignRight}, {Title: "DB", Align: module.AlignRight},
		{Title: "LAST COMMAND"}, {Title: "MEMORY", Align: module.AlignRight}}}
	for _, c := range cs {
		mem := c.m["tot-mem"]
		if mem == "" {
			mem = c.m["omem"]
		}
		mb, _ := strconv.ParseFloat(mem, 64)
		age, _ := strconv.Atoi(c.m["age"])
		td.Rows = append(td.Rows, []module.Cell{{Text: c.m["id"]}, {Text: c.m["addr"]}, {Text: c.m["name"]},
			{Text: fmtDur(time.Duration(age) * time.Second)}, {Text: fmtDur(time.Duration(c.idle) * time.Second)},
			{Text: c.m["db"]}, {Text: c.m["cmd"]}, {Text: module.FormatBytes(mb)}})
	}
	if total > len(cs) {
		td.Rows = append(td.Rows, []module.Cell{{}, {Text: fmt.Sprintf("… and %d more (clients_limit)", total-len(cs))}, {}, {}, {}, {}, {}, {}})
	}
	p.m.rt.Emit.Emit(idClientList, td)
}
