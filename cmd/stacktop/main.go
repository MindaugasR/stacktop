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
  doctor    print what was detected, which config loaded and which files are readable
  version   print the version
  help      this text

Options:
  --config <file>    config file (highest-precedence file)
  --preset <name>    layout preset: %v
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
		if err := runApp(*cfgPath, *preset); err != nil {
			fmt.Fprintf(stderr, "stacktop: %v\n", err)
			return 1
		}
		return 0
	case "doctor":
		return doctor(stdout, *cfgPath, *preset)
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
