package redis

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Diagnose implements module.Diagnoser. It sends every command the widgets use
// and reports the outcome. Nothing it prints is data from the server: versions,
// settings, error replies and counts only. Key names, values and client
// addresses never appear.
func (m *Module) Diagnose(ctx context.Context, cfg module.Config) []module.Check {
	var out []module.Check
	add := func(name string, st module.CheckState, format string, a ...any) {
		out = append(out, module.Check{Name: name, State: st, Detail: fmt.Sprintf(format, a...)})
	}
	s := settingsFrom(cfg)
	add("target", module.CheckInfo, "%s", s.addr)
	c, err := dial(ctx, s.addr, s.tls, ioTimeout)
	if err != nil {
		add("connect", module.CheckFail, "%s", describe(s.addr, err))
		return out
	}
	defer c.Close()
	if err := c.Auth(s.user, s.pass); err != nil {
		add("connect", module.CheckFail, "%s", describe(s.addr, err))
		return out
	}
	add("connect", module.CheckPass, "connected")

	raw, err := readInfo(c)
	if err != nil {
		var se serverError
		if errors.As(err, &se) {
			add("info", module.CheckFail, "%s (the user needs +info)", string(se))
		} else {
			add("info", module.CheckFail, "%v", err)
		}
		return out
	}
	in := parseInfo(asString(raw))
	add("version", module.CheckInfo, "Redis %s (%s, %s)", in.str("redis_version"), in.str("role"), in.str("redis_mode"))
	add("memory", module.CheckInfo, "%s used, maxmemory %s, policy %s", module.FormatBytes(in.num("used_memory")), maxmem(in.num("maxmemory")), in.str("maxmemory_policy"))
	add("clients", module.CheckInfo, "%d connected", in.int("connected_clients"))
	if !strings.Contains(asString(raw), "cmdstat_") {
		add("commandstats", module.CheckWarn, "INFO has no commandstats: busiest commands will be empty")
	}

	probe := func(name string, args []string, describeOK func(any) string, hint string) any {
		v, err := c.Do(args...)
		if err != nil {
			var se serverError
			if errors.As(err, &se) {
				add(name, module.CheckWarn, "%s (%s)", string(se), hint)
			} else {
				add(name, module.CheckFail, "%v", err)
			}
			return nil
		}
		add(name, module.CheckPass, "%s", describeOK(v))
		return v
	}
	count := func(what string) func(any) string {
		return func(v any) string {
			l, _ := v.([]any)
			return fmt.Sprintf("%d %s", len(l), what)
		}
	}
	probe("slow log", []string{"SLOWLOG", "GET", "5"}, count("entries"), "needs the slowlog command")
	probe("client list", []string{"CLIENT", "LIST"}, func(v any) string {
		return fmt.Sprintf("%d clients", strings.Count(strings.TrimSpace(asString(v)), "\n")+1)
	}, "needs the client command")
	probe("pub/sub channels", []string{"PUBSUB", "CHANNELS"}, count("active channels"), "needs the pubsub command")
	scanStreams(c, add)
	if in.str("role") == "slave" || in.str("role") == "master" {
		add("replication", module.CheckPass, "%s, %d replicas connected", in.str("role"), in.int("connected_slaves"))
	}
	return out
}

func maxmem(v float64) string {
	if v == 0 {
		return "none"
	}
	return module.FormatBytes(v)
}

// scanStreams looks for streams the way the streams widget does (a bounded
// SCAN) and says whether that finds any, since on a big keyspace it may not.
func scanStreams(c *conn, add func(string, module.CheckState, string, ...any)) {
	cursor, seen, found, typed := "0", 0, 0, true
	for {
		args := []string{"SCAN", cursor, "COUNT", "500"}
		if typed {
			args = append(args, "TYPE", "stream")
		}
		raw, err := c.Do(args...)
		if err != nil {
			if typed && strings.Contains(err.Error(), "syntax") {
				typed, cursor, seen, found = false, "0", 0, 0
				continue
			}
			add("streams", module.CheckWarn, "%s (needs SCAN; list streams by name with modules.redis.streams)", err)
			return
		}
		r, _ := raw.([]any)
		if len(r) < 2 {
			break
		}
		cursor = asString(r[0])
		keys, _ := r[1].([]any)
		for _, k := range keys {
			if !typed {
				if t, err := c.Do("TYPE", asString(k)); err != nil || asString(t) != "stream" {
					continue
				}
			}
			found++
		}
		seen += 500
		if cursor == "0" || seen >= streamScanKeys || found >= 200 {
			break
		}
	}
	switch {
	case found > 0:
		add("streams", module.CheckPass, "%d streams found", found)
	case cursor != "0":
		add("streams", module.CheckInfo, "none found in the first %d keys; if you have streams list them with modules.redis.streams", seen)
	default:
		add("streams", module.CheckPass, "no streams")
	}
	if !typed {
		add("streams scan", module.CheckInfo, "SCAN ... TYPE needs Redis 6: before that every key is asked for its type (slower on big keyspaces)")
	}
}
