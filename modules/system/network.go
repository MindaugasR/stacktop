package system

import (
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

const (
	idNetwork = "system.network"
	idConns   = "system.network.conns"
	ctlIface  = "iface"
	allIfaces = "all"

	connHistory  = 500 // events kept so the log can be rebuilt when the interface changes
	maxExisting  = 50  // connections already open at start that are listed once
	maxConnEvent = 200 // per sample, so a connection storm cannot flood the bus
)

// netView is the state the network widgets share: which interface the user
// picked, which exist, and the recent connection events. It is the module-side
// half of the "interface" control; the core draws the control and tells us
// about changes through Module.Control.
type netView struct {
	mu    sync.Mutex
	rt    module.Runtime
	bound bool
	sel   string   // "" = all physical interfaces
	opts  []string // interface names, physical first
	hist  []connEvent
	// listed is set once the connections open at start have been logged. The
	// module restarts whenever the zoom view opens or closes; the core keeps the
	// log across restarts, so listing them again would only duplicate lines.
	listed bool
}

type connEvent struct {
	iface string
	line  module.LogLine
}

func (n *netView) bind(rt module.Runtime) {
	n.mu.Lock()
	n.rt, n.bound = rt, true
	n.mu.Unlock()
}

// selected is the chosen interface, "" for all. Safe on a nil view.
func (n *netView) selected() string {
	if n == nil {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.sel
}

// firstListing reports whether this is the first time the already-open
// connections are listed, and records that they have been.
func (n *netView) firstListing() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	first := !n.listed
	n.listed = true
	return first
}

func (n *netView) options() []string { return append([]string{allIfaces}, n.opts...) }

func (n *netView) value() string {
	if n.sel == "" {
		return allIfaces
	}
	return n.sel
}

// setOptions records the interfaces that exist and publishes the control state.
func (n *netView) setOptions(names []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.opts = slices.Clone(names)
	if n.bound {
		n.rt.Emit.Control(idNetwork, ctlIface, module.ControlState{Options: n.options(), Value: n.value()})
	}
}

// choose applies the user's pick: history that no longer applies is cleared and
// the connection log is rebuilt from what we remember for that interface.
func (n *netView) choose(value string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if value != allIfaces && !slices.Contains(n.opts, value) {
		return
	}
	if value == allIfaces {
		value = ""
	}
	if value == n.sel {
		return
	}
	n.sel = value
	if !n.bound {
		return
	}
	n.rt.Emit.Control(idNetwork, ctlIface, module.ControlState{Options: n.options(), Value: n.value()})
	n.rt.Emit.Clear(idNetwork) // the throughput history belongs to the previous choice
	n.rt.Emit.Clear(idConns)
	for _, e := range n.hist {
		if n.sel == "" || e.iface == n.sel {
			n.rt.Emit.Emit(idConns, e.line)
		}
	}
}

// publish remembers a connection event and shows it if it matches the choice.
func (n *netView) publish(e connEvent) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.hist = append(n.hist, e); len(n.hist) > connHistory {
		n.hist = n.hist[len(n.hist)-connHistory:]
	}
	if n.bound && (n.sel == "" || e.iface == n.sel) {
		n.rt.Emit.Emit(idConns, e.line)
	}
}

// Control implements module.Controllable.
func (m *Module) Control(ev module.ControlEvent) {
	if ev.Widget == idNetwork && ev.Control == ctlIface {
		m.net.choose(ev.Value)
	}
}

// ---- interface list (detail table + control options) ----

// orderedIfaces lists interface names with real ones first, then by name.
func orderedIfaces(ifs []module.NetIface) []module.NetIface {
	sorted := slices.Clone(ifs)
	sort.SliceStable(sorted, func(i, j int) bool {
		pi, pj := physicalIface(sorted[i].Name), physicalIface(sorted[j].Name)
		if pi != pj {
			return pi
		}
		return sorted[i].Name < sorted[j].Name
	})
	return sorted
}

// ---- connection log ----

type connKey struct{ local, remote netip.AddrPort }

type trackedConn struct {
	first      time.Time
	inbound    bool
	iface      string
	sent, recv uint64 // last known byte counters, for the closing line
	haveBytes  bool
}

// classifyConn says which interface a connection belongs to (the one that owns
// its local address; "?" if none does) and whether it was accepted by one of
// our listeners.
func classifyConn(local netip.AddrPort, owners map[netip.Addr]string, listeners map[uint16][]netip.Addr) (iface string, inbound bool) {
	iface = owners[local.Addr()]
	if iface == "" {
		iface = "?"
	}
	for _, a := range listeners[local.Port()] {
		if a.IsUnspecified() || a == local.Addr() {
			return iface, true
		}
	}
	return iface, false
}

// listenerPorts collects the local addresses of every listening socket by port.
func listenerPorts(conns []module.Conn) map[uint16][]netip.Addr {
	out := map[uint16][]netip.Addr{}
	for _, c := range conns {
		if c.State == module.StateListen {
			out[c.Local.Port()] = append(out[c.Local.Port()], c.Local.Addr())
		}
	}
	return out
}

type connSampler struct {
	rt   module.Runtime
	view *netView
	prev map[connKey]trackedConn
}

// ifaceOwners maps every local address to the interface that carries it.
func ifaceOwners(addrs map[string][]netip.Addr) map[netip.Addr]string {
	out := map[netip.Addr]string{}
	names := make([]string, 0, len(addrs))
	for n := range addrs {
		names = append(names, n)
	}
	sort.Strings(names) // deterministic if two interfaces share an address
	for _, n := range names {
		for _, a := range addrs[n] {
			if _, taken := out[a]; !taken {
				out[a] = n
			}
		}
	}
	return out
}

func (s *connSampler) sample(now time.Time) error {
	p := s.rt.Services.Proc()
	conns, err := p.TCPConns()
	if err != nil {
		return err
	}
	addrs, _ := p.IfaceAddrs() // without addresses every connection is attributed to "?"
	owners := ifaceOwners(addrs)

	listeners := listenerPorts(conns)
	cur := map[connKey]module.Conn{}
	for _, c := range conns {
		if c.State.Live() {
			cur[connKey{c.Local, c.Remote}] = c
		}
	}
	// byte counters are a bonus for the closing line; the log works without them
	counters := map[connKey]module.ConnBytes{}
	if bs, err := p.TCPBytes(); err == nil {
		for _, b := range bs {
			if b.HaveBytes {
				counters[connKey{b.Local, b.Remote}] = b
			}
		}
	}

	baseline := s.prev == nil
	listExisting := baseline && s.view.firstListing()
	next := make(map[connKey]trackedConn, len(cur))
	var events []connEvent
	add := func(tc trackedConn, k connKey, c module.Conn, closed bool, note string) {
		events = append(events, connEvent{iface: tc.iface, line: module.LogLine{
			Time: now, Level: module.LevelInfo, Source: tc.iface, Text: connText(tc.inbound, k, c.State, closed, note),
		}})
	}
	existing := 0
	// stable order: by remote address then ports
	keys := make([]connKey, 0, len(cur))
	for k := range cur {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].remote.String()+keys[i].local.String() < keys[j].remote.String()+keys[j].local.String()
	})
	for _, k := range keys {
		c := cur[k]
		tc, seen := s.prev[k]
		if b, ok := counters[k]; ok {
			tc.sent, tc.recv, tc.haveBytes = b.BytesSent, b.BytesRecv, true
		}
		if seen {
			next[k] = tc
			continue
		}
		tc.first = now
		tc.iface, tc.inbound = classifyConn(c.Local, owners, listeners)
		next[k] = tc
		if baseline {
			if existing++; listExisting && existing <= maxExisting {
				add(tc, k, c, false, "already open")
			}
			continue
		}
		add(tc, k, c, false, "")
	}
	gone := make([]connKey, 0)
	for k := range s.prev {
		if _, still := cur[k]; !still {
			gone = append(gone, k)
		}
	}
	sort.Slice(gone, func(i, j int) bool { return gone[i].remote.String() < gone[j].remote.String() })
	for _, k := range gone {
		tc := s.prev[k]
		note := "after " + shortDuration(now.Sub(tc.first))
		if tc.haveBytes {
			note += fmt.Sprintf("  ↓%s ↑%s", module.FormatBytes(float64(tc.recv)), module.FormatBytes(float64(tc.sent)))
		}
		add(tc, k, module.Conn{}, true, note)
	}
	s.prev = next
	if len(events) > maxConnEvent {
		events = events[len(events)-maxConnEvent:]
	}
	for _, e := range events {
		s.view.publish(e)
	}
	return nil
}

func connText(inbound bool, k connKey, st module.ConnState, closed bool, note string) string {
	local := fmt.Sprintf(":%d", k.local.Port())
	remote := k.remote.String()
	arrow, dir := "↑ out", local+" → "+remote
	if inbound {
		arrow, dir = "↓ in ", remote+" → "+local
	}
	switch {
	case closed:
		return fmt.Sprintf("✕ closed %s  %s %s", arrowDir(inbound), dir, note)
	case note != "":
		return fmt.Sprintf("%s  %s  %s (%s)", arrow, dir, st, note)
	}
	return fmt.Sprintf("%s  %s  %s", arrow, dir, st)
}

func arrowDir(inbound bool) string {
	if inbound {
		return "↓"
	}
	return "↑"
}

func shortDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return "<1s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}
