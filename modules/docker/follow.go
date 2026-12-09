package docker

import (
	"context"
	"slices"
	"time"

	"github.com/MindaugasR/stacktop/modules/logs"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// follower streams the log of one container into docker.logs.
type follower struct {
	name, id string
	cancel   context.CancelFunc
	done     chan struct{}
}

func (m *Module) logsVisible() bool { return slices.Contains(m.rt.Widgets, idLogs) }

// publishSelection tells the core which containers can be picked and keeps the
// log follower on the picked one (or the first listed, if nothing was picked).
func (m *Module) publishSelection(ctx context.Context, names []string, ids map[string]string) {
	m.mu.Lock()
	m.names, m.ids = names, ids
	if m.sel != "" && ids[m.sel] == "" {
		m.sel = "" // it is gone: fall back to the default
	}
	eff := m.sel
	if eff == "" && len(names) > 0 {
		eff = names[0]
	}
	m.mu.Unlock()
	m.rt.Emit.Control(idContainers, ctlContainer, module.ControlState{Options: names, Value: eff})
	m.rt.Emit.Control(idContainers, ctlAll, module.ControlState{On: m.showAllLocked()})
	if m.logsVisible() {
		m.followContainer(ctx, eff, ids[eff])
	}
}

func (m *Module) showAllLocked() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.showAll
}

func (m *Module) stopFollower() {
	m.mu.Lock()
	f := m.follow
	m.follow = nil
	m.mu.Unlock()
	if f != nil {
		f.cancel()
		<-f.done
	}
}

// followContainer makes sure the log of name is being followed. Switching
// containers drops the old lines: they belong to another container.
func (m *Module) followContainer(ctx context.Context, name, id string) {
	m.mu.Lock()
	cur := m.follow
	m.mu.Unlock()
	if cur != nil && cur.name == name && cur.id == id { // a recreated container has a new id
		return
	}
	m.stopFollower()
	m.rt.Emit.Clear(idLogs)
	if name == "" || id == "" {
		return
	}
	fctx, cancel := context.WithCancel(ctx)
	f := &follower{name: name, id: id, cancel: cancel, done: make(chan struct{})}
	m.mu.Lock()
	m.follow = f
	m.mu.Unlock()
	go func() {
		defer close(f.done)
		m.followLoop(fctx, name, id)
	}()
}

func (m *Module) followLoop(ctx context.Context, name, id string) {
	tty, _ := m.cl.isTTY(ctx, id)
	emit := func(l logLine) {
		lvl := logs.DetectLevel(l.text)
		m.rt.Emit.Emit(idLogs, module.LogLine{Time: l.at, Level: lvl, Source: name, Text: l.text})
	}
	tail := logTail
	for ctx.Err() == nil {
		err := m.cl.followLogs(ctx, id, tty, tail, emit)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			m.rt.Log.Debugf("docker: log stream of %s: %v", name, err)
		}
		tail = "0" // after a reconnect only new output; the old lines are already shown
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
