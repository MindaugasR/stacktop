// Package kafka watches a Kafka (or Redpanda) cluster over the Kafka protocol:
// brokers, topics, partitions, message rates, consumer groups and their lag.
// The client is read-only; it never creates topics or commits offsets.
package kafka

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	defaultInterval = 5 * time.Second
	minInterval     = time.Second
	defaultBroker   = "127.0.0.1:9092"
	defaultLimit    = 30
	defaultGroups   = 50

	idStats      = "kafka.stats"
	idBrokers    = "kafka.brokers"
	idTopics     = "kafka.topics"
	idPartitions = "kafka.partitions"
	idProblems   = "kafka.problems"
	idGroups     = "kafka.groups"
	idLag        = "kafka.lag"
	idFlow       = "kafka.flow"
	idIn         = "kafka.in"
	idOut        = "kafka.out"
	idLagTotal   = "kafka.lagtotal"
	ctlTopic     = "topic"
)

var allWidgets = []string{idStats, idBrokers, idTopics, idPartitions, idProblems, idGroups, idLag, idIn, idOut, idLagTotal}

// Module implements module.Module and module.Controllable.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	sel    string
	kick   chan struct{}
}

// New returns the kafka module.
func New() *Module { return &Module{kick: make(chan struct{}, 1)} }

// Name implements module.Module.
func (*Module) Name() string { return "kafka" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"default", "prod", "dev", "tv"}
	w := func(id, title string, t module.WidgetType, desc string, in []string) module.WidgetSpec {
		return module.WidgetSpec{ID: id, Title: title, Type: t, Description: desc, DefaultIn: in}
	}
	parts := w(idPartitions, "partitions", module.Table, "Partitions of one topic: leader, replicas, in-sync replicas, offsets; pick the topic with [ ] (zoom)", nil)
	parts.Controls = []module.ControlSpec{{ID: ctlTopic, Label: "topic", Kind: module.Select, Key: "[ ]", Description: "Which topic to show"}}
	return []module.WidgetSpec{
		w(idStats, "kafka", module.Stat, "Cluster id, brokers, topics, partitions, under-replicated partitions, groups and total lag", def),
		w(idBrokers, "brokers", module.Table, "Brokers: address, rack, controller, partitions led and held", []string{"dev", "prod"}),
		w(idTopics, "topics", module.Table, "Topics: partitions, replication, messages kept, messages in per second, under-replicated", def),
		parts,
		w(idProblems, "problems", module.Table, "Partitions without a leader or with fewer in-sync replicas than replicas", []string{"prod"}),
		w(idGroups, "consumer groups", module.Table, "Consumer groups: state, members, topics and total lag", def),
		w(idLag, "lag", module.Table, "The partitions with the biggest consumer lag", []string{"dev"}),
		w(idFlow, "kafka traffic", module.Flow, "Kafka's part of the traffic map: messages produced per second, consumer lag", nil),
		w(idIn, "messages in/s", module.Sparkline, "Messages produced per second (all topics)", def),
		w(idOut, "consumed/s", module.Sparkline, "Offsets committed per second by all groups (an estimate of the consume rate)", nil),
		w(idLagTotal, "total lag", module.Sparkline, "Messages waiting for consumer groups, over time", def),
	}
}

var confFiles = []string{
	"/etc/kafka/server.properties", "/opt/kafka/config/server.properties", "/usr/local/kafka/config/server.properties",
	"/opt/kafka/config/kraft/server.properties", "/etc/kafka/kraft/server.properties", "/etc/redpanda/redpanda.yaml",
}

// Detect implements module.Module.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	procs := env.Processes()
	var file string
	for _, p := range confFiles {
		if _, err := env.Stat(p); err == nil {
			file = p
			break
		}
	}
	redpanda := slices.Contains(procs, "redpanda")
	running := redpanda || (file != "" && slices.Contains(procs, "java"))
	if file == "" && !redpanda {
		return module.Detection{}
	}
	d := module.Detection{Found: true, Confidence: 0.7, Details: map[string]string{}}
	if running {
		d.Confidence = 1
	}
	broker := defaultBroker
	var hints []string
	if file != "" {
		d.Details["config"] = file
		if b, err := env.ReadFile(file); err == nil && strings.HasSuffix(file, ".properties") {
			addr, scheme := listenerFromProperties(string(b))
			if addr != "" {
				broker = addr
			}
			switch {
			case strings.HasPrefix(scheme, "SASL"):
				hints = append(hints, "the listener uses SASL ("+scheme+"), set modules.kafka.sasl_mechanism, sasl_username and sasl_password (PLAIN, SCRAM-SHA-256 and SCRAM-SHA-512 work)")
			case scheme == "SSL":
				d.Details["tls"] = "true"
			}
		}
	}
	d.Details["brokers"] = broker
	d.Hint = strings.Join(hints, "; ")
	if d.Hint != "" {
		d.Details["hint"] = d.Hint
	}
	return d
}

// listenerFromProperties picks the first non-controller listener (advertised
// ones win) and returns host:port and its scheme.
func listenerFromProperties(text string) (addr, scheme string) {
	vals := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			vals[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	for _, key := range []string{"advertised.listeners", "listeners"} {
		for _, l := range strings.Split(vals[key], ",") {
			name, rest, ok := strings.Cut(strings.TrimSpace(l), "://")
			if !ok || strings.EqualFold(name, "CONTROLLER") {
				continue
			}
			host, port, err := net.SplitHostPort(rest)
			if err != nil {
				continue
			}
			if host == "" || host == "0.0.0.0" {
				host = "127.0.0.1"
			}
			return net.JoinHostPort(host, port), strings.ToUpper(name)
		}
	}
	return "", ""
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("kafka: already started")
	}
	cfg := rt.Config
	brokers := bootstrapFrom(cfg)
	sasl, err := saslFrom(cfg)
	if err != nil {
		return err
	}
	p := &poller{m: m, rt: rt, boot: brokers, sasl: sasl, tls: cfg.Bool("tls", cfg.String("tls", "") == "true"), insecure: cfg.Bool("insecure_skip_verify", false),
		topics: cfg.Strings("topics"), internal: cfg.Bool("show_internal", false), limit: cfg.Int("limit", defaultLimit),
		groupLimit: cfg.Int("group_limit", defaultGroups), show: map[string]bool{}, conns: map[string]*conn{},
		prevEnd: map[tp]int64{}, prevCommit: map[tp]int64{}}
	if p.limit < 1 {
		p.limit = defaultLimit
	}
	for _, id := range rt.Widgets {
		p.show[id] = true
	}
	m.sel = ""
	ctx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	every := max(cfg.Duration("interval", defaultInterval), minInterval)
	m.wg.Add(1)
	go func() { defer m.wg.Done(); p.run(ctx, every) }()
	if hint := cfg.String("hint", ""); hint != "" {
		rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: hint})
	} else {
		rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "watching kafka"})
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
	if ev.Widget != idPartitions || ev.Control != ctlTopic {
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

// ---- poller ----

type poller struct {
	m          *Module
	rt         module.Runtime
	boot       []string
	tls        bool
	insecure   bool
	sasl       saslConfig
	topics     []string
	internal   bool
	limit      int
	groupLimit int
	show       map[string]bool

	conns   map[string]*conn
	failing bool

	prevAt     time.Time
	prevEnd    map[tp]int64
	prevCommit map[tp]int64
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
			for _, c := range p.conns {
				c.close()
			}
			return
		case <-t.C:
			p.tick(ctx)
		case <-p.m.kick:
			p.tick(ctx)
		}
	}
}

// connect returns a cached connection to addr, dialing (and version-checking) when needed.
func (p *poller) connect(ctx context.Context, addr string) (*conn, error) {
	if c := p.conns[addr]; c != nil {
		return c, nil
	}
	c, err := dial(ctx, addr, p.tls, p.insecure)
	if err != nil {
		return nil, err
	}
	if err := c.checkVersions(ctx); err != nil {
		c.close()
		return nil, err
	}
	if err := c.authenticate(ctx, p.sasl); err != nil {
		c.close()
		return nil, err
	}
	p.conns[addr] = c
	return c, nil
}

// drop closes a connection after an error so the next tick reconnects.
func (p *poller) drop(addr string) {
	if c := p.conns[addr]; c != nil {
		c.close()
		delete(p.conns, addr)
	}
}

// bootstrap connects to the first reachable bootstrap broker.
func (p *poller) bootstrap(ctx context.Context) (*conn, string, error) {
	var last error
	for _, a := range p.boot {
		c, err := p.connect(ctx, a)
		if err == nil {
			return c, a, nil
		}
		last = err
	}
	return nil, "", last
}

// brokerConn connects to a broker from the metadata. Advertised addresses are
// often not reachable from where stacktop runs; a single-broker cluster then
// falls back to the bootstrap address.
func (p *poller) brokerConn(ctx context.Context, b broker, single bool, bootAddr string) (*conn, string, error) {
	c, err := p.connect(ctx, b.addr())
	if err == nil {
		return c, b.addr(), nil
	}
	if single && bootAddr != b.addr() {
		if c2, err2 := p.connect(ctx, bootAddr); err2 == nil {
			return c2, bootAddr, nil
		}
	}
	return nil, "", err
}

func (p *poller) wantTopic(name string) bool {
	if len(p.topics) == 0 {
		return true
	}
	for _, pat := range p.topics {
		if strings.HasSuffix(pat, "*") && strings.HasPrefix(name, strings.TrimSuffix(pat, "*")) || pat == name {
			return true
		}
	}
	return false
}

func (p *poller) tick(ctx context.Context) {
	now := p.rt.Services.Clock().Now()
	boot, bootAddr, err := p.bootstrap(ctx)
	if err != nil {
		p.fail(err)
		return
	}
	md, err := boot.metadata(ctx)
	if err != nil {
		p.drop(bootAddr)
		p.fail(err)
		return
	}
	if p.failing {
		p.failing = false
		p.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
	}
	var topics []topic
	for _, t := range md.Topics {
		if (t.Internal && !p.internal) || !p.wantTopic(t.Name) {
			continue
		}
		topics = append(topics, t)
	}
	sort.Slice(topics, func(i, j int) bool { return topics[i].Name < topics[j].Name })
	single := len(md.Brokers) == 1

	leaders := map[int32][]tp{}
	for _, t := range topics {
		for _, pt := range t.Partitions {
			k := tp{t.Name, pt.ID}
			if pt.Leader >= 0 {
				leaders[pt.Leader] = append(leaders[pt.Leader], k)
			}
		}
	}
	byID := map[int32]broker{}
	for _, b := range md.Brokers {
		byID[b.ID] = b
	}

	var ends, starts map[tp]int64
	if p.want(idTopics, idPartitions, idIn, idStats, idGroups, idLag, idLagTotal, idOut, idFlow) {
		ends, starts = map[tp]int64{}, map[tp]int64{}
		for id, ps := range leaders {
			b, ok := byID[id]
			if !ok {
				continue
			}
			c, addr, err := p.brokerConn(ctx, b, single, bootAddr)
			if err != nil {
				continue
			}
			e, err := c.listOffsets(ctx, ps, -1)
			if err != nil {
				p.drop(addr)
				continue
			}
			for k, v := range e {
				ends[k] = v
			}
			if p.want(idTopics, idPartitions) {
				if s, err := c.listOffsets(ctx, ps, -2); err == nil {
					for k, v := range s {
						starts[k] = v
					}
				}
			}
		}
	}

	dt := now.Sub(p.prevAt).Seconds()
	inRate := map[string]float64{}
	var inTotal float64
	haveRate := !p.prevAt.IsZero() && dt > 0
	if haveRate {
		for k, e := range ends {
			if pe, ok := p.prevEnd[k]; ok && e >= pe {
				r := float64(e-pe) / dt
				inRate[k.Topic] += r
				inTotal += r
			}
		}
	}

	var groups []groupRow
	var lagRows []lagRow
	var totalLag int64
	var committedNow map[tp]int64
	if p.want(idStats, idGroups, idLag, idLagTotal, idOut, idFlow) {
		groups, lagRows, committedNow = p.collectGroups(ctx, md, single, bootAddr, ends)
		for _, g := range groups {
			totalLag += g.Lag
		}
	}
	var outTotal float64
	if haveRate && committedNow != nil {
		for k, c := range committedNow {
			if pc, ok := p.prevCommit[k]; ok && c >= pc {
				outTotal += float64(c-pc) / dt
			}
		}
	}

	p.prevAt, p.prevEnd = now, ends
	if committedNow != nil {
		p.prevCommit = committedNow
	}

	if haveRate {
		p.emit(idIn, module.SparklineData{Label: fmt.Sprintf("%.1f msg/s", inTotal), Point: inTotal, Unit: "msg/s"})
		if committedNow != nil {
			p.emit(idOut, module.SparklineData{Label: fmt.Sprintf("%.1f msg/s", outTotal), Point: outTotal, Unit: "msg/s"})
		}
	}
	if committedNow != nil {
		p.emit(idLagTotal, module.SparklineData{Label: fmt.Sprintf("%d messages", totalLag), Point: float64(totalLag), Unit: "msgs"})
	}
	if haveRate {
		n := module.FlowNode{ID: "kafka", Rate: inTotal, Unit: "msg/s", Note: fmt.Sprintf("%d brokers, %d topics", len(md.Brokers), len(topics))}
		if committedNow != nil {
			n.Note += fmt.Sprintf(", lag %d", totalLag)
		}
		p.emit(idFlow, module.FlowData{Nodes: []module.FlowNode{n}})
	}
	p.emit(idStats, statsData(md, topics, groups, totalLag))
	p.emit(idBrokers, brokersTable(md, topics))
	p.emit(idTopics, topicsTable(topics, starts, ends, inRate, p.limit))
	p.emit(idProblems, problemsTable(topics))
	p.emit(idGroups, groupsTable(groups, p.limit))
	p.emit(idLag, lagTable(lagRows, p.limit))
	p.partitionDetail(topics, starts, ends)
}

func (p *poller) fail(err error) {
	if !p.failing {
		p.failing = true
		p.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(p.boot, p.tls, p.sasl, err)})
	}
}

// ---- consumer groups ----

type groupRow struct {
	ID      string
	State   string
	Members int
	Topics  map[string]bool
	Lag     int64
}

type lagRow struct {
	Group, Topic   string
	Part           int32
	Committed, End int64
	Lag            int64
}

func (p *poller) collectGroups(ctx context.Context, md metadata, single bool, bootAddr string, ends map[tp]int64) ([]groupRow, []lagRow, map[tp]int64) {
	seen := map[string]bool{}
	var ids []string
	for _, b := range md.Brokers { // every broker lists the groups it coordinates
		c, addr, err := p.brokerConn(ctx, b, single, bootAddr)
		if err != nil {
			continue
		}
		gs, err := c.listGroups(ctx)
		if err != nil {
			p.drop(addr)
			continue
		}
		for _, g := range gs {
			if !seen[g] {
				seen[g] = true
				ids = append(ids, g)
			}
		}
	}
	sort.Strings(ids)
	if len(ids) > p.groupLimit {
		ids = ids[:p.groupLimit]
	}
	byCoord := map[int32][]string{}
	coordOf := map[string]broker{}
	boot, _, err := p.bootstrap(ctx)
	if err != nil {
		return nil, nil, nil
	}
	for _, g := range ids {
		b, err := boot.findCoordinator(ctx, g)
		if err != nil {
			continue
		}
		coordOf[g] = b
		byCoord[b.ID] = append(byCoord[b.ID], g)
	}
	rows := map[string]*groupRow{}
	for _, g := range ids {
		rows[g] = &groupRow{ID: g, Topics: map[string]bool{}}
	}
	var lags []lagRow
	committed := map[tp]int64{}
	for _, gs := range byCoord {
		b := coordOf[gs[0]]
		c, addr, err := p.brokerConn(ctx, b, single, bootAddr)
		if err != nil {
			continue
		}
		infos, err := c.describeGroups(ctx, gs)
		if err != nil {
			p.drop(addr)
			continue
		}
		for _, in := range infos {
			if r := rows[in.ID]; r != nil && in.Err == 0 {
				r.State, r.Members = in.State, len(in.Members)
			}
		}
		for _, g := range gs {
			offs, err := c.offsetFetch(ctx, g)
			if err != nil {
				continue
			}
			for k, off := range offs {
				if !p.wantTopic(k.Topic) {
					continue
				}
				r := rows[g]
				r.Topics[k.Topic] = true
				committed[k] += off
				if end, ok := ends[k]; ok {
					lag := max(end-off, 0)
					r.Lag += lag
					lags = append(lags, lagRow{Group: g, Topic: k.Topic, Part: k.Part, Committed: off, End: end, Lag: lag})
				}
			}
		}
	}
	out := make([]groupRow, 0, len(ids))
	for _, g := range ids {
		out = append(out, *rows[g])
	}
	return out, lags, committed
}

// ---- widget data ----

func statsData(md metadata, topics []topic, groups []groupRow, totalLag int64) module.StatData {
	var items []module.KV
	add := func(k, v string) { items = append(items, module.KV{Key: k, Value: v}) }
	if md.ClusterID != "" {
		add("cluster", md.ClusterID)
	}
	add("brokers", strconv.Itoa(len(md.Brokers)))
	parts, urp, offline := 0, 0, 0
	for _, t := range topics {
		for _, pt := range t.Partitions {
			parts++
			switch {
			case pt.Leader < 0:
				offline++
			case len(pt.ISR) < len(pt.Replicas):
				urp++
			}
		}
	}
	add("topics", strconv.Itoa(len(topics)))
	add("partitions", strconv.Itoa(parts))
	u := module.KV{Key: "under-replicated", Value: strconv.Itoa(urp)}
	if urp > 0 {
		u.Severity = module.SevWarn
	}
	items = append(items, u)
	o := module.KV{Key: "offline", Value: strconv.Itoa(offline)}
	if offline > 0 {
		o.Severity = module.SevError
	}
	items = append(items, o)
	if groups != nil {
		add("groups", strconv.Itoa(len(groups)))
		lag := module.KV{Key: "total lag", Value: strconv.FormatInt(totalLag, 10)}
		if totalLag > 0 {
			lag.Severity = module.SevWarn
		}
		items = append(items, lag)
	}
	return module.StatData{Items: items}
}

func brokersTable(md metadata, topics []topic) module.TableData {
	led, held := map[int32]int{}, map[int32]int{}
	for _, t := range topics {
		for _, pt := range t.Partitions {
			if pt.Leader >= 0 {
				led[pt.Leader]++
			}
			for _, r := range pt.Replicas {
				held[r]++
			}
		}
	}
	t := module.TableData{Columns: []module.Column{{Title: "ID", Align: module.AlignRight}, {Title: "ADDRESS"}, {Title: "RACK"}, {Title: "ROLE"},
		{Title: "LEADS", Align: module.AlignRight}, {Title: "HOLDS", Align: module.AlignRight}}}
	bs := slices.Clone(md.Brokers)
	sort.Slice(bs, func(i, j int) bool { return bs[i].ID < bs[j].ID })
	for _, b := range bs {
		role := ""
		if b.ID == md.Controller {
			role = "controller"
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: strconv.Itoa(int(b.ID))}, {Text: b.addr()}, {Text: b.Rack}, {Text: role},
			{Text: strconv.Itoa(led[b.ID])}, {Text: strconv.Itoa(held[b.ID])}})
	}
	return t
}

func topicsTable(topics []topic, starts, ends map[tp]int64, inRate map[string]float64, limit int) module.TableData {
	type row struct {
		t    topic
		msgs int64
		urp  int
	}
	rows := make([]row, 0, len(topics))
	for _, t := range topics {
		r := row{t: t}
		for _, pt := range t.Partitions {
			k := tp{t.Name, pt.ID}
			if e, ok := ends[k]; ok {
				r.msgs += max(e-starts[k], 0)
			}
			if pt.Leader < 0 || len(pt.ISR) < len(pt.Replicas) {
				r.urp++
			}
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := inRate[rows[i].t.Name], inRate[rows[j].t.Name]
		if a != b {
			return a > b
		}
		return rows[i].msgs > rows[j].msgs
	})
	t := module.TableData{Columns: []module.Column{{Title: "TOPIC"}, {Title: "PARTS", Align: module.AlignRight}, {Title: "RF", Align: module.AlignRight},
		{Title: "MESSAGES", Align: module.AlignRight}, {Title: "IN/s", Align: module.AlignRight}, {Title: "URP", Align: module.AlignRight}}}
	for i, r := range rows {
		if i >= limit {
			break
		}
		rf := 0
		if len(r.t.Partitions) > 0 {
			rf = len(r.t.Partitions[0].Replicas)
		}
		urpSev := module.SevNone
		if r.urp > 0 {
			urpSev = module.SevWarn
		}
		rate := ""
		if v := inRate[r.t.Name]; v > 0 {
			rate = strconv.FormatFloat(v, 'f', 1, 64)
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: r.t.Name}, {Text: strconv.Itoa(len(r.t.Partitions))}, {Text: strconv.Itoa(rf)},
			{Text: strconv.FormatInt(r.msgs, 10)}, {Text: rate}, {Text: strconv.Itoa(r.urp), Severity: urpSev}})
	}
	return t
}

func ints(v []int32) string {
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = strconv.Itoa(int(x))
	}
	return strings.Join(s, ",")
}

func problemsTable(topics []topic) module.TableData {
	t := module.TableData{Columns: []module.Column{{Title: "TOPIC"}, {Title: "PART", Align: module.AlignRight}, {Title: "LEADER", Align: module.AlignRight},
		{Title: "REPLICAS"}, {Title: "IN SYNC"}, {Title: "WHY"}}}
	for _, tpc := range topics {
		for _, pt := range tpc.Partitions {
			why, sev := "", module.SevWarn
			switch {
			case pt.Leader < 0:
				why, sev = "no leader", module.SevError
			case len(pt.ISR) < len(pt.Replicas):
				why = "under-replicated"
			default:
				continue
			}
			leader := strconv.Itoa(int(pt.Leader))
			if pt.Leader < 0 {
				leader = "-"
			}
			t.Rows = append(t.Rows, []module.Cell{{Text: tpc.Name}, {Text: strconv.Itoa(int(pt.ID))}, {Text: leader},
				{Text: ints(pt.Replicas)}, {Text: ints(pt.ISR)}, {Text: why, Severity: sev}})
		}
	}
	return t
}

func groupsTable(groups []groupRow, limit int) module.TableData {
	gs := slices.Clone(groups)
	sort.SliceStable(gs, func(i, j int) bool { return gs[i].Lag > gs[j].Lag })
	t := module.TableData{Columns: []module.Column{{Title: "GROUP"}, {Title: "STATE"}, {Title: "MEMBERS", Align: module.AlignRight},
		{Title: "TOPICS"}, {Title: "LAG", Align: module.AlignRight}}}
	for i, g := range gs {
		if i >= limit {
			break
		}
		var tn []string
		for k := range g.Topics {
			tn = append(tn, k)
		}
		sort.Strings(tn)
		stateSev, lagSev := module.SevNone, module.SevNone
		switch g.State {
		case "Stable":
			stateSev = module.SevOK
		case "PreparingRebalance", "CompletingRebalance":
			stateSev = module.SevWarn
		case "Dead":
			stateSev = module.SevError
		}
		if g.Lag > 0 {
			lagSev = module.SevWarn
			if g.State == "Empty" || g.State == "Dead" {
				lagSev = module.SevError // lag piles up and nobody is consuming
			}
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: g.ID}, {Text: g.State, Severity: stateSev}, {Text: strconv.Itoa(g.Members)},
			{Text: strings.Join(tn, ", ")}, {Text: strconv.FormatInt(g.Lag, 10), Severity: lagSev}})
	}
	return t
}

func lagTable(rows []lagRow, limit int) module.TableData {
	rs := slices.Clone(rows)
	sort.Slice(rs, func(i, j int) bool {
		if rs[i].Lag != rs[j].Lag {
			return rs[i].Lag > rs[j].Lag
		}
		if rs[i].Group != rs[j].Group {
			return rs[i].Group < rs[j].Group
		}
		return rs[i].Part < rs[j].Part
	})
	t := module.TableData{Columns: []module.Column{{Title: "GROUP"}, {Title: "TOPIC"}, {Title: "PART", Align: module.AlignRight},
		{Title: "COMMITTED", Align: module.AlignRight}, {Title: "END", Align: module.AlignRight}, {Title: "LAG", Align: module.AlignRight}}}
	for i, r := range rs {
		if i >= limit {
			break
		}
		sev := module.SevNone
		if r.Lag > 0 {
			sev = module.SevWarn
		}
		t.Rows = append(t.Rows, []module.Cell{{Text: r.Group}, {Text: r.Topic}, {Text: strconv.Itoa(int(r.Part))},
			{Text: strconv.FormatInt(r.Committed, 10)}, {Text: strconv.FormatInt(r.End, 10)}, {Text: strconv.FormatInt(r.Lag, 10), Severity: sev}})
	}
	return t
}

// partitionDetail publishes the topic picker and the partitions of the chosen topic.
func (p *poller) partitionDetail(topics []topic, starts, ends map[tp]int64) {
	if !p.show[idPartitions] || len(topics) == 0 {
		return
	}
	opts := make([]string, len(topics))
	for i, t := range topics {
		opts[i] = t.Name
	}
	p.m.mu.Lock()
	sel := p.m.sel
	p.m.mu.Unlock()
	if !slices.Contains(opts, sel) {
		sel = opts[0]
	}
	p.rt.Emit.Control(idPartitions, ctlTopic, module.ControlState{Options: opts, Value: sel})
	for _, t := range topics {
		if t.Name != sel {
			continue
		}
		tb := module.TableData{Columns: []module.Column{{Title: "PART", Align: module.AlignRight}, {Title: "LEADER", Align: module.AlignRight},
			{Title: "REPLICAS"}, {Title: "IN SYNC"}, {Title: "START", Align: module.AlignRight}, {Title: "END", Align: module.AlignRight}, {Title: "MESSAGES", Align: module.AlignRight}}}
		for _, pt := range t.Partitions {
			k := tp{t.Name, pt.ID}
			sev := module.SevNone
			leader := strconv.Itoa(int(pt.Leader))
			switch {
			case pt.Leader < 0:
				sev, leader = module.SevError, "-"
			case len(pt.ISR) < len(pt.Replicas):
				sev = module.SevWarn
			}
			tb.Rows = append(tb.Rows, []module.Cell{{Text: strconv.Itoa(int(pt.ID))}, {Text: leader, Severity: sev}, {Text: ints(pt.Replicas)},
				{Text: ints(pt.ISR), Severity: sev}, {Text: strconv.FormatInt(starts[k], 10)}, {Text: strconv.FormatInt(ends[k], 10)},
				{Text: strconv.FormatInt(max(ends[k]-starts[k], 0), 10)}})
		}
		p.emit(idPartitions, tb)
	}
}

// saslFrom reads the login from the config: sasl_mechanism, sasl_username and
// sasl_password (or sasl_password_file).
func saslFrom(cfg module.Config) (saslConfig, error) {
	mech, err := normalizeMechanism(cfg.String("sasl_mechanism", ""))
	if err != nil {
		return saslConfig{}, err
	}
	s := saslConfig{Mechanism: mech, User: cfg.String("sasl_username", ""), Password: cfg.String("sasl_password", "")}
	if f := cfg.String("sasl_password_file", ""); f != "" && s.Password == "" {
		if b, err := os.ReadFile(f); err == nil {
			s.Password = strings.TrimSpace(string(b))
		}
	}
	if mech != "" && s.User == "" {
		return s, errors.New("sasl_mechanism is set but sasl_username is not")
	}
	return s, nil
}

// bootstrapFrom is the list of bootstrap brokers from the config.
func bootstrapFrom(cfg module.Config) []string {
	brokers := cfg.Strings("brokers")
	if len(brokers) == 0 {
		if s := cfg.String("brokers", ""); s != "" && s != "auto" {
			brokers = strings.Split(s, ",")
		}
	}
	if len(brokers) == 0 {
		brokers = []string{defaultBroker}
	}
	return brokers
}
