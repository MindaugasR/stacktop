// Package services holds the shared infrastructure modules reuse: the file
// tailer, /proc readers, the secret masker and the clock.
package services

import (
	"context"
	"net/netip"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Services implements module.Services.
type Services struct {
	tailer *Tailer
	proc   *ProcFS
	masker *Masker
	clk    module.Clock
}

var _ module.Services = (*Services)(nil)

// Options configure New.
type Options struct {
	ProcRoot string       // default "/proc"
	Clock    module.Clock // default wall clock
	// IfaceAddrs overrides how interface addresses are read (tests); the
	// default asks the kernel through the standard library.
	IfaceAddrs func() (map[string][]netip.Addr, error)
	// TCPBytes overrides the sock_diag query (tests).
	TCPBytes func() ([]module.ConnBytes, error)
}

// New builds the shared services.
func New(o Options) *Services {
	if o.ProcRoot == "" {
		o.ProcRoot = "/proc"
	}
	if o.Clock == nil {
		o.Clock = RealClock{}
	}
	proc := NewProcFS(o.ProcRoot, o.Clock)
	if o.IfaceAddrs != nil {
		proc.ifaceAddrs = o.IfaceAddrs
	}
	if o.TCPBytes != nil {
		proc.tcpBytes = o.TCPBytes
	}
	return &Services{
		tailer: NewTailer(o.Clock),
		proc:   proc,
		masker: NewMasker(),
		clk:    o.Clock,
	}
}

// Tail implements module.Services.
func (s *Services) Tail(ctx context.Context, path string, opts module.TailOptions) (<-chan module.Line, error) {
	return s.tailer.Tail(ctx, path, opts)
}

// Proc implements module.Services.
func (s *Services) Proc() module.ProcFS { return s.proc }

// Mask implements module.Services.
func (s *Services) Mask(str string) string { return s.masker.Mask(str) }

// Clock implements module.Services.
func (s *Services) Clock() module.Clock { return s.clk }

// Close releases the watcher.
func (s *Services) Close() error { return s.tailer.Close() }
