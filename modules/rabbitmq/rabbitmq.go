// Package rabbitmq watches a RabbitMQ broker through its management HTTP API
// (queues, message rates, connections, consumers, nodes) and its log file.
// It only reads: no queue is ever declared, purged or deleted.
package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	defaultInterval = 3 * time.Second
	minInterval     = time.Second
	defaultURL      = "http://127.0.0.1:15672"
	defaultQueues   = 30

	idStats       = "rabbitmq.stats"
	idMessages    = "rabbitmq.messages"
	idReady       = "rabbitmq.ready"
	idUnacked     = "rabbitmq.unacked"
	idPublish     = "rabbitmq.publish"
	idFlow        = "rabbitmq.flow"
	idDeliver     = "rabbitmq.deliver"
	idAck         = "rabbitmq.ack"
	idMemory      = "rabbitmq.memory"
	idFDs         = "rabbitmq.fds"
	idQueues      = "rabbitmq.queues"
	idQueue       = "rabbitmq.queue"
	idDepth       = "rabbitmq.depth"
	idConnections = "rabbitmq.connections"
	idConsumers   = "rabbitmq.consumers"
	idExchanges   = "rabbitmq.exchanges"
	idNodes       = "rabbitmq.nodes"
	idLog         = "rabbitmq.log"
	ctlQueue      = "queue"

	// HintManagement explains how to turn the API on.
	HintManagement = "enable the management plugin: rabbitmq-plugins enable rabbitmq_management (HTTP API on port 15672)"
)

var apiWidgets = []string{idStats, idMessages, idReady, idUnacked, idPublish, idDeliver, idAck, idMemory, idFDs,
	idQueues, idQueue, idDepth, idConnections, idConsumers, idExchanges, idNodes}

// Module implements module.Module and module.Controllable.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	sel    string // queue in view: "vhost/name"
	kick   chan struct{}
}

// New returns the rabbitmq module.
func New() *Module { return &Module{kick: make(chan struct{}, 1)} }

// Name implements module.Module.
func (*Module) Name() string { return "rabbitmq" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"default", "prod", "dev", "tv"}
	w := func(id, title string, t module.WidgetType, desc string, in []string) module.WidgetSpec {
		return module.WidgetSpec{ID: id, Title: title, Type: t, Description: desc, DefaultIn: in}
	}
	queue := w(idQueue, "queue", module.Stat, "One queue in detail; pick it with [ ] (zoom)", nil)
	queue.Controls = []module.ControlSpec{{ID: ctlQueue, Label: "queue", Kind: module.Select, Key: "[ ]", Description: "Which queue to show"}}
	queue.Detail = []string{idDepth}
	return []module.WidgetSpec{
		w(idStats, "rabbitmq", module.Stat, "Version, queues, connections, channels, consumers, ready and unacked messages, alarms", def),
		w(idMessages, "messages", module.Sparkline, "Messages in all queues (ready + unacked) over time", def),
		w(idReady, "ready", module.Sparkline, "Messages ready to be delivered over time", nil),
		w(idUnacked, "unacked", module.Sparkline, "Delivered but not yet acknowledged messages over time", nil),
		w(idFlow, "rabbitmq traffic", module.Flow, "RabbitMQ's part of the traffic map: messages published per second, how many wait", nil),
		w(idPublish, "published/s", module.Sparkline, "Messages published per second", def),
		w(idDeliver, "delivered/s", module.Sparkline, "Messages delivered to consumers per second", nil),
		w(idAck, "acked/s", module.Sparkline, "Messages acknowledged per second", nil),
		w(idMemory, "memory", module.Gauge, "Memory of the node against its high watermark", []string{"dev"}),
		w(idFDs, "file descriptors", module.Gauge, "File descriptors used by the node", nil),
		w(idQueues, "queues", module.Table, "Queues, deepest first: state, messages, rates, consumers, memory", def),
		queue,
		w(idDepth, "queue depth", module.Sparkline, "Messages of the queue chosen in the queue widget over time", nil),
		w(idConnections, "connections", module.Table, "Client connections: user, state, channels, traffic", []string{"dev"}),
		w(idConsumers, "consumers", module.Table, "Consumers: queue, tag, prefetch, whether they ack", nil),
		w(idExchanges, "exchanges", module.Table, "Exchanges with their message rates in and out", nil),
		w(idNodes, "nodes", module.Table, "Cluster nodes: uptime, memory, disk, file descriptors, alarms", []string{"prod"}),
		w(idLog, "rabbitmq log", module.LogStream, "The broker's log file", def),
	}
}

var confFiles = []string{"/etc/rabbitmq/rabbitmq.conf", "/etc/rabbitmq/rabbitmq-env.conf", "/etc/rabbitmq/enabled_plugins"}

var portRe = regexp.MustCompile(`^management\.(?:tcp\.port|listener\.port)\s*=\s*(\d+)`)

// Detect implements module.Module.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	procs := env.Processes()
	running := slices.Contains(procs, "rabbitmq-server")
	installed := false
	for _, p := range confFiles {
		if _, err := env.Stat(p); err == nil {
			installed = true
			break
		}
	}
	if !running && !installed {
		return module.Detection{}
	}
	d := module.Detection{Found: true, Details: map[string]string{}}
	switch {
	case running && installed:
		d.Confidence = 1
	case running:
		d.Confidence = 0.9
	default:
		d.Confidence = 0.7
	}
	var hints []string
	port := "15672"
	if b, err := env.ReadFile("/etc/rabbitmq/rabbitmq.conf"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if m := portRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				port = m[1]
			}
		}
	}
	if b, err := env.ReadFile("/etc/rabbitmq/enabled_plugins"); err == nil && !strings.Contains(string(b), "rabbitmq_management") {
		hints = append(hints, HintManagement)
	}
	d.Details["url"] = "http://127.0.0.1:" + port
	if m, _ := env.Glob("/var/log/rabbitmq/rabbit@*.log"); len(m) > 0 {
		sort.Strings(m)
		d.Details["log_file"] = m[0]
	}
	d.Hint = strings.Join(hints, "; ")
	if d.Hint != "" {
		d.Details["hint"] = d.Hint
	}
	return d
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("rabbitmq: already started")
	}
	cfg := rt.Config
	base := cfg.String("url", defaultURL)
	if base == "auto" || base == "" {
		base = defaultURL
	}
	user, pass := cfg.String("username", "guest"), cfg.String("password", "guest")
	if f := cfg.String("password_file", ""); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return fmt.Errorf("rabbitmq: password_file: %w", err)
		}
		pass = strings.TrimRight(string(b), "\r\n")
	}
	m.sel = ""
	ctx, cancel := context.WithCancel(ctx)
	started := 0
	if slices.ContainsFunc(rt.Widgets, func(id string) bool { return slices.Contains(apiWidgets, id) }) {
		started++
		p := &poller{m: m, rt: rt, c: newClient(base, user, pass, cfg.Bool("insecure_skip_verify", false)), show: map[string]bool{},
			vhost: cfg.String("vhost", ""), limit: cfg.Int("queue_limit", defaultQueues), hide: cfg.Strings("hide_queues")}
		if p.limit < 1 {
			p.limit = defaultQueues
		}
		for _, id := range rt.Widgets {
			p.show[id] = true
		}
		every := max(cfg.Duration("interval", defaultInterval), minInterval)
		m.wg.Add(1)
		go func() { defer m.wg.Done(); p.run(ctx, every) }()
	}
	var problem string
	if slices.Contains(rt.Widgets, idLog) {
		path := cfg.String("log_file", "")
		if path == "" || path == "auto" {
			problem = "no log file known; set modules.rabbitmq.log_file (e.g. /var/log/rabbitmq/rabbit@host.log)"
		} else if ch, err := rt.Services.Tail(ctx, path, module.TailOptions{}); err != nil {
			problem = services.DescribeFileError(path, err)
		} else {
			started++
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				for l := range ch {
					rt.Emit.Emit(idLog, parseLogLine(l.Text, l.Time))
				}
			}()
		}
	}
	if started == 0 {
		cancel()
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: problem})
		return nil
	}
	m.cancel = cancel
	switch hint := cfg.String("hint", ""); {
	case problem != "":
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: problem})
	case hint != "":
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: hint})
	default:
		rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "watching rabbitmq"})
	}
	return nil
}

// Stop implements module.Module.
func (m *Module) Stop() error {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
	return nil
}

// Control implements module.Controllable.
func (m *Module) Control(ev module.ControlEvent) {
	if ev.Widget != idQueue || ev.Control != ctlQueue {
		return
	}
	m.mu.Lock()
	m.sel = ev.Value
	m.mu.Unlock()
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// ---- log ----

// 3.x: 2026-12-09 10:14:02.123456+00:00 [info] <0.123.0> message
var logRe = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)?(?:[+-]\d\d:\d\d)?) \[(\w+)\] (?:<[\d.]+> )?(.*)$`)

func parseLogLine(text string, read time.Time) module.LogLine {
	l := module.LogLine{Time: read, Source: "rabbitmq", Text: text}
	m := logRe.FindStringSubmatch(text)
	if m == nil {
		return l
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999-07:00", "2006-01-02 15:04:05.999999", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, m[1]); err == nil {
			l.Time = t
			break
		}
	}
	switch m[2] {
	case "debug":
		l.Level = module.LevelDebug
	case "info", "notice":
		l.Level = module.LevelInfo
	case "warning", "warn":
		l.Level = module.LevelWarn
	case "error", "critical", "alert", "emergency":
		l.Level = module.LevelError
	}
	l.Text = m[3]
	return l
}

// ---- poller ----

type poller struct {
	m     *Module
	rt    module.Runtime
	c     *client
	show  map[string]bool
	vhost string
	limit int
	hide  []string

	failing bool
}

func (p *poller) want(ids ...string) bool {
	for _, id := range ids {
		if p.show[id] {
			return true
		}
	}
	return false
}

func (p *poller) emit(id string, d module.WidgetData) {
	if p.show[id] {
		p.rt.Emit.Emit(id, d)
	}
}

func (p *poller) run(ctx context.Context, every time.Duration) {
	p.tick(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.tick(ctx)
		case <-p.m.kick:
			p.tick(ctx)
		}
	}
}

func (p *poller) selected() string {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	return p.m.sel
}

func (p *poller) tick(ctx context.Context) {
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil && ctx.Err() == nil {
			firstErr = err
		}
	}
	var ov overview
	haveOv := false
	if p.want(idStats, idMessages, idReady, idUnacked, idPublish, idDeliver, idAck, idFlow) {
		o, err := p.c.overview(ctx)
		note(err)
		ov, haveOv = o, err == nil
	}
	var nodes []node
	if p.want(idStats, idMemory, idFDs, idNodes) {
		n, err := p.c.nodes(ctx)
		note(err)
		nodes = n
	}
	var queues []queue
	if p.want(idQueues, idQueue, idDepth) {
		q, err := p.c.queues(ctx, p.vhost, max(p.limit, 100))
		note(err)
		queues = p.visible(q)
	}
	if firstErr != nil {
		if !p.failing {
			p.failing = true
			p.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(p.c.base, firstErr)})
		}
		if !haveOv && len(nodes) == 0 && len(queues) == 0 {
			return
		}
	} else if p.failing {
		p.failing = false
		p.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
	}

	if haveOv {
		spark := func(id, label string, v float64, unit string) {
			p.emit(id, module.SparklineData{Label: label, Point: v, Unit: unit})
		}
		total := float64(ov.Queue.Messages)
		spark(idMessages, fmt.Sprintf("%.0f messages", total), total, "msgs")
		spark(idReady, fmt.Sprintf("%d ready", ov.Queue.Ready), float64(ov.Queue.Ready), "msgs")
		spark(idUnacked, fmt.Sprintf("%d unacked", ov.Queue.Unacked), float64(ov.Queue.Unacked), "msgs")
		spark(idPublish, fmt.Sprintf("%.1f msg/s", ov.Messages.Publish.Rate), ov.Messages.Publish.Rate, "msg/s")
		spark(idDeliver, fmt.Sprintf("%.1f msg/s", ov.Messages.Deliver.Rate), ov.Messages.Deliver.Rate, "msg/s")
		spark(idAck, fmt.Sprintf("%.1f msg/s", ov.Messages.Ack.Rate), ov.Messages.Ack.Rate, "msg/s")
	}
	local := localNode(nodes, ov.Node)
	if haveOv && p.show[idFlow] {
		n := module.FlowNode{ID: "rabbitmq", Rate: ov.Messages.Publish.Rate, Unit: "msg/s",
			Note: fmt.Sprintf("%d ready, %d unacked, %d consumers", ov.Queue.Ready, ov.Queue.Unacked, ov.Totals.Consumers)}
		if local != nil && local.MemAlarm {
			n.Severity = module.SevError
		}
		p.emit(idFlow, module.FlowData{Nodes: []module.FlowNode{n}})
	}
	if local != nil {
		if local.MemLimit > 0 {
			sev := module.SevNone
			if local.MemAlarm {
				sev = module.SevError
			}
			p.emit(idMemory, module.GaugeData{Label: module.FormatBytes(local.MemUsed) + " / " + module.FormatBytes(local.MemLimit), Value: local.MemUsed, Max: local.MemLimit, Severity: sev})
		}
		if local.FDTotal > 0 {
			p.emit(idFDs, module.GaugeData{Label: fmt.Sprintf("%.0f / %.0f fds", local.FDUsed, local.FDTotal), Value: local.FDUsed, Max: local.FDTotal})
		}
	}
	if p.show[idStats] && haveOv {
		p.emit(idStats, statsData(ov, nodes))
	}
	if p.show[idNodes] {
		p.emit(idNodes, nodesTable(nodes))
	}
	if len(queues) > 0 || p.want(idQueues, idQueue, idDepth) {
		p.emit(idQueues, queuesTable(queues, p.limit))
		p.queueDetail(queues)
	}
	if p.show[idConnections] {
		c, err := p.c.connections(ctx, p.limit)
		note(err)
		p.emit(idConnections, connectionsTable(c))
	}
	if p.show[idConsumers] {
		c, err := p.c.consumers(ctx)
		note(err)
		p.emit(idConsumers, consumersTable(c, p.limit))
	}
	if p.show[idExchanges] {
		e, err := p.c.exchanges(ctx, 500)
		note(err)
		p.emit(idExchanges, exchangesTable(e, p.limit))
	}
}

func (p *poller) visible(q []queue) []queue {
	if len(p.hide) == 0 {
		return q
	}
	out := q[:0:0]
	for _, x := range q {
		hidden := false
		for _, pat := range p.hide {
			if ok, _ := pathMatch(pat, x.Name); ok {
				hidden = true
				break
			}
		}
		if !hidden {
			out = append(out, x)
		}
	}
	return out
}

func localNode(nodes []node, name string) *node {
	for i := range nodes {
		if nodes[i].Name == name {
			return &nodes[i]
		}
	}
	if len(nodes) > 0 {
		return &nodes[0]
	}
	return nil
}

func describe(base string, err error) string {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.msg
	}
	s := err.Error()
	if strings.Contains(s, "connection refused") || strings.Contains(s, "no such host") || strings.Contains(s, "timeout") {
		return fmt.Sprintf("management API not reachable at %s; %s", base, HintManagement)
	}
	return s
}

func qkey(q queue) string { return q.Vhost + "/" + q.Name }

// queueDetail publishes the picker, the chosen queue's stats and its depth.
func (p *poller) queueDetail(queues []queue) {
	if !p.want(idQueue, idDepth) || len(queues) == 0 {
		return
	}
	opts := make([]string, 0, len(queues))
	for _, q := range queues {
		opts = append(opts, qkey(q))
	}
	sel := p.selected()
	if !slices.Contains(opts, sel) {
		sel = opts[0]
	}
	p.rt.Emit.Control(idQueue, ctlQueue, module.ControlState{Options: opts, Value: sel})
	for _, q := range queues {
		if qkey(q) != sel {
			continue
		}
		p.emit(idQueue, queueStat(q))
		p.emit(idDepth, module.SparklineData{Label: fmt.Sprintf("%s: %d messages", q.Name, q.Messages), Point: float64(q.Messages), Unit: "msgs"})
	}
}

// ---- widget data ----

func statsData(ov overview, nodes []node) module.StatData {
	var items []module.KV
	add := func(k, v string) { items = append(items, module.KV{Key: k, Value: v}) }
	if ov.Cluster != "" {
		add("cluster", ov.Cluster)
	}
	add("version", ov.Version+" (erlang "+ov.Erlang+")")
	add("queues", strconv.Itoa(ov.Totals.Queues))
	add("connections", strconv.Itoa(ov.Totals.Connections))
	add("channels", strconv.Itoa(ov.Totals.Channels))
	add("consumers", strconv.Itoa(ov.Totals.Consumers))
	add("ready", strconv.FormatInt(ov.Queue.Ready, 10))
	unacked := module.KV{Key: "unacked", Value: strconv.FormatInt(ov.Queue.Unacked, 10)}
	items = append(items, unacked)
	if len(nodes) > 1 {
		down := 0
		for _, n := range nodes {
			if !n.Running {
				down++
			}
		}
		kv := module.KV{Key: "nodes", Value: fmt.Sprintf("%d (%d down)", len(nodes), down)}
		if down > 0 {
			kv.Severity = module.SevError
		}
		items = append(items, kv)
	}
	for _, n := range nodes {
		if n.MemAlarm {
			items = append(items, module.KV{Key: "alarm", Value: "memory high watermark on " + n.Name, Severity: module.SevError})
		}
		if n.DiskAlarm {
			items = append(items, module.KV{Key: "alarm", Value: "disk space low on " + n.Name, Severity: module.SevError})
		}
		if len(n.Partitions) > 0 {
			items = append(items, module.KV{Key: "partition", Value: n.Name + " sees a partition", Severity: module.SevError})
		}
	}
	return module.StatData{Items: items}
}

func rateText(v float64) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

func queuesTable(qs []queue, limit int) module.TableData {
	t := module.TableData{Columns: []module.Column{{Title: "QUEUE"}, {Title: "VHOST"}, {Title: "STATE"},
		{Title: "READY", Align: module.AlignRight}, {Title: "UNACKED", Align: module.AlignRight},
		{Title: "IN/s", Align: module.AlignRight}, {Title: "OUT/s", Align: module.AlignRight},
		{Title: "CONSUMERS", Align: module.AlignRight}, {Title: "MEMORY", Align: module.AlignRight}}}
	for i, q := range qs {
		if i >= limit {
			break
		}
		stateSev, consSev := module.SevNone, module.SevNone
		if q.State != "" && q.State != "running" {
			stateSev = module.SevError
		}
		if q.Cons == 0 && q.Ready > 0 {
			consSev = module.SevWarn // messages pile up with nobody to take them
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: q.Name}, {Text: q.Vhost}, {Text: q.State, Severity: stateSev},
			{Text: strconv.FormatInt(q.Ready, 10)}, {Text: strconv.FormatInt(q.Unacked, 10)},
			{Text: rateText(q.Stats.Publish.Rate)}, {Text: rateText(q.Stats.Deliver.Rate)},
			{Text: strconv.Itoa(q.Cons), Severity: consSev}, {Text: module.FormatBytes(float64(q.Memory))}})
	}
	return t
}

func queueStat(q queue) module.StatData {
	var items []module.KV
	add := func(k, v string) { items = append(items, module.KV{Key: k, Value: v}) }
	add("queue", q.Name)
	add("vhost", q.Vhost)
	state := module.KV{Key: "state", Value: q.State}
	if q.State != "" && q.State != "running" {
		state.Severity = module.SevError
	}
	items = append(items, state)
	if q.Type != "" {
		add("type", q.Type)
	}
	add("durable", strconv.FormatBool(q.Durable))
	if q.Policy != "" {
		add("policy", q.Policy)
	}
	if q.Node != "" {
		add("node", q.Node)
	}
	add("messages", strconv.FormatInt(q.Messages, 10))
	add("ready", strconv.FormatInt(q.Ready, 10))
	add("unacked", strconv.FormatInt(q.Unacked, 10))
	cons := module.KV{Key: "consumers", Value: strconv.Itoa(q.Cons)}
	if q.Cons == 0 && q.Ready > 0 {
		cons.Severity = module.SevWarn
	}
	items = append(items, cons)
	add("publish/s", strconv.FormatFloat(q.Stats.Publish.Rate, 'f', 1, 64))
	add("deliver/s", strconv.FormatFloat(q.Stats.Deliver.Rate, 'f', 1, 64))
	add("ack/s", strconv.FormatFloat(q.Stats.Ack.Rate, 'f', 1, 64))
	add("redeliver/s", strconv.FormatFloat(q.Stats.Redeliver.Rate, 'f', 1, 64))
	add("memory", module.FormatBytes(float64(q.Memory)))
	return module.StatData{Items: items}
}

func connectionsTable(cs []connection) module.TableData {
	t := module.TableData{Columns: []module.Column{{Title: "CLIENT"}, {Title: "USER"}, {Title: "VHOST"}, {Title: "STATE"},
		{Title: "CHANNELS", Align: module.AlignRight}, {Title: "RECV/s", Align: module.AlignRight}, {Title: "SEND/s", Align: module.AlignRight}}}
	for _, c := range cs {
		name := c.Props.Name
		if name == "" {
			name = fmt.Sprintf("%s:%d", c.Peer, c.Port)
		}
		sev := module.SevNone
		if c.State != "" && c.State != "running" {
			sev = module.SevWarn // blocked / blocking: the broker is applying flow control
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: name}, {Text: c.User}, {Text: c.Vhost}, {Text: c.State, Severity: sev},
			{Text: strconv.Itoa(c.Channels)}, {Text: module.FormatBytes(c.Recv.Rate)}, {Text: module.FormatBytes(c.Send.Rate)}})
	}
	return t
}

func consumersTable(cs []consumer, limit int) module.TableData {
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].Queue.Name != cs[j].Queue.Name {
			return cs[i].Queue.Name < cs[j].Queue.Name
		}
		return cs[i].Tag < cs[j].Tag
	})
	t := module.TableData{Columns: []module.Column{{Title: "QUEUE"}, {Title: "VHOST"}, {Title: "TAG"}, {Title: "CHANNEL"},
		{Title: "PREFETCH", Align: module.AlignRight}, {Title: "ACK"}, {Title: "ACTIVE"}}}
	for i, c := range cs {
		if i >= limit {
			break
		}
		ack, active := "no", "yes"
		if c.Ack {
			ack = "yes"
		}
		sev := module.SevNone
		if !c.Active {
			active, sev = "no", module.SevWarn
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: c.Queue.Name}, {Text: c.Queue.Vhost}, {Text: c.Tag}, {Text: c.Channel.Name},
			{Text: strconv.Itoa(c.Prefetch)}, {Text: ack}, {Text: active, Severity: sev}})
	}
	return t
}

func exchangesTable(es []exchange, limit int) module.TableData {
	sort.Slice(es, func(i, j int) bool {
		a, b := es[i].Stats.PublishIn.Rate, es[j].Stats.PublishIn.Rate
		if a != b {
			return a > b
		}
		return es[i].Name < es[j].Name
	})
	t := module.TableData{Columns: []module.Column{{Title: "EXCHANGE"}, {Title: "VHOST"}, {Title: "TYPE"},
		{Title: "IN/s", Align: module.AlignRight}, {Title: "OUT/s", Align: module.AlignRight}}}
	for _, e := range es {
		if len(t.Rows) >= limit {
			break
		}
		name := e.Name
		if name == "" {
			name = "(AMQP default)"
		}
		if strings.HasPrefix(name, "amq.") && e.Stats.PublishIn.Rate == 0 && e.Stats.PublishOut.Rate == 0 {
			continue // built-in and idle
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: name}, {Text: e.Vhost}, {Text: e.Type},
			{Text: rateText(e.Stats.PublishIn.Rate)}, {Text: rateText(e.Stats.PublishOut.Rate)}})
	}
	return t
}

func nodesTable(ns []node) module.TableData {
	t := module.TableData{Columns: []module.Column{{Title: "NODE"}, {Title: "STATE"}, {Title: "UPTIME", Align: module.AlignRight},
		{Title: "MEMORY", Align: module.AlignRight}, {Title: "DISK FREE", Align: module.AlignRight},
		{Title: "FDS", Align: module.AlignRight}, {Title: "SOCKETS", Align: module.AlignRight}, {Title: "PROCS", Align: module.AlignRight}, {Title: "ALARMS"}}}
	for _, n := range ns {
		state, ssev := "running", module.SevOK
		if !n.Running {
			state, ssev = "down", module.SevError
		}
		var alarms []string
		if n.MemAlarm {
			alarms = append(alarms, "memory")
		}
		if n.DiskAlarm {
			alarms = append(alarms, "disk")
		}
		if len(n.Partitions) > 0 {
			alarms = append(alarms, "partition")
		}
		asev := module.SevNone
		if len(alarms) > 0 {
			asev = module.SevError
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: n.Name}, {Text: state, Severity: ssev},
			{Text: (time.Duration(n.UptimeMS) * time.Millisecond).Truncate(time.Second).String()},
			{Text: fmt.Sprintf("%s / %s", module.FormatBytes(n.MemUsed), module.FormatBytes(n.MemLimit))},
			{Text: module.FormatBytes(n.DiskFree)},
			{Text: fmt.Sprintf("%.0f / %.0f", n.FDUsed, n.FDTotal)},
			{Text: fmt.Sprintf("%.0f / %.0f", n.SocketsUsed, n.SocketsTotal)},
			{Text: fmt.Sprintf("%.0f / %.0f", n.ProcUsed, n.ProcTotal)},
			{Text: strings.Join(alarms, ", "), Severity: asev}})
	}
	return t
}

func pathMatch(pat, s string) (bool, error) {
	if strings.HasSuffix(pat, "*") {
		return strings.HasPrefix(s, strings.TrimSuffix(pat, "*")), nil
	}
	return pat == s, nil
}
