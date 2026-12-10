// Package config loads, merges and validates stacktop configuration (SPEC §7).
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Config is the full configuration. The zero value of a field means "unset",
// which is what makes layered merging work.
type Config struct {
	Preset  string                    `yaml:"preset"`
	Theme   string                    `yaml:"theme"`
	UI      UI                        `yaml:"ui"`
	TV      TV                        `yaml:"tv"`
	Pages   []Page                    `yaml:"pages"`
	Zoom    map[string]ZoomView       `yaml:"zoom"`
	Modules map[string]map[string]any `yaml:"modules"`

	// PagesFromUser is true when Pages came from a user file instead of the
	// preset. The layout engine keeps widgets of undetected modules in that case.
	PagesFromUser bool `yaml:"-"`
}

// UI holds display settings.
type UI struct {
	MaxFPS int `yaml:"max_fps"`
	// Mouse turns mouse support (wheel scrolling of logs) on or off; nil means on.
	// With it on, the terminal's own text selection needs shift held down.
	Mouse *bool `yaml:"mouse"`
}

// TV holds TV-mode settings.
type TV struct {
	Enabled bool          `yaml:"enabled"` // same as --tv
	Rotate  time.Duration `yaml:"rotate"`  // time per page; 0 means DefaultTVRotate
}

// Page is a named screen of rows.
type Page struct {
	Name string `yaml:"name"`
	Rows []Row  `yaml:"rows"`
}

// ZoomView is the screen `enter` opens for a widget (the key is a widget id, or
// a module name for all of that module's widgets). Either Rows (one screen) or
// Pages (several, switched with 1-9), written like top-level pages.
type ZoomView struct {
	Rows  []Row  `yaml:"rows"`
	Pages []Page `yaml:"pages"`
}

// ResolvedPages returns the pages of the view; a bare rows list becomes one
// page named after the key.
func (z ZoomView) ResolvedPages(key string) []Page {
	if len(z.Pages) > 0 {
		return z.Pages
	}
	if len(z.Rows) > 0 {
		return []Page{{Name: key, Rows: z.Rows}}
	}
	return nil
}

// Row is a horizontal band of widgets, each as "id" or "id:weight".
type Row struct {
	Widgets []string `yaml:"widgets"`
}

// Built-in defaults (the lowest layer).
const (
	DefaultPreset = "default"
	DefaultTheme  = "dark"
	DefaultMaxFPS = 4

	// DefaultTVRotate is how long TV mode stays on a page.
	DefaultTVRotate = 20 * time.Second
)

// Defaults returns the built-in defaults.
func Defaults() Config {
	return Config{Preset: DefaultPreset, Theme: DefaultTheme, UI: UI{MaxFPS: DefaultMaxFPS}}
}

// Parse decodes YAML strictly: unknown keys are errors, so typos surface.
func Parse(data []byte) (Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, err
	}
	c.PagesFromUser = len(c.Pages) > 0
	return c, nil
}

// Merge returns base overlaid with over: set scalars win, pages are replaced
// as a whole, module sections are merged key by key.
func Merge(base, over Config) Config {
	out := base
	if over.Preset != "" {
		out.Preset = over.Preset
	}
	if over.Theme != "" {
		out.Theme = over.Theme
	}
	if over.UI.MaxFPS != 0 {
		out.UI.MaxFPS = over.UI.MaxFPS
	}
	if over.UI.Mouse != nil {
		out.UI.Mouse = over.UI.Mouse
	}
	if over.TV.Enabled {
		out.TV.Enabled = true
	}
	if over.TV.Rotate != 0 {
		out.TV.Rotate = over.TV.Rotate
	}
	if len(over.Pages) > 0 {
		out.Pages = over.Pages
		out.PagesFromUser = over.PagesFromUser
	}
	if len(over.Zoom) > 0 {
		out.Zoom = map[string]ZoomView{}
		for k, v := range base.Zoom {
			out.Zoom[k] = v
		}
		for k, v := range over.Zoom {
			out.Zoom[k] = v
		}
	}
	if len(over.Modules) > 0 {
		out.Modules = map[string]map[string]any{}
		for name, sec := range base.Modules {
			out.Modules[name] = cloneMap(sec)
		}
		for name, sec := range over.Modules {
			if out.Modules[name] == nil {
				out.Modules[name] = map[string]any{}
			}
			for k, v := range sec {
				out.Modules[name][k] = v
			}
		}
	}
	return out
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Module returns the user's section for a module in the form modules receive.
func (c Config) Module(name string) module.Config {
	sec, ok := c.Modules[name]
	if !ok {
		return nil
	}
	return module.Config(sec)
}

// Themes accepted by validation.
var themes = map[string]bool{"dark": true, "light": true, "tv": true}

// Validate checks value ranges and widget references.
func (c Config) Validate() error {
	var errs []error
	if !themes[c.Theme] {
		errs = append(errs, fmt.Errorf("theme %q: want dark, light or tv", c.Theme))
	}
	if c.UI.MaxFPS < 1 || c.UI.MaxFPS > 30 {
		errs = append(errs, fmt.Errorf("ui.max_fps %d: want 1..30", c.UI.MaxFPS))
	}
	if c.TV.Rotate != 0 && c.TV.Rotate < 2*time.Second {
		errs = append(errs, errors.New("tv.rotate: want 2s or more (0 = default 20s)"))
	}
	errs = append(errs, validatePages("pages", c.Pages)...)
	for key, z := range c.Zoom {
		where := fmt.Sprintf("zoom[%s]", key)
		if !strings.Contains(key, ".") && (key == "" || strings.ContainsAny(key, " \t")) {
			errs = append(errs, fmt.Errorf("%s: the key is a widget id (module.widget) or a module name", where))
		}
		switch {
		case len(z.Rows) > 0 && len(z.Pages) > 0:
			errs = append(errs, fmt.Errorf("%s: give either rows or pages, not both", where))
		case len(z.Rows) == 0 && len(z.Pages) == 0:
			errs = append(errs, fmt.Errorf("%s: no rows or pages", where))
		}
		errs = append(errs, validatePages(where+".pages", z.Pages)...)
		for j, r := range z.Rows {
			errs = append(errs, validateRow(fmt.Sprintf("%s.rows[%d]", where, j), r)...)
		}
	}
	return errors.Join(errs...)
}

func validatePages(prefix string, pages []Page) []error {
	var errs []error
	for i, p := range pages {
		if len(p.Rows) == 0 {
			errs = append(errs, fmt.Errorf("%s[%d] (%s): no rows", prefix, i, p.Name))
		}
		for j, r := range p.Rows {
			errs = append(errs, validateRow(fmt.Sprintf("%s[%d].rows[%d]", prefix, i, j), r)...)
		}
	}
	return errs
}

func validateRow(where string, r Row) []error {
	var errs []error
	if len(r.Widgets) == 0 {
		errs = append(errs, fmt.Errorf("%s: no widgets", where))
	}
	for _, w := range r.Widgets {
		if _, _, err := ParseWidgetRef(w); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", where, err))
		}
	}
	return errs
}

// ParseWidgetRef splits "nginx.requests:2" into the id and its relative width
// (default 1).
func ParseWidgetRef(ref string) (id string, weight int, err error) {
	id, w, hasW := strings.Cut(strings.TrimSpace(ref), ":")
	if id == "" || !strings.Contains(id, ".") || strings.ContainsAny(id, " \t") {
		return "", 0, fmt.Errorf("widget %q: want <module>.<widget>[:width]", ref)
	}
	if !hasW {
		return id, 1, nil
	}
	n, convErr := strconv.Atoi(w)
	if convErr != nil || n < 1 || n > 100 {
		return "", 0, fmt.Errorf("widget %q: width must be an integer 1..100", ref)
	}
	return id, n, nil
}
