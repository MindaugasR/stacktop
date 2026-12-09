package main

import (
	"github.com/MindaugasR/stacktop/internal/config"
	"testing"

	"github.com/MindaugasR/stacktop/internal/core"
)

func mustRegistry(t *testing.T) *core.Registry {
	t.Helper()
	reg, err := core.DefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// Every widget id in the embedded default preset must exist in the registry,
// otherwise the preset would silently drop it.
func TestDefaultPresetWidgetsExist(t *testing.T) {
	reg := mustRegistry(t)
	loaded, err := loadDefault()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range loaded.Pages {
		for _, r := range p.Rows {
			for _, ref := range r.Widgets {
				id := ref
				for i := range ref {
					if ref[i] == ':' {
						id = ref[:i]
					}
				}
				if _, ok := reg.Widget(id); !ok {
					t.Errorf("preset widget %q is not provided by any module", id)
				}
			}
		}
	}
}

func loadDefault() (*configCfg, error) {
	l, err := config.Load(config.LoadOptions{})
	if err != nil {
		return nil, err
	}
	return &l.Config, nil
}

type configCfg = config.Config
