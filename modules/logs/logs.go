// Package logs follows application and system log files and merges them into
// one stream. It auto-finds common logs (syslog, Laravel, WordPress) and takes
// extra sources from the config.
package logs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"github.com/stacktop/stacktop/pkg/module"
)

func init() { module.Register(New()) }

// autoGlobs are the app logs looked for when nothing is configured.
var autoGlobs = []string{
	"/var/www/*/storage/logs/laravel.log",
	"/var/www/*/*/storage/logs/laravel.log",
	"/srv/*/storage/logs/laravel.log",
	"/var/www/*/wp-content/debug.log",
	"/var/www/*/*/wp-content/debug.log",
}

// systemLogs are alternatives; the first existing one is used (Debian vs RHEL).
var systemLogs = []string{"/var/log/syslog", "/var/log/messages"}

// Module implements module.Module.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New returns the logs module.
func New() *Module { return &Module{} }

// Name implements module.Module.
func (*Module) Name() string { return "logs" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	return []module.WidgetSpec{{
		ID: "logs.stream", Title: "logs", Type: module.LogStream,
		Description: "Merged tail of application and system logs", DefaultIn: []string{"default", "prod", "dev", "tv"},
	}}
}

// Detect implements module.Module. The module always applies; Details["auto_sources"]
// lists the files found (newline separated).
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	var found []string
	for _, p := range systemLogs {
		if _, err := env.Stat(p); err == nil {
			found = append(found, p)
			break
		}
	}
	for _, g := range autoGlobs {
		m, _ := env.Glob(g)
		found = append(found, m...)
	}
	d := module.Detection{Found: true, Confidence: 1, Details: map[string]string{}}
	if len(found) == 0 {
		d.Hint = "no log files found; set modules.logs.sources in the config"
		return d
	}
	d.Details["auto_sources"] = strings.Join(found, "\n")
	return d
}

// resolveSources turns the configuration into a list of file paths. Entries
// may be paths, "auto" (everything detected), or "<module>.<key>" references
// to another module's detected path such as "nginx.error".
func resolveSources(cfg module.Config) []string {
	auto := splitLines(cfg.String("auto_sources", ""))
	entries := cfg.Strings("sources")
	if len(entries) == 0 {
		return auto
	}
	detected := cfg.Sub("detected")
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, e := range entries {
		switch {
		case e == "auto":
			for _, p := range auto {
				add(p)
			}
		case strings.Contains(e, "/"):
			add(e)
		default:
			modName, key, ok := strings.Cut(e, ".")
			if !ok {
				continue
			}
			sec := detected.Sub(modName)
			if v := sec.String(key, ""); v != "" {
				add(v)
			} else {
				add(sec.String(key+"_log", "")) // "nginx.error" -> error_log
			}
		}
	}
	return out
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("logs: already started")
	}
	sources := resolveSources(rt.Config)
	if len(sources) == 0 {
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: "no log files found; set modules.logs.sources"})
		return nil
	}
	ctx, m.cancel = context.WithCancel(ctx)
	var problems []string
	followed := 0
	for _, path := range sources {
		ch, err := rt.Services.Tail(ctx, path, module.TailOptions{})
		if err != nil {
			problems = append(problems, describe(path, err))
			continue
		}
		followed++
		src := filepath.Base(path)
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			for line := range ch {
				rt.Emit.Emit("logs.stream", module.LogLine{
					Time: line.Time, Level: DetectLevel(line.Text), Source: src, Text: line.Text,
				})
			}
		}()
	}
	switch {
	case len(problems) > 0:
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: fmt.Sprintf("%d of %d sources unreadable: %s", len(problems), len(sources), problems[0])})
	default:
		rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: fmt.Sprintf("following %d files", followed)})
	}
	return nil
}

// describe turns a tail error into a short message with a hint.
func describe(path string, err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return path + ": permission denied (add the user to the adm group)"
	case errors.Is(err, fs.ErrNotExist):
		return path + ": not found"
	}
	return path + ": " + err.Error()
}

// Stop implements module.Module.
func (m *Module) Stop() error {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
	return nil
}
