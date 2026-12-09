package main

import (
	"bytes"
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
	errOut.Reset()
	if code := run([]string{"-h"}, &out, &errOut); code != 0 || !strings.Contains(errOut.String(), "-config") {
		t.Errorf("help: code=%d %q", code, errOut.String())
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
