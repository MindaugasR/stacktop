package mysql

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Diagnose implements module.Diagnoser. It runs every query the widgets use
// and reports the outcome. Nothing it prints is data from the server: versions,
// settings, error numbers and counts only.
func (m *Module) Diagnose(ctx context.Context, cfg module.Config) []module.Check {
	var out []module.Check
	add := func(name string, st module.CheckState, format string, a ...any) {
		out = append(out, module.Check{Name: name, State: st, Detail: fmt.Sprintf(format, a...)})
	}
	c, err := connectionFor(cfg)
	if err != nil {
		add("target", module.CheckFail, "%v", err)
		return out
	}
	add("target", module.CheckInfo, "%s", c.Display)
	d, err := m.open(c)
	if err != nil {
		add("connect", module.CheckFail, "%s", describe(c, err))
		return out
	}
	defer func() { _ = d.Close() }()
	vars, err := d.Variables(ctx, "version", "version_comment", "max_connections", "slow_query_log", "long_query_time", "log_output", "log_error", "performance_schema", "innodb_buffer_pool_size")
	if err != nil {
		add("connect", module.CheckFail, "%s", describe(c, err))
		return out
	}
	add("connect", module.CheckPass, "connected")
	add("version", module.CheckInfo, "%s %s", vars["version"], short(vars["version_comment"]))
	for _, k := range []string{"max_connections", "innodb_buffer_pool_size", "slow_query_log", "long_query_time", "log_output", "log_error", "performance_schema"} {
		v := vars[k]
		if v == "" {
			v = "(empty)"
		}
		if n, err := strconv.ParseFloat(v, 64); err == nil && k == "innodb_buffer_pool_size" {
			v = module.FormatBytes(n)
		}
		state := module.CheckInfo
		if k == "performance_schema" && (v == "OFF" || v == "0") {
			state = module.CheckWarn
		}
		add(k, state, "%s", v)
	}

	probe := func(name string, run func() (string, error), onErr func(error) (module.CheckState, string)) {
		detail, err := run()
		if err != nil {
			state, msg := module.CheckFail, "failed: "+err.Error()
			if onErr != nil {
				state, msg = onErr(err)
			}
			add(name, state, "%s", msg)
			return
		}
		add(name, module.CheckPass, "%s", detail)
	}
	warn := func(hint string) func(error) (module.CheckState, string) {
		return func(err error) (module.CheckState, string) {
			return module.CheckWarn, err.Error() + " (" + hint + ")"
		}
	}
	probe("status", func() (string, error) {
		st, err := d.Status(ctx)
		return fmt.Sprintf("%d counters", len(st)), err
	}, nil)
	probe("running queries", func() (string, error) {
		ths, err := d.Processlist(ctx)
		return fmt.Sprintf("%d threads executing", len(ths)), err
	}, warn("needs PROCESS to see other users' threads"))
	probe("top statements", func() (string, error) {
		ds, err := d.Digests(ctx, 5)
		return fmt.Sprintf("%d statements recorded", len(ds)), err
	}, warn("needs performance_schema=ON and SELECT on performance_schema"))
	probe("query history", func() (string, error) {
		h, err := d.History(ctx)
		return fmt.Sprintf("%d finished statements", len(h)), err
	}, func(err error) (module.CheckState, string) {
		if errors.Is(err, errHistoryOff) {
			return module.CheckWarn, "the events_statements_history consumer is disabled"
		}
		return module.CheckWarn, err.Error() + " (needs SELECT on performance_schema)"
	})
	probe("lock waits", func() (string, error) {
		l, err := d.Locks(ctx)
		return fmt.Sprintf("%d waiting", len(l)), err
	}, warn("needs PROCESS and SELECT on performance_schema"))
	probe("tables", func() (string, error) {
		t, err := d.Sizes(ctx, 5)
		return fmt.Sprintf("%d tables visible (top 5 read)", len(t)), err
	}, nil)
	probe("replication", func() (string, error) {
		r, err := d.Replication(ctx)
		if err != nil {
			return "", err
		}
		if len(r) == 0 {
			return "not a replica", nil
		}
		return "replica", nil
	}, warn("needs REPLICATION CLIENT"))
	probe("tracked memory", func() (string, error) {
		n, err := d.TrackedMemory(ctx)
		return module.FormatBytes(float64(n)), err
	}, warn("needs SELECT on performance_schema"))

	switch out2 := strings.ToUpper(vars["log_output"]); {
	case !(strings.EqualFold(vars["slow_query_log"], "ON") || vars["slow_query_log"] == "1"):
		add("slow log", module.CheckInfo, "the slow query log is off (SET GLOBAL slow_query_log = 'ON')")
	case strings.Contains(out2, "TABLE"):
		probe("slow log", func() (string, error) {
			r, err := d.SlowTable(ctx, "")
			return fmt.Sprintf("mysql.slow_log readable, %d entries in the last hour", len(r)), err
		}, warn("needs SELECT on mysql.slow_log"))
	default:
		add("slow log", module.CheckInfo, "read from a file on the server (%s)", out2)
	}
	if vars["log_error"] == "" || !strings.HasPrefix(vars["log_error"], "/") {
		probe("error log", func() (string, error) {
			r, err := d.ErrorTable(ctx, "")
			return fmt.Sprintf("performance_schema.error_log readable, %d recent entries", len(r)), err
		}, warn("MySQL 8.0.22+ only"))
	} else {
		add("error log", module.CheckInfo, "file %s", vars["log_error"])
	}
	return out
}
