package main

import (
	"bytes"
	"github.com/MindaugasR/stacktop/internal/config"
	"github.com/MindaugasR/stacktop/internal/layout"
	"github.com/MindaugasR/stacktop/presets"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestVersionFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--version"}, &out, &errOut); code != 0 || !strings.HasPrefix(out.String(), "stacktop ") {
		t.Errorf("code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
}

func TestBadFlagsAndHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--nope"}, &out, &errOut); code != 2 {
		t.Errorf("unknown flag: code=%d", code)
	}
	out.Reset()
	if code := run([]string{"-h"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "--config") {
		t.Errorf("help: code=%d %q", code, out.String())
	}
}

func TestRunAppReportsConfigErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--config", "/nonexistent/stacktop.yaml"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "/nonexistent/stacktop.yaml") {
		t.Errorf("code=%d %q", code, errOut.String())
	}
	errOut.Reset()
	if code := run([]string{"--preset", "nope"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "unknown preset") {
		t.Errorf("code=%d %q", code, errOut.String())
	}
}

func TestModuleOrderPutsSystemFirst(t *testing.T) {
	reg := mustRegistry(t)
	got := moduleOrder(reg)
	if got[0] != "system" || !sort.StringsAreSorted(got[1:]) {
		t.Errorf("system first, then alphabetical: %v", got)
	}
	for _, want := range []string{"logs", "nginx", "docker", "systemd"} { // new built-in modules must not need this test edited
		if !slices.Contains(got, want) {
			t.Errorf("%s is not registered: %v", want, got)
		}
	}
}

// Presets are plain YAML, so a typo in a widget id would silently drop that
// widget. This checks every id in every preset against the registry.
func TestPresetsOnlyNameRealWidgets(t *testing.T) {
	reg := mustRegistry(t)
	for _, name := range presets.Names() {
		l, err := config.Load(config.LoadOptions{Flags: config.Overrides{Preset: name}})
		if err != nil {
			t.Errorf("preset %s: %v", name, err)
			continue
		}
		check := func(where string, pages []config.Page) {
			for _, p := range pages {
				for _, r := range p.Rows {
					for _, ref := range r.Widgets {
						id, _, err := config.ParseWidgetRef(ref)
						if err != nil {
							t.Errorf("preset %s %s: %v", name, where, err)
							continue
						}
						if _, ok := reg.Widget(id); !ok {
							t.Errorf("preset %s %s: unknown widget %q", name, where, id)
						}
					}
				}
			}
		}
		check("pages", l.Config.Pages)
		for key, z := range l.Config.Zoom {
			check("zoom "+key, z.ResolvedPages(key))
			if _, ok := reg.Widget(key); !ok && !strings.Contains(strings.Join(moduleOrder(reg), ","), key) {
				t.Errorf("preset %s: zoom key %q is neither a widget nor a module", name, key)
			}
		}
		if len(l.Config.Pages) == 0 || l.Config.Preset != name {
			t.Errorf("preset %s: %+v", name, l.Config.Preset)
		}
		built := layout.Build(l.Config, reg, func(string) bool { return true })
		if len(built.Warnings) > 0 {
			t.Errorf("preset %s: layout warnings: %v", name, built.Warnings)
		}
	}
}

func TestDoctorPrintsModulesAndNeverFails(t *testing.T) {
	var out bytes.Buffer
	if code := doctor(&out, "", ""); code != 0 {
		t.Errorf("code %d:\n%s", code, out.String())
	}
	for _, want := range []string{"Configuration", "Modules", "system", "Layout:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q:\n%s", want, out.String())
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"bogus"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "unknown command") {
		t.Errorf("code %d: %s", code, errb.String())
	}
}

func TestCommandsAndOptions(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"--help"}, {"-help"}, {"version"}, {"--version"}} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 0 || out.Len() == 0 {
			t.Errorf("%v: code %d out=%q err=%q", args, code, out.String(), errb.String())
		}
	}
	var out, errb bytes.Buffer
	run([]string{"help"}, &out, &errb)
	if !strings.Contains(out.String(), "doctor") || !strings.Contains(out.String(), "--preset") {
		t.Errorf("help lists commands and options: %s", out.String())
	}
	out.Reset()
	if code := run([]string{"doctor", "--preset", "prod"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "preset prod") {
		t.Errorf("options after a command: code %d\n%s", code, out.String())
	}
	errb.Reset()
	if code := run([]string{"doctor", "extra"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "unexpected argument") {
		t.Errorf("stray word: code %d %s", code, errb.String())
	}
}

// diag connects to what the config points at and reports each probe; a server
// that is not there is a failure with the cause, not a crash.
func TestDiagReportsAnUnreachableServer(t *testing.T) {
	cfg := t.TempDir() + "/c.yaml"
	if err := os.WriteFile(cfg, []byte("modules:\n  postgres:\n    host: 127.0.0.1\n    port: 1\n    user: x\n    sslmode: disable\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := run([]string{"diag", "--config", cfg}, &out, &errOut)
	if code != 1 || !strings.Contains(out.String(), "✗ connect") || strings.Contains(out.String(), "panic") {
		t.Errorf("code=%d out=%q", code, out.String())
	}
}
