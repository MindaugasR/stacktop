package postgres

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Diagnose implements module.Diagnoser. It runs every query the widgets use
// and reports the outcome. Nothing it prints is data from the server: versions,
// settings, SQLSTATE codes and counts only.
func (m *Module) Diagnose(ctx context.Context, cfg module.Config) []module.Check {
	var out []module.Check
	add := func(name string, st module.CheckState, format string, a ...any) {
		out = append(out, module.Check{Name: name, State: st, Detail: fmt.Sprintf(format, a...)})
	}
	c := connection(cfg)
	add("target", module.CheckInfo, "%s", c.Display)
	d, err := m.open(ctx, c)
	if err != nil {
		add("connect", module.CheckFail, "%s", describe(c, err))
		return out
	}
	defer func() { _ = d.Close() }()
	add("connect", module.CheckPass, "connected (read-only session)")

	vars, err := d.Settings(ctx, settingNames...)
	if err != nil {
		add("settings", module.CheckFail, "pg_settings: %s", fmtErr(err))
		return out
	}
	major := verMajor(vars["server_version_num"])
	st := module.CheckInfo
	note := ""
	if major < minMajor {
		st, note = module.CheckFail, fmt.Sprintf("  (older than %d: not supported)", minMajor)
	}
	add("version", st, "%s%s", vars["server_version"], note)
	for _, k := range []string{"max_connections", "shared_buffers", "track_activities", "track_counts", "shared_preload_libraries", "log_min_duration_statement"} {
		v := vars[k]
		if v == "" {
			v = "(empty)"
		}
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && k == "shared_buffers" {
			v = humanBytes(n * 8192) // pg_settings counts in 8 kB blocks
		}
		state := module.CheckInfo
		if (k == "track_activities" || k == "track_counts") && v == "off" {
			state = module.CheckWarn
		}
		add(k, state, "%s", v)
	}

	probe := func(name string, run func() (string, error), onErr func(error) (module.CheckState, string)) {
		detail, err := run()
		if err != nil {
			state, msg := module.CheckFail, "failed: "+fmtErr(err)
			if onErr != nil {
				state, msg = onErr(err)
			}
			add(name, state, "%s", msg)
			return
		}
		add(name, module.CheckPass, "%s", detail)
	}
	probe("uptime", func() (string, error) {
		u, err := d.Uptime(ctx)
		return humanDuration(u), err
	}, nil)
	probe("sessions", func() (string, error) {
		s, err := d.Sessions(ctx)
		if err == nil && s.Unknown > 0 {
			return fmt.Sprintf("%d total, %d of other roles hidden (GRANT pg_monitor to see them)", s.Total, s.Unknown), nil
		}
		return fmt.Sprintf("%d total, %d active, %d idle in transaction", s.Total, s.Active, s.IdleInTx), err
	}, nil)
	probe("running queries", func() (string, error) {
		bs, err := d.Activity(ctx, true)
		hidden := 0
		for _, b := range bs {
			if b.Hidden {
				hidden++
			}
		}
		if hidden > 0 {
			return fmt.Sprintf("%d sessions, statement text hidden for %d (not pg_read_all_stats)", len(bs), hidden), err
		}
		return fmt.Sprintf("%d sessions", len(bs)), err
	}, nil)
	probe("databases", func() (string, error) {
		ds, err := d.Databases(ctx)
		noSize := 0
		for _, x := range ds {
			if x.Size < 0 {
				noSize++
			}
		}
		return fmt.Sprintf("%d databases (size unknown for %d: no CONNECT)", len(ds), noSize), err
	}, nil)
	probe("lock waits", func() (string, error) {
		l, err := d.Locks(ctx)
		return fmt.Sprintf("%d waiting", len(l)), err
	}, nil)
	probe("pg_stat_statements", func() (string, error) {
		s, err := d.Statements(ctx, 5)
		return fmt.Sprintf("%d statements recorded", len(s)), err
	}, func(err error) (module.CheckState, string) {
		return module.CheckWarn, describeStatementsErr(err, vars["shared_preload_libraries"])
	})
	probe("tables", func() (string, error) {
		t, err := d.Tables(ctx, 5)
		return fmt.Sprintf("%d user tables in the connected database (top 5 read)", len(t)), err
	}, nil)
	probe("replication", func() (string, error) {
		r, err := d.Replication(ctx)
		switch {
		case err != nil:
			return "", err
		case r.Recovery:
			return "replica", nil
		}
		return fmt.Sprintf("primary, %d replica(s) visible", len(r.Replicas)), nil
	}, nil)
	if !strings.Contains(vars["shared_preload_libraries"], "pg_stat_statements") {
		add("hint", module.CheckInfo, "top statements needs pg_stat_statements in shared_preload_libraries")
	}
	return out
}
