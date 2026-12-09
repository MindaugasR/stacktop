package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/MindaugasR/stacktop/presets"
)

// SystemPath is the system-wide config file.
const SystemPath = "/etc/stacktop/config.yaml"

// UserPath returns ~/.config/stacktop/config.yaml (honoring XDG_CONFIG_HOME).
func UserPath() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "stacktop", "config.yaml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "stacktop", "config.yaml")
}

// Overrides are values from CLI flags (the highest layer). Zero means unset.
type Overrides struct {
	TV     bool // --tv
	Preset string
}

// LoadOptions control Load; the zero value reads nothing from disk beyond the
// embedded preset, which keeps tests hermetic.
type LoadOptions struct {
	SystemPath   string // optional file; missing is fine
	UserPath     string // optional file; missing is fine
	ExplicitPath string // --config; missing is an error
	Flags        Overrides
}

// Source tells where a layer came from, for `doctor` and error messages.
type Source struct{ Path string }

// Loaded is the result of Load.
type Loaded struct {
	Config  Config
	Sources []Source // files that contributed, lowest precedence first
}

// Load applies the precedence from SPEC §7, later wins:
//
//	built-in defaults -> preset -> system file -> user file -> --config -> flags
//
// The preset name is taken from the highest layer that sets it, and the
// preset sits directly above the built-in defaults so that every user layer
// can override it.
func Load(o LoadOptions) (*Loaded, error) {
	type layer struct {
		path     string
		required bool
	}
	layers := []layer{{o.SystemPath, false}, {o.UserPath, false}, {o.ExplicitPath, true}}

	var files []Config
	var sources []Source
	for _, l := range layers {
		if l.path == "" {
			continue
		}
		data, err := os.ReadFile(l.path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && !l.required {
				continue
			}
			return nil, fmt.Errorf("config %s: %w", l.path, err)
		}
		c, err := Parse(data)
		if err != nil {
			return nil, fmt.Errorf("config %s: %w", l.path, err)
		}
		files = append(files, c)
		sources = append(sources, Source{l.path})
	}

	flags := Config{Preset: o.Flags.Preset, TV: TV{Enabled: o.Flags.TV}}
	presetName := Defaults().Preset
	for _, c := range append(append([]Config{}, files...), flags) {
		if c.Preset != "" {
			presetName = c.Preset
		}
	}
	pdata, err := presets.Get(presetName)
	if err != nil {
		return nil, err
	}
	pc, err := Parse(pdata)
	if err != nil {
		return nil, fmt.Errorf("preset %s: %w", presetName, err)
	}
	pc.PagesFromUser = false

	out := Merge(Defaults(), pc)
	for _, c := range files {
		out = Merge(out, c)
	}
	out = Merge(out, flags)
	out.Preset = presetName
	if err := out.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &Loaded{Config: out, Sources: sources}, nil
}
