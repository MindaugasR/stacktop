// Command docshots renders the screenshots used in the documentation from the
// demo data, so they match the real program and can be regenerated with
//
//	go run ./internal/docshots
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MindaugasR/stacktop/internal/config"
	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/internal/demo"
	"github.com/MindaugasR/stacktop/internal/layout"
	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/internal/ui"
	_ "github.com/MindaugasR/stacktop/modules/all"
	"github.com/MindaugasR/stacktop/pkg/module"
	"github.com/MindaugasR/stacktop/presets"
)

type shot struct {
	name, title string
	preset      string
	theme       string
	w, h        int
	keys        []string // "tab", "enter", "esc", "3", or "t:text" to type
}

var shots = []shot{
	{"overview", "stacktop: the dev preset overview", "dev", "", 150, 40, nil},
	{"prod", "stacktop: the prod preset overview", "prod", "", 150, 34, nil},
	{"database", "stacktop: the database page", "dev", "", 150, 36, []string{"2"}},
	{"php", "stacktop: the php page", "dev", "", 150, 38, []string{"3"}},
	{"zoom", "stacktop: zoom on running queries", "dev", "", 150, 36, []string{"2", "tab", "enter"}},
	{"filter", "stacktop: filtering a panel", "dev", "", 150, 30, []string{"tab", "tab", "tab", "tab", "t:/api"}},
	{"modules", "stacktop: the :modules command", "dev", "", 120, 20, []string{"t::modules", "enter"}},
	{"light", "stacktop: the light theme", "prod", "light", 150, 34, nil},
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "widgets" {
		if err := writeWidgets("docs/widgets.md"); err != nil {
			fatal(err)
		}
		return
	}
	out := "docs/img"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		fatal(err)
	}
	for _, s := range shots {
		if s.theme == "light" {
			useLight()
		}
		content, err := render(s)
		if err != nil {
			fatal(fmt.Errorf("%s: %w", s.name, err))
		}
		path := filepath.Join(out, s.name+".svg")
		if err := os.WriteFile(path, []byte(svg(content, s.title)), 0o644); err != nil {
			fatal(err)
		}
		fmt.Println(path)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "docshots:", err)
	os.Exit(1)
}

func render(s shot) (string, error) {
	loaded, err := config.Load(config.LoadOptions{Flags: config.Overrides{Preset: s.preset}})
	if err != nil {
		return "", err
	}
	cfg := loaded.Config
	reg, err := core.NewRegistry(demo.Modules(module.Registered())...)
	if err != nil {
		return "", err
	}
	svc := services.New(services.Options{})
	defer func() { _ = svc.Close() }()
	var results []core.DetectResult
	for _, m := range reg.Modules() {
		results = append(results, core.DetectResult{Module: m.Name(), Detection: module.Detection{Found: true}})
	}
	lay := layout.Build(cfg, reg, func(string) bool { return true })
	bus := core.NewBus(core.BusOptions{Registry: reg, Mask: svc.Mask})
	bus.Start()
	defer bus.Close()
	sched := core.NewScheduler(core.SchedulerOptions{Registry: reg, Bus: bus, Services: svc, ModuleConfig: cfg.Module})
	sched.ApplyDetections(results)
	defer sched.StopAll()

	host, up, load := demo.Header()
	theme := cfg.Theme
	if s.theme != "" {
		theme = s.theme
	}
	var names []string
	for _, m := range reg.Modules() {
		names = append(names, m.Name())
	}
	m := ui.New(ui.Options{
		Source: bus, Visible: sched, Controls: sched, Registry: reg, Layout: lay,
		Theme: theme, MaxFPS: cfg.UI.MaxFPS, Modules: names,
		Header:  func() ui.HeaderInfo { return ui.HeaderInfo{Host: host, Uptime: up, Load: load} },
		Actions: ui.Actions{Presets: presets.Names, ModuleWidgets: reg.ModuleWidgets, SetInterval: sched.SetInterval},
	})
	defer m.Close()
	m.Update(tea.WindowSizeMsg{Width: s.w, Height: s.h})
	_ = context.Background()
	settle := func(d time.Duration) {
		time.Sleep(d)
		bus.Sync()
		m.Update(ui.Tick(time.Now()))
	}
	settle(2500 * time.Millisecond)
	for _, k := range s.keys {
		if len(k) > 2 && k[:2] == "t:" {
			for _, r := range k[2:] {
				m.Update(key(string(r)))
			}
		} else {
			m.Update(key(k))
		}
		settle(1800 * time.Millisecond)
	}
	return m.Content(), nil
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	}
	r := []rune(s)[0]
	return tea.KeyPressMsg{Code: r, Text: s}
}
