// Command stacktop is a live terminal dashboard for Linux servers.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/stacktop/stacktop/internal/config"
	"github.com/stacktop/stacktop/internal/core"
	"github.com/stacktop/stacktop/internal/layout"
	"github.com/stacktop/stacktop/internal/services"
	"github.com/stacktop/stacktop/internal/ui"
	"github.com/stacktop/stacktop/pkg/module"
	"github.com/stacktop/stacktop/presets"

	_ "github.com/stacktop/stacktop/modules/all"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("stacktop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		cfgPath     = fs.String("config", "", "path to a config file (highest-precedence file)")
		preset      = fs.String("preset", "", fmt.Sprintf("layout preset: %v", presets.Names()))
		showVersion = fs.Bool("version", false, "print the version and exit")
	)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "stacktop - live terminal dashboard for Linux servers\n\nUsage: stacktop [flags] [doctor]\n\n  doctor   print what was detected, config and permissions, then exit\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "stacktop %s\n", version)
		return 0
	}
	if fs.NArg() > 0 {
		switch fs.Arg(0) {
		case "doctor":
			return doctor(stdout, *cfgPath, *preset)
		default:
			fmt.Fprintf(stderr, "stacktop: unknown command %q (commands: doctor)\n", fs.Arg(0))
			return 2
		}
	}
	if err := runApp(*cfgPath, *preset); err != nil {
		fmt.Fprintf(stderr, "stacktop: %v\n", err)
		return 1
	}
	return 0
}

func runApp(cfgPath, preset string) error {
	loaded, err := config.Load(config.LoadOptions{
		SystemPath:   config.SystemPath,
		UserPath:     config.UserPath(),
		ExplicitPath: cfgPath,
		Flags:        config.Overrides{Preset: preset},
	})
	if err != nil {
		return err
	}
	cfg := loaded.Config

	reg, err := core.DefaultRegistry()
	if err != nil {
		return err
	}
	svc := services.New(services.Options{})
	defer svc.Close()

	// Detect what runs on this server, in parallel and within a short budget.
	results := core.RunDetectors(context.Background(), reg, services.OSEnv{}, core.DefaultDetectTimeout)
	found := map[string]bool{}
	for _, r := range results {
		found[r.Module] = r.Detection.Found
	}
	lay := layout.Build(cfg, reg, func(m string) bool { return found[m] })

	bus := core.NewBus(core.BusOptions{Registry: reg, Mask: svc.Mask})
	bus.Start()
	defer bus.Close()

	sched := core.NewScheduler(core.SchedulerOptions{
		Registry: reg, Bus: bus, Services: svc, ModuleConfig: cfg.Module,
	})
	sched.ApplyDetections(results)
	defer sched.StopAll() // each module gets at most 1 s to stop (SPEC §5.2)

	return ui.Run(ui.Options{
		Source:   bus,
		Visible:  sched,
		Controls: sched,
		Registry: reg,
		Layout:   lay,
		Theme:    cfg.Theme,
		MaxFPS:   cfg.UI.MaxFPS,
		Modules:  moduleOrder(reg),
		Header:   func() ui.HeaderInfo { return headerInfo(svc.Proc()) },
		Warnings: lay.Warnings,
	})
}

// moduleOrder lists module names for the header: system first, then the rest
// alphabetically.
func moduleOrder(reg *core.Registry) []string {
	var names []string
	for _, m := range reg.Modules() {
		names = append(names, m.Name())
	}
	sort.SliceStable(names, func(i, j int) bool {
		if (names[i] == "system") != (names[j] == "system") {
			return names[i] == "system"
		}
		return names[i] < names[j]
	})
	return names
}

func headerInfo(p module.ProcFS) ui.HeaderInfo {
	var h ui.HeaderInfo
	h.Host, _ = p.Hostname()
	h.Uptime, _ = p.Uptime()
	if l, err := p.LoadAvg(); err == nil {
		h.Load = l.One
	}
	return h
}
