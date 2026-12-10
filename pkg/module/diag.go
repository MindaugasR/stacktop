package module

import "context"

// Diagnoser is implemented by modules that can check themselves against a live
// service: `stacktop diag` runs every probe the widgets rely on and reports,
// per probe, whether it worked and why not. The report is meant to be pasted
// into a bug report, so a check never carries data from the service (no rows,
// no query text, no credentials): versions, settings, error codes and column
// names only.
type Diagnoser interface {
	// Diagnose runs read-only probes with cfg (the same merged configuration
	// Start gets) and returns one Check per probe, in display order. It must
	// honor ctx and finish within a few seconds.
	Diagnose(ctx context.Context, cfg Config) []Check
}

// CheckState is the outcome of one Check.
type CheckState int

// Check states.
const (
	CheckPass CheckState = iota // worked
	CheckInfo                   // a fact, neither good nor bad (a version, a setting)
	CheckWarn                   // works, but a widget will be reduced (a missing extension)
	CheckFail                   // does not work
)

func (s CheckState) String() string {
	switch s {
	case CheckPass:
		return "ok"
	case CheckInfo:
		return "info"
	case CheckWarn:
		return "warn"
	case CheckFail:
		return "FAIL"
	}
	return "?"
}

// Check is one line of a diagnosis.
type Check struct {
	Name   string // "connect", "pg_stat_statements"
	State  CheckState
	Detail string // what was found, or why it failed and what to do
}
