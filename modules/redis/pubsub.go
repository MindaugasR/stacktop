package redis

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

const (
	channelLimit       = 200 // channels asked about with PUBSUB NUMSUB
	messageBurst       = 200 // messages shown per second; the rest are counted
	messageMaxText     = 300
	channelPickerLimit = 200
)

// pollChannels fills redis.channels: every active channel with its subscribers.
func (p *poller) pollChannels(in info) {
	td := module.TableData{Columns: []module.Column{{Title: "CHANNEL"}, {Title: "SUBSCRIBERS", Align: module.AlignRight}}}
	raw, err := p.c.do("PUBSUB", "CHANNELS")
	if err != nil {
		p.emit(idChannels, refused("channels", err))
		return
	}
	list, _ := raw.([]any)
	var names []string
	for _, v := range list {
		names = append(names, asString(v))
	}
	sort.Strings(names)
	extra := 0
	if len(names) > channelLimit {
		extra, names = len(names)-channelLimit, names[:channelLimit]
	}
	type ch struct {
		name string
		subs int64
	}
	var chs []ch
	if len(names) > 0 {
		reply, err := p.c.do(append([]string{"PUBSUB", "NUMSUB"}, names...)...)
		if err != nil {
			p.emit(idChannels, refused("channels", err))
			return
		}
		pairs, _ := reply.([]any)
		for i := 0; i+1 < len(pairs); i += 2 {
			chs = append(chs, ch{asString(pairs[i]), asInt(pairs[i+1])})
		}
	}
	sort.SliceStable(chs, func(i, j int) bool { return chs[i].subs > chs[j].subs })
	for _, c := range chs {
		td.Rows = append(td.Rows, []module.Cell{{Text: c.name}, {Text: fmtCount(float64(c.subs))}})
	}
	if extra > 0 {
		td.Rows = append(td.Rows, []module.Cell{{Text: fmt.Sprintf("… and %d more channels", extra)}, {}})
	}
	if len(td.Rows) == 0 {
		td.Rows = [][]module.Cell{{{Text: fmt.Sprintf("no active channels (%d pattern subscriptions)", in.int("pubsub_patterns"))}, {}}}
	}
	p.emit(idChannels, td)
}

// refused is a one-row table that says what the server did not allow.
func refused(what string, err error) module.TableData {
	msg := err.Error()
	return module.TableData{Columns: []module.Column{{Title: strings.ToUpper(what)}},
		Rows: [][]module.Cell{{{Text: "cannot read " + what + ": " + msg, Severity: module.SevWarn}}}}
}

// subscriber follows messages on the patterns the user chose. It is the one
// thing in this module that makes the server send us data, so it exists only
// when `pubsub_patterns` is set and the widget is shown.
type subscriber struct {
	m        *Module
	s        settings
	patterns []string
}

func (m *Module) startMessages(ctx context.Context, s settings) {
	sub := &subscriber{m: m, s: s, patterns: m.rt.Config.Strings("pubsub_patterns")}
	if len(sub.patterns) == 0 {
		m.rt.Emit.Emit(idMessages, module.LogLine{Time: time.Now(), Level: module.LevelInfo,
			Text: "choose what to watch: modules.redis.pubsub_patterns: [\"orders.*\"]  (\"*\" shows every message)"})
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		sub.run(ctx)
	}()
}

// Control implements module.Controllable: the channel picker of redis.messages.
func (m *Module) Control(ev module.ControlEvent) {
	if ev.Widget != idMessages || ev.Control != ctlChannel {
		return
	}
	m.mu.Lock()
	if ev.Value == m.sel || (ev.Value != allChannels && !m.knows(ev.Value)) {
		m.mu.Unlock()
		return
	}
	m.sel = ev.Value
	m.mu.Unlock()
	m.rt.Emit.Clear(idMessages) // what is on screen is from other channels
	m.publishChannels()
	text := "showing every channel"
	if ev.Value != allChannels {
		text = "showing only " + ev.Value
	}
	m.rt.Emit.Emit(idMessages, module.LogLine{Time: time.Now(), Level: module.LevelInfo, Source: "stacktop", Text: text})
}

func (m *Module) knows(ch string) bool {
	_, ok := m.seen[ch]
	return ok
}

// note remembers a channel a message arrived on, so the picker can offer it.
func (m *Module) note(ch string) {
	m.mu.Lock()
	if _, ok := m.seen[ch]; !ok && len(m.seen) < channelPickerLimit {
		m.seen[ch] = struct{}{}
		m.ctlDirty = true
	}
	m.mu.Unlock()
}

// selected is the channel to show, or allChannels.
func (m *Module) selected() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sel
}

// publishChannels sends the picker its options: all, then the channels seen, by name.
func (m *Module) publishChannels() {
	m.mu.Lock()
	opts := []string{allChannels}
	var names []string
	for c := range m.seen {
		names = append(names, c)
	}
	sort.Strings(names)
	opts = append(opts, names...)
	st := module.ControlState{Options: opts, Value: m.sel}
	m.ctlDirty, m.ctlAt = false, time.Now()
	m.mu.Unlock()
	m.rt.Emit.Control(idMessages, ctlChannel, st)
}

// refreshPicker re-sends the options when new channels appeared, at most once a second.
func (m *Module) refreshPicker() {
	m.mu.Lock()
	due := m.ctlDirty && time.Since(m.ctlAt) >= time.Second
	m.mu.Unlock()
	if due {
		m.publishChannels()
	}
}

func (b *subscriber) say(lvl module.Level, text string) {
	b.m.rt.Emit.Emit(idMessages, module.LogLine{Time: time.Now(), Level: lvl, Source: "stacktop", Text: text})
}

func (b *subscriber) run(ctx context.Context) {
	failed := false
	for ctx.Err() == nil {
		err := b.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failed = true
			b.say(module.LevelWarn, "subscription lost: "+describe(b.s.addr, err)+"; retrying")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
	_ = failed
}

// session runs one connection: subscribe, then read messages until it breaks.
func (b *subscriber) session(ctx context.Context) error {
	c, err := dial(ctx, b.s.addr, b.s.tls, ioTimeout)
	if err != nil {
		return err
	}
	defer c.close()
	if err := c.auth(b.s.user, b.s.pass); err != nil {
		return err
	}
	_, _ = c.do("CLIENT", "SETNAME", "stacktop-subscriber")
	if _, err := c.do(append([]string{"PSUBSCRIBE"}, b.patterns...)...); err != nil {
		return err
	}
	// The reply to PSUBSCRIBE is one confirmation per pattern; the first was read by do.
	for i := 1; i < len(b.patterns); i++ {
		if _, err := c.read(); err != nil {
			return err
		}
	}
	b.m.publishChannels()
	b.say(module.LevelInfo, "watching "+strings.Join(b.patterns, ", "))
	stop := context.AfterFunc(ctx, func() { c.close() })
	defer stop()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // new channels reach the picker even when messages stop coming
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
				b.m.refreshPicker()
			}
		}
	}()

	windowStart, shown, skipped := time.Now(), 0, 0
	for {
		_ = c.c.SetReadDeadline(time.Time{}) // wait as long as it takes
		v, err := c.read()
		if err != nil {
			return err
		}
		msg, _ := v.([]any)
		if len(msg) < 4 || asString(msg[0]) != "pmessage" {
			continue
		}
		channel := asString(msg[2])
		b.m.note(channel)
		if sel := b.m.selected(); sel != allChannels && sel != channel {
			continue
		}
		if now := time.Now(); now.Sub(windowStart) >= time.Second {
			if skipped > 0 {
				b.say(module.LevelWarn, fmt.Sprintf("… %d messages not shown (more than %d a second)", skipped, messageBurst))
			}
			windowStart, shown, skipped = now, 0, 0
		}
		if shown >= messageBurst {
			skipped++
			continue
		}
		shown++
		b.m.rt.Emit.Emit(idMessages, module.LogLine{Time: time.Now(), Level: module.LevelInfo, Source: channel,
			Text: b.render(asString(msg[3]))})
	}
}

func (b *subscriber) render(payload string) string {
	if b.m.rt.Config.Bool("pubsub_redact", false) {
		return fmt.Sprintf("%d bytes", len(payload))
	}
	payload = strings.Join(strings.Fields(payload), " ")
	if r := []rune(payload); len(r) > messageMaxText {
		payload = string(r[:messageMaxText]) + "…"
	}
	return b.m.rt.Services.Mask(payload)
}
