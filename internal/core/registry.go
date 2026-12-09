// Package core wires modules together: registry, detector runner, scheduler
// and data bus. It knows nothing about rendering.
package core

import (
	"fmt"
	"strings"

	"github.com/stacktop/stacktop/pkg/module"
)

// WidgetInfo is a widget spec together with its owning module.
type WidgetInfo struct {
	module.WidgetSpec
	Module string
}

// Registry indexes modules and their widgets.
type Registry struct {
	mods    []module.Module
	byName  map[string]module.Module
	widgets map[string]WidgetInfo
	order   []string // widget ids in registration order
}

// NewRegistry validates and indexes the given modules. Widget ids must be
// prefixed with "<module>." and unique.
func NewRegistry(mods ...module.Module) (*Registry, error) {
	r := &Registry{byName: map[string]module.Module{}, widgets: map[string]WidgetInfo{}}
	for _, m := range mods {
		name := m.Name()
		if _, dup := r.byName[name]; dup {
			return nil, fmt.Errorf("duplicate module %q", name)
		}
		r.byName[name] = m
		r.mods = append(r.mods, m)
		for _, w := range m.Widgets() {
			if !strings.HasPrefix(w.ID, name+".") {
				return nil, fmt.Errorf("module %q: widget id %q must start with %q", name, w.ID, name+".")
			}
			if _, dup := r.widgets[w.ID]; dup {
				return nil, fmt.Errorf("duplicate widget id %q", w.ID)
			}
			r.widgets[w.ID] = WidgetInfo{WidgetSpec: w, Module: name}
			r.order = append(r.order, w.ID)
		}
	}
	return r, nil
}

// DefaultRegistry indexes every module registered through module.Register.
func DefaultRegistry() (*Registry, error) { return NewRegistry(module.Registered()...) }

// Modules returns the modules in registration order.
func (r *Registry) Modules() []module.Module { return r.mods }

// Module looks a module up by name.
func (r *Registry) Module(name string) (module.Module, bool) {
	m, ok := r.byName[name]
	return m, ok
}

// Widget looks a widget up by id.
func (r *Registry) Widget(id string) (WidgetInfo, bool) {
	w, ok := r.widgets[id]
	return w, ok
}

// WidgetIDs lists all widget ids in registration order.
func (r *Registry) WidgetIDs() []string { return r.order }
