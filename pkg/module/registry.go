package module

import (
	"fmt"
	"sort"
	"sync"
)

var (
	regMu sync.RWMutex
	reg   = map[string]Module{}
)

// Register adds a module; built-in modules call it from init(). It panics on
// an empty or duplicate name, which is a programming error.
func Register(m Module) {
	regMu.Lock()
	defer regMu.Unlock()
	name := m.Name()
	if name == "" {
		panic("module: Register with empty name")
	}
	if _, dup := reg[name]; dup {
		panic(fmt.Sprintf("module: duplicate registration of %q", name))
	}
	reg[name] = m
}

// Registered returns all registered modules sorted by name.
func Registered() []Module {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]Module, 0, len(reg))
	for _, m := range reg {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}
