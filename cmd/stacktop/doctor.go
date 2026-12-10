package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/config"
	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/internal/layout"
	"github.com/MindaugasR/stacktop/internal/services"
)

// doctorDetectTimeout is the time budget for all detectors under `doctor`;
// start-up keeps core.DefaultDetectTimeout.
const doctorDetectTimeout = 5 * time.Second

// doctor prints what stacktop sees on this machine: the configuration it would
// load, what each module detected, and whether the files it found are readable.
// Meant to be pasted into a bug report, so it never prints credentials.
func doctor(w io.Writer, cfgPath, preset string) int {
	fmt.Fprintf(w, "stacktop %s  (%s %s/%s)\n", version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	if u, err := user.Current(); err == nil {
		fmt.Fprintf(w, "running as %s (uid %s)\n", u.Username, u.Uid)
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		fmt.Fprintf(w, "kernel %s\n", strings.TrimSpace(string(b)))
	}

	fmt.Fprintln(w, "\nConfiguration")
	for _, p := range []struct{ label, path string }{{"system", config.SystemPath}, {"user", config.UserPath()}, {"--config", cfgPath}} {
		if p.path == "" {
			continue
		}
		fmt.Fprintf(w, "  %-9s %s  %s\n", p.label, p.path, fileState(p.path))
	}
	bad := 0
	loaded, err := config.Load(config.LoadOptions{
		SystemPath: config.SystemPath, UserPath: config.UserPath(), ExplicitPath: cfgPath,
		Flags: config.Overrides{Preset: preset},
	})
	if err != nil {
		fmt.Fprintf(w, "  ERROR     %v\n", err)
		return 1
	}
	cfg := loaded.Config
	fmt.Fprintf(w, "  preset %s, theme %s, %d file(s) loaded\n", cfg.Preset, cfg.Theme, len(loaded.Sources))

	reg, err := core.DefaultRegistry()
	if err != nil {
		fmt.Fprintf(w, "  ERROR     %v\n", err)
		return 1
	}
	svc := services.New(services.Options{})
	defer func() { _ = svc.Close() }()
	// doctor is a diagnostic, not the start-up path: a slow machine or a busy CI
	// runner should not turn a slow detector into a failure.
	results := core.RunDetectors(context.Background(), reg, services.OSEnv{}, doctorDetectTimeout)
	sort.Slice(results, func(i, j int) bool { return results[i].Module < results[j].Module })
	found := map[string]bool{}

	fmt.Fprintln(w, "\nModules")
	for _, r := range results {
		found[r.Module] = r.Detection.Found
		d := r.Detection
		switch {
		case r.Err != nil:
			fmt.Fprintf(w, "  ✗ %-9s detection failed: %v\n", r.Module, r.Err)
			bad++
			continue
		case r.TimedOut:
			fmt.Fprintf(w, "  ✗ %-9s detection timed out\n", r.Module)
			bad++
			continue
		case d.Found:
			v := ""
			if d.Version != "" {
				v = "  " + d.Version
			}
			fmt.Fprintf(w, "  ✓ %-9s found%s\n", r.Module, v)
		default:
			fmt.Fprintf(w, "  · %-9s not found\n", r.Module)
		}
		if d.Hint != "" {
			fmt.Fprintf(w, "      hint: %s\n", d.Hint)
		}
		keys := make([]string, 0, len(d.Details))
		for k := range d.Details {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := d.Details[k]
			if k == "hint" {
				continue
			}
			line := firstLine(v, 70)
			if strings.HasPrefix(v, "/") && !strings.Contains(v, "\n") {
				line += "  " + access(v)
			}
			fmt.Fprintf(w, "      %-12s %s\n", k, line)
		}
	}

	lay := layout.Build(cfg, reg, func(m string) bool { return found[m] })
	n := 0
	for _, p := range lay.Pages {
		n += len(p.WidgetIDs())
	}
	fmt.Fprintf(w, "\nLayout: %d page(s), %d widget(s), %d zoom view(s)\n", len(lay.Pages), n, len(lay.Zoom))
	for _, msg := range lay.Warnings {
		fmt.Fprintf(w, "  warning: %s\n", msg)
	}
	if bad > 0 {
		return 1
	}
	return 0
}

func fileState(path string) string {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "(absent)"
		}
		return "(" + err.Error() + ")"
	}
	return "(present)"
}

// access reports whether this user can read a path, the usual reason a module
// finds something and still shows nothing.
func access(path string) string {
	if st, err := os.Stat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
		c, err := net.Dial("unix", path)
		if err != nil {
			return "[socket: " + err.Error() + "]"
		}
		_ = c.Close()
		return "[socket, connectable]"
	}
	if st, err := os.Stat(path); err == nil && !st.Mode().IsRegular() && !st.IsDir() {
		to, _ := os.Readlink(path)
		if to != "" {
			to = " -> " + to
		}
		return "[not a regular file" + to + ": a pipe or device cannot be tailed; in a container point the log at a real file]"
	}
	f, err := os.Open(path)
	if err != nil {
		switch {
		case os.IsNotExist(err):
			return "[missing]"
		case os.IsPermission(err):
			return "[no permission: add this user to the file's group]"
		}
		return "[" + err.Error() + "]"
	}
	_ = f.Close()
	return "[readable]"
}

func firstLine(s string, n int) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return s
}
