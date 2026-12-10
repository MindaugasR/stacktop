// Package core wires modules together: registry, detector runner, scheduler
// and data bus. It knows nothing about rendering.
package core

import (
	"fmt"
	"slices"
	"strings"

	"github.com/MindaugasR/stacktop/pkg/module"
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
	for _, id := range r.order { // needs every id registered, so a second pass
		if err := r.validateView(r.widgets[id]); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// ReservedKeys are the keys the core uses itself; controls may not take them.
var ReservedKeys = []string{"q", "p", "?", "/", ":", "tab", "shift+tab", "enter", "esc", "ctrl+c", "e",
	"1", "2", "3", "4", "5", "6", "7", "8", "9"}

// ControlKeys splits a control's Key into the keys that operate it.
func ControlKeys(c module.ControlSpec) []string { return strings.Fields(c.Key) }

// Feeders lists the Flow widgets that report a part of the traffic map: every
// Flow widget that is not itself a map (Merge).
func (r *Registry) Feeders() []string {
	var out []string
	for _, id := range r.order {
		if w := r.widgets[id]; w.Type == module.Flow && !w.Merge {
			out = append(out, id)
		}
	}
	return out
}

func (r *Registry) validateView(w WidgetInfo) error {
	if w.Merge && w.Type != module.Flow {
		return fmt.Errorf("widget %q: only a flow widget can merge", w.ID)
	}
	for _, d := range w.Detail {
		dw, ok := r.widgets[d]
		if !ok || dw.Module != w.Module {
			return fmt.Errorf("widget %q: detail %q is not a widget of module %q", w.ID, d, w.Module)
		}
	}
	ids, keys := map[string]bool{}, map[string]string{}
	for _, c := range w.Controls {
		if c.ID == "" || ids[c.ID] {
			return fmt.Errorf("widget %q: control id %q is empty or duplicated", w.ID, c.ID)
		}
		ids[c.ID] = true
		ks := ControlKeys(c)
		switch want := map[module.ControlKind]int{module.Select: 2, module.Toggle: 1, module.Action: 1}[c.Kind]; {
		case want == 0:
			return fmt.Errorf("widget %q: control %q has an unknown kind", w.ID, c.ID)
		case len(ks) != want:
			return fmt.Errorf("widget %q: control %q needs %d key(s), has %q", w.ID, c.ID, want, c.Key)
		}
		for _, k := range ks {
			if slices.Contains(ReservedKeys, k) {
				return fmt.Errorf("widget %q: control %q uses reserved key %q", w.ID, c.ID, k)
			}
			if other, dup := keys[k]; dup {
				return fmt.Errorf("widget %q: key %q is used by both %q and %q", w.ID, k, other, c.ID)
			}
			keys[k] = c.ID
		}
	}
	return nil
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

// ModuleWidgets lists the widget ids of one module in registration order.
func (r *Registry) ModuleWidgets(name string) []string {
	var out []string
	for _, id := range r.order {
		if r.widgets[id].Module == name {
			out = append(out, id)
		}
	}
	return out
}

// WidgetIDs lists all widget ids in registration order.
func (r *Registry) WidgetIDs() []string { return r.order }
