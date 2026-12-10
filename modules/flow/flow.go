// Package flow draws how traffic moves through the services of a server: from
// the outside to the web server, on to the application and from there to
// databases, caches and queues, with the share of requests that succeed or
// fail.
//
// It collects nothing itself. Every module that can see part of the picture
// declares a widget of type Flow (for example "nginx.flow") and reports its part
// under the names of the services it sees; the core joins the parts by name
// and starts, while the map is on screen, the modules detected on this
// machine. So the map follows what is installed: nginx, Apache or Caddy in
// front, whichever stores behind, and a service nobody reports simply does not
// appear. See pkg/module/flow.go for how a module reports.
package flow

import (
	"context"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

// Module implements module.Module.
type Module struct{}

// New returns the flow module.
func New() *Module { return &Module{} }

// Name implements module.Module.
func (*Module) Name() string { return "flow" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	return []module.WidgetSpec{{
		ID: "flow.map", Title: "traffic map", Type: module.Flow, Merge: true,
		Description: "Where traffic goes: clients, web server, application, databases, caches and queues, with rates and the share that fails",
	}}
}

// Detect implements module.Module. The map needs the modules that feed it, so
// it is not part of the presets until enough of them do; ask for it in a page
// of your own (`flow.map`).
func (*Module) Detect(context.Context, module.DetectEnv) module.Detection { return module.Detection{} }

// Start implements module.Module. Nothing to collect: the core joins what the
// other modules report.
func (*Module) Start(context.Context, module.Runtime) error { return nil }

// Stop implements module.Module.
func (*Module) Stop() error { return nil }
