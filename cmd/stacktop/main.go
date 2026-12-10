// Command stacktop is a live terminal dashboard for Linux servers.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/MindaugasR/stacktop/internal/config"
	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/internal/demo"
	"github.com/MindaugasR/stacktop/internal/layout"
	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/internal/ui"
	"github.com/MindaugasR/stacktop/pkg/module"
	"github.com/MindaugasR/stacktop/presets"

	_ "github.com/MindaugasR/stacktop/modules/all"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// usage is the text of `stacktop help`: commands are bare words, options use --.
const usage = `stacktop - live terminal dashboard for Linux servers

Usage:
  stacktop [command] [--option value]

Commands:
  (none)    start the dashboard
  demo      the dashboard with made-up data, to look around without a server
  doctor    print what was detected, which config loaded and which files are readable
  diag      check every probe of the detected services against the live service and say why one fails
  version   print the version
  help      this text

Options:
  --config <file>    config file (highest-precedence file)
  --preset <name>    layout preset: %v
  --tv               wall-screen mode: pages rotate, no footer, high contrast
  --version, --help  same as the commands of that name
`

func run(args []string, stdout, stderr io.Writer) int {
	// The command, if any, is the first word; everything after it is options.
	cmd := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("stacktop", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		cfgPath     = fs.String("config", "", "")
		preset      = fs.String("preset", "", "")
		tv          = fs.Bool("tv", false, "")
		showVersion = fs.Bool("version", false, "")
		showHelp    = fs.Bool("help", false, "")
	)
	help := func(w io.Writer) { fmt.Fprintf(w, usage, presets.Names()) }
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			help(stdout)
			return 0
		}
		fmt.Fprintf(stderr, "stacktop: %v\n\n", err)
		help(stderr)
		return 2
	}
	if *showVersion {
		cmd = "version"
	}
	if *showHelp {
		cmd = "help"
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "stacktop: unexpected argument %q (options start with --)\n\n", fs.Arg(0))
		help(stderr)
		return 2
	}
	switch cmd {
	case "":
		if err := runApp(*cfgPath, *preset, *tv, false); err != nil {
			fmt.Fprintf(stderr, "stacktop: %v\n", err)
			return 1
		}
		return 0
	case "demo":
		if err := runApp(*cfgPath, *preset, *tv, true); err != nil {
			fmt.Fprintf(stderr, "stacktop: %v\n", err)
			return 1
		}
		return 0
	case "doctor":
		return doctor(stdout, *cfgPath, *preset)
	case "diag":
		return diag(stdout, *cfgPath, *preset)
	case "version":
		fmt.Fprintf(stdout, "stacktop %s\n", version)
		return 0
	case "help":
		help(stdout)
		return 0
	}
	fmt.Fprintf(stderr, "stacktop: unknown command %q\n\n", cmd)
	help(stderr)
	return 2
}

func runApp(cfgPath, preset string, tv, demoMode bool) error {
	lo := config.LoadOptions{
		SystemPath:   config.SystemPath,
		UserPath:     config.UserPath(),
		ExplicitPath: cfgPath,
		Flags:        config.Overrides{Preset: preset, TV: tv},
	}
	if demoMode { // the same on every machine: no user files, richest preset
		lo.SystemPath, lo.UserPath = "", ""
		if preset == "" && cfgPath == "" {
			lo.Flags.Preset = "dev"
		}
	}
	loaded, err := config.Load(lo)
	if err != nil {
		return err
	}
	cfg := loaded.Config
	if cfg.TV.Enabled && cfg.Theme == config.DefaultTheme {
		cfg.Theme = "tv" // high contrast, unless a theme was chosen on purpose
	}

	reg, err := core.DefaultRegistry()
	if demoMode {
		reg, err = core.NewRegistry(demo.Modules(module.Registered())...)
	}
	if err != nil {
		return err
	}
	svc := services.New(services.Options{})
	defer func() { _ = svc.Close() }()

	// Detect what runs on this server, in parallel and within a short budget.
	var results []core.DetectResult
	if demoMode {
		for _, m := range reg.Modules() {
			results = append(results, core.DetectResult{Module: m.Name(), Detection: module.Detection{Found: true, Confidence: 1}})
		}
	} else {
		results = core.RunDetectors(context.Background(), reg, services.OSEnv{}, core.DefaultDetectTimeout)
	}
	found := map[string]bool{}
	for _, r := range results {
		found[r.Module] = r.Detection.Found
	}
	detected := func(m string) bool { return found[m] }
	lay := layout.Build(cfg, reg, detected)

	bus := core.NewBus(core.BusOptions{Registry: reg, Mask: svc.Mask})
	bus.Start()
	defer bus.Close()

	sched := core.NewScheduler(core.SchedulerOptions{
		Registry: reg, Bus: bus, Services: svc, ModuleConfig: cfg.Module,
	})
	sched.ApplyDetections(results)
	defer sched.StopAll() // each module gets at most 1 s to stop (SPEC §5.2)

	header := func() ui.HeaderInfo { return headerInfo(svc.Proc()) }
	if demoMode {
		host, up, load := demo.Header()
		header = func() ui.HeaderInfo { return ui.HeaderInfo{Host: host, Uptime: up, Load: load} }
	}
	return ui.Run(ui.Options{
		Source:   bus,
		Visible:  sched,
		Controls: sched,
		Registry: reg,
		Layout:   lay,
		Theme:    cfg.Theme,
		TV:       cfg.TV.Enabled,
		Rotate:   cfg.TV.Rotate,
		MaxFPS:   cfg.UI.MaxFPS,
		NoMouse:  cfg.UI.Mouse != nil && !*cfg.UI.Mouse,
		Modules:  moduleOrder(reg),
		Header:   header,
		Warnings: lay.Warnings,
		Actions: ui.Actions{
			Presets:       presets.Names,
			ModuleWidgets: reg.ModuleWidgets,
			SetInterval:   sched.SetInterval,
			SwitchPreset: func(name string) (layout.Layout, string, error) {
				l, err := config.Load(config.LoadOptions{Flags: config.Overrides{Preset: name}})
				if err != nil {
					return layout.Layout{}, "", err
				}
				return layout.Build(l.Config, reg, detected), "", nil
			},
		},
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
