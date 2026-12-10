package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/MindaugasR/stacktop/internal/config"
	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// diagTimeout bounds one module's whole diagnosis.
const diagTimeout = 20 * time.Second

// diag runs the probes of every module that can diagnose itself against the
// live service and prints a report that is safe to paste: it carries versions,
// settings and error codes, never data from the service.
func diag(w io.Writer, cfgPath, preset string) int {
	loaded, err := config.Load(config.LoadOptions{
		SystemPath: config.SystemPath, UserPath: config.UserPath(), ExplicitPath: cfgPath,
		Flags: config.Overrides{Preset: preset},
	})
	if err != nil {
		fmt.Fprintf(w, "stacktop diag: %v\n", err)
		return 1
	}
	cfg := loaded.Config
	reg, err := core.DefaultRegistry()
	if err != nil {
		fmt.Fprintf(w, "stacktop diag: %v\n", err)
		return 1
	}
	results := core.RunDetectors(context.Background(), reg, services.OSEnv{}, doctorDetectTimeout)
	sort.Slice(results, func(i, j int) bool { return results[i].Module < results[j].Module })

	fmt.Fprintf(w, "stacktop %s diag\n", version)
	failed, ran := 0, 0
	for _, r := range results {
		m, _ := reg.Module(r.Module)
		dg, ok := m.(module.Diagnoser)
		if !ok {
			continue
		}
		user := cfg.Module(r.Module)
		// A service that is not detected here (a database in another
		// container) is still diagnosed when the config points at it.
		if !r.Detection.Found && len(user) == 0 {
			continue
		}
		ran++
		fmt.Fprintf(w, "\n%s\n", r.Module)
		ctx, cancel := context.WithTimeout(context.Background(), diagTimeout)
		checks := dg.Diagnose(ctx, core.MergeConfig(user, r.Detection.Details))
		cancel()
		for _, c := range checks {
			mark := map[module.CheckState]string{module.CheckPass: "✓", module.CheckInfo: "·", module.CheckWarn: "!", module.CheckFail: "✗"}[c.State]
			fmt.Fprintf(w, "  %s %-22s %s\n", mark, c.Name, c.Detail)
			if c.State == module.CheckFail {
				failed++
			}
		}
	}
	if ran == 0 {
		fmt.Fprintln(w, "\nNothing to diagnose: no detected service supports `diag` yet, and none is configured under modules:.")
		fmt.Fprintln(w, "Point a module at a service in the config (for example modules.postgres.host) and run this again.")
	}
	if failed > 0 {
		return 1
	}
	return 0
}
