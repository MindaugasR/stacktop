package mongodb

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Diagnose implements module.Diagnoser. It runs every command the widgets use
// and reports the outcome. Nothing it prints is data from the server:
// versions, counts and error codes only.
func (m *Module) Diagnose(ctx context.Context, cfg module.Config) []module.Check {
	var out []module.Check
	add := func(name string, st module.CheckState, format string, a ...any) {
		out = append(out, module.Check{Name: name, State: st, Detail: fmt.Sprintf(format, a...)})
	}
	c := connection(cfg)
	add("target", module.CheckInfo, "%s%s", c.Display, map[bool]string{true: "  (this node only)", false: ""}[c.Direct])
	d, err := m.open(ctx, c)
	if err != nil {
		add("connect", module.CheckFail, "%s", describe(c, err))
		return out
	}
	defer func() { _ = d.Close() }()
	add("connect", module.CheckPass, "connected")

	i, err := d.Info(ctx)
	if err != nil {
		add("buildInfo/hello", module.CheckFail, "%s%s", fmtErr(err), hintFor(err))
		return out
	}
	st, note := module.CheckInfo, ""
	if verMajor(i.Version) < minMajor {
		st, note = module.CheckFail, fmt.Sprintf("  (older than %d.x: not supported)", minMajor)
	}
	add("version", st, "%s%s", i.Version, note)
	role := i.Role
	if i.SetName != "" {
		role += " of replica set " + i.SetName
	}
	add("role", module.CheckInfo, "%s", role)

	probe := func(name string, run func() (string, error), onErr func(error) (module.CheckState, string)) {
		detail, err := run()
		if err != nil {
			state, msg := module.CheckFail, "failed: "+fmtErr(err)+hintFor(err)
			if onErr != nil {
				state, msg = onErr(err)
			}
			add(name, state, "%s", msg)
			return
		}
		add(name, module.CheckPass, "%s", detail)
	}
	probe("serverStatus", func() (string, error) {
		s, err := d.Status(ctx)
		return fmt.Sprintf("uptime %s, %.0f connections, WiredTiger cache %s", humanDuration(secs(s.Uptime)), s.ConnCurrent, yesNo(s.CacheMax > 0, "present", "absent")), err
	}, nil)
	probe("currentOp", func() (string, error) {
		ops, own, err := d.Ops(ctx)
		if own {
			return fmt.Sprintf("%d of this session's operations (no inprog privilege: other users' are hidden, grant clusterMonitor)", len(ops)), err
		}
		return fmt.Sprintf("%d operations visible", len(ops)), err
	}, nil)
	var dbs []database
	probe("listDatabases", func() (string, error) {
		var err error
		dbs, err = d.Databases(ctx)
		return fmt.Sprintf("%d databases", len(dbs)), err
	}, nil)
	target := pickTarget(cfg.String("dbname", ""), dbs)
	if target == "" {
		add("database", module.CheckWarn, "no user database yet: collections and the profiler have nothing to read (set modules.mongodb.dbname)")
	} else {
		add("database", module.CheckInfo, "%s (collections and profiler are read from here)", target)
		probe("collections", func() (string, error) {
			cs, err := d.Collections(ctx, target, 5)
			return fmt.Sprintf("%d collections read (top 5 by size)", len(cs)), err
		}, nil)
		probe("profiler", func() (string, error) {
			es, level, err := d.Profile(ctx, target, 5)
			return fmt.Sprintf("level %d, %d recorded operations", level, len(es)), err
		}, nil)
	}
	probe("replication", func() (string, error) {
		r, err := d.Replication(ctx)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("set %s, %d members, oplog window %s", r.Set, len(r.Members), humanDuration(secs(max(r.OplogSecs, 0)))), nil
	}, func(err error) (module.CheckState, string) {
		if errors.Is(err, ErrNotReplica) {
			return module.CheckInfo, "standalone: no replica set (nothing to show for the replication widget)"
		}
		return module.CheckFail, "failed: " + fmtErr(err) + hintFor(err)
	})
	return out
}

func secs(f float64) (d time.Duration) { return time.Duration(f * float64(time.Second)) }

func yesNo(b bool, y, n string) string {
	if b {
		return y
	}
	return n
}
