// Package redis watches a Redis (or Valkey) server: operations, memory, clients,
// hit rate, the slow log, the busiest commands and what the keyspace holds. It
// only sends read-only commands (INFO, SLOWLOG GET, CLIENT LIST).
package redis

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	idStats       = "redis.stats"
	idOps         = "redis.ops"
	idFlow        = "redis.flow"
	idMemory      = "redis.memory"
	idClients     = "redis.clients"
	idHitRate     = "redis.hitrate"
	idNetwork     = "redis.network"
	idCPU         = "redis.cpu"
	idKeys        = "redis.keys"
	idCommands    = "redis.commands"
	idSlow        = "redis.slowlog"
	idClientList  = "redis.clientlist"
	idMemoryInfo  = "redis.memory.info"
	idPersistence = "redis.persistence"
	idReplication = "redis.replication"
	idErrors      = "redis.errors"
	idChannels    = "redis.channels"
	idPublish     = "redis.publish"
	idMessages    = "redis.messages"
	idStreams     = "redis.streams"
	idConsumers   = "redis.consumers"
	ctlChannel    = "channel"
	allChannels   = "all"

	defaultInterval = 2 * time.Second
	minInterval     = 500 * time.Millisecond
	ioTimeout       = 3 * time.Second
	defaultAddr     = "127.0.0.1:6379"
)

var processNames = []string{"redis-server", "valkey-server", "redis-stack-server", "keydb-server"}

var socketCandidates = []string{"/var/run/redis/redis-server.sock", "/run/redis/redis-server.sock", "/run/redis/redis.sock", "/var/run/redis/redis.sock", "/tmp/redis.sock"}

// Module implements module.Module.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	rt     module.Runtime

	// the channel picker of redis.messages
	sel      string              // "all", or the one channel shown
	seen     map[string]struct{} // channels a message was seen on
	ctlDirty bool
	ctlAt    time.Time
}

// New returns the redis module.
func New() *Module { return &Module{sel: allChannels, seen: map[string]struct{}{}} }

// Name implements module.Module.
func (*Module) Name() string { return "redis" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"prod", "dev"}
	return []module.WidgetSpec{
		{ID: idStats, Title: "redis", Type: module.Stat, Description: "Version, role, uptime, clients, operations/s, hit rate, memory, keys, evictions", DefaultIn: def},
		{ID: idFlow, Title: "redis traffic map", Type: module.Flow, Description: "Redis's part of the traffic map: commands per second, hits and misses"},
		{ID: idOps, Title: "operations/s", Type: module.Sparkline, Description: "Commands processed per second over time", DefaultIn: def},
		{ID: idMemory, Title: "redis memory", Type: module.Sparkline, Description: "Memory used by the dataset and overhead over time (against maxmemory when set)", DefaultIn: def},
		{ID: idClients, Title: "connected clients", Type: module.Sparkline, Description: "Client connections over time"},
		{ID: idHitRate, Title: "hit rate", Type: module.Sparkline, Description: "Share of key lookups that found the key, over time"},
		{ID: idNetwork, Title: "redis traffic", Type: module.Sparkline, Description: "Bytes received plus sent per second"},
		{ID: idCPU, Title: "redis cpu", Type: module.Sparkline, Description: "CPU used by the server (100% = one core)"},
		{ID: idKeys, Title: "keyspace", Type: module.Table, Description: "Databases that hold keys: keys, keys with an expiry, average time to live", DefaultIn: def},
		{ID: idCommands, Title: "busiest commands", Type: module.Table, Description: "Commands by total time since the server started: calls, time per call, failures"},
		{ID: idSlow, Title: "slow log", Type: module.LogStream, Description: "Commands that exceeded slowlog-log-slower-than, newest last", DefaultIn: def},
		{ID: idClientList, Title: "clients", Type: module.Table, Description: "Connected clients: address, name, age, idle time, last command"},
		{ID: idMemoryInfo, Title: "memory details", Type: module.Stat, Description: "Used, resident and peak memory, fragmentation, maxmemory and eviction policy"},
		{ID: idPersistence, Title: "persistence", Type: module.Stat, Description: "Last save, changes since, background save status, append-only file"},
		{ID: idReplication, Title: "replication", Type: module.Stat, Description: "Role, replicas and their lag, or the link to the primary"},
		{ID: idChannels, Title: "pub/sub channels", Type: module.Table, Description: "Active channels and how many clients subscribe to each"},
		{ID: idPublish, Title: "published/s", Type: module.Sparkline, Description: "PUBLISH calls per second over time"},
		{ID: idMessages, Title: "pub/sub messages", Type: module.LogStream, Description: "Live messages on the patterns you choose with modules.redis.pubsub_patterns (\"*\" shows all); zoom to pick one channel",
			Controls: []module.ControlSpec{{ID: ctlChannel, Label: "channel", Kind: module.Select, Key: "[ ]", Description: "Show only this channel"}}},
		{ID: idStreams, Title: "streams", Type: module.Table, Description: "Streams: length, consumer groups, first and last entry"},
		{ID: idConsumers, Title: "consumer groups", Type: module.Table, Description: "Stream consumer groups: consumers, pending entries, lag, last delivered id"},
		{ID: idErrors, Title: "error replies", Type: module.Table, Description: "Error replies sent to clients by kind (since start)"},
	}
}

// Detect implements module.Module: a server process, or its default socket. A
// server in a container is not seen here; set `addr` in the config.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	d := module.Detection{Details: map[string]string{}}
	for _, p := range env.Processes() {
		for _, n := range processNames {
			if p == n {
				d.Found, d.Confidence = true, 1
			}
		}
	}
	for _, s := range socketCandidates {
		if fi, err := env.Stat(s); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			d.Found, d.Confidence = true, 1
			d.Details["socket"] = s
			break
		}
	}
	if !d.Found {
		return module.Detection{}
	}
	return d
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("redis: already started")
	}
	ctx, m.cancel = context.WithCancel(ctx)
	m.rt = rt
	if slices.Contains(rt.Widgets, idMessages) {
		m.startMessages(ctx, m.settings())
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.run(ctx)
	}()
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

// settings are the connection and display options read from the config.
type settings struct {
	addr, user, pass string
	tls              bool
	every            time.Duration
	slowKeep         int
	clientsKeep      int
	commandsKeep     int
	redact           bool
}

func (m *Module) settings() settings { return settingsFrom(m.rt.Config) }

func settingsFrom(c module.Config) settings {
	s := settings{
		addr:         c.String("addr", ""),
		user:         c.String("username", ""),
		pass:         c.String("password", ""),
		tls:          c.Bool("tls", false),
		every:        max(c.Duration("interval", defaultInterval), minInterval),
		slowKeep:     c.Int("slowlog_entries", 25),
		clientsKeep:  c.Int("clients_limit", 30),
		commandsKeep: c.Int("commands_limit", 15),
		redact:       c.Bool("redact_values", true),
	}
	if f := c.String("password_file", ""); f != "" && s.pass == "" {
		if b, err := os.ReadFile(f); err == nil {
			s.pass = strings.TrimSpace(string(b))
		}
	}
	if s.pass == "" {
		s.pass = os.Getenv("REDISCLI_AUTH") // what redis-cli reads, so one setting serves both
	}
	if s.addr == "" {
		s.addr = c.Sub("detected").String("socket", defaultAddr)
	}
	return s
}

func (m *Module) run(ctx context.Context) {
	s := m.settings()
	p := &poller{m: m, s: s}
	failing := false
	t := time.NewTicker(s.every)
	defer t.Stop()
	for {
		err := p.poll(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			failing = true
			p.drop()
			m.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(s.addr, err)})
		case err == nil && failing:
			failing = false
			m.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
		}
		select {
		case <-ctx.Done():
			p.drop()
			return
		case <-t.C:
		}
	}
}

// describe turns a failure into a message with a hint (SPEC §11).
func describe(addr string, err error) string {
	var se serverError
	var ne net.Error
	switch {
	case errors.As(err, &se) && (strings.HasPrefix(string(se), "NOAUTH") || strings.HasPrefix(string(se), "WRONGPASS")):
		return addr + ": " + string(se) + ". Set modules.redis.password (or password_file, or REDISCLI_AUTH)"
	case errors.As(err, &se):
		return addr + ": " + string(se)
	case errors.Is(err, fs.ErrPermission):
		return addr + ": permission denied on the socket"
	case errors.Is(err, fs.ErrNotExist):
		return addr + ": not found, is Redis running?"
	case errors.As(err, &ne):
		return addr + ": " + ne.Error() + ". Set modules.redis.addr if it listens elsewhere (a container publishes a port)"
	}
	return fmt.Sprintf("redis %s: %v", addr, err)
}

type sample struct {
	at                                time.Time
	cmds, hits, misses, netIn, netOut float64
	cpu                               float64
}

type poller struct {
	m *Module
	s settings
	c *conn

	prev     *sample
	slowSeen int64
	slowInit bool

	noScanType  bool // the server has no SCAN ... TYPE (Redis before 6)
	streamNames []string
	streamsAt   time.Time
	prevPublish *float64
}

func (p *poller) drop() {
	if p.c != nil {
		p.c.Close()
		p.c = nil
	}
}

func (p *poller) connect(ctx context.Context) error {
	if p.c != nil {
		return nil
	}
	c, err := dial(ctx, p.s.addr, p.s.tls, ioTimeout)
	if err != nil {
		return err
	}
	if err := c.Auth(p.s.user, p.s.pass); err != nil {
		c.Close()
		return err
	}
	_, _ = c.Do("CLIENT", "SETNAME", "stacktop") // so it shows as itself in the client list; ignored when not allowed
	p.c = c
	return nil
}

func (p *poller) want(id string) bool {
	for _, w := range p.m.rt.Widgets {
		if w == id {
			return true
		}
	}
	return false
}

func (p *poller) emit(id string, d module.WidgetData) {
	if p.want(id) {
		p.m.rt.Emit.Emit(id, d)
	}
}

func (p *poller) poll(ctx context.Context) error {
	if err := p.connect(ctx); err != nil {
		return err
	}
	raw, err := readInfo(p.c)
	if err != nil {
		return err
	}
	in := parseInfo(asString(raw))
	now := time.Now()
	p.emitInfo(in, now)
	if p.want(idSlow) {
		p.pollSlow()
	}
	if p.want(idClientList) {
		p.pollClients()
	}
	if p.want(idChannels) {
		p.pollChannels(in)
	}
	if p.want(idStreams) || p.want(idConsumers) {
		p.pollStreams()
	}
	return nil
}

func (p *poller) emitInfo(in info, now time.Time) {
	cur := &sample{at: now, cmds: in.num("total_commands_processed"), hits: in.num("keyspace_hits"), misses: in.num("keyspace_misses"),
		netIn: in.num("total_net_input_bytes"), netOut: in.num("total_net_output_bytes"),
		cpu: in.num("used_cpu_sys") + in.num("used_cpu_user")}
	var ops, hit, netRate, cpu, dt, hitsPS, missesPS float64
	var haveRates, haveHit bool
	if pv := p.prev; pv != nil {
		if dt = now.Sub(pv.at).Seconds(); dt > 0 && cur.cmds >= pv.cmds {
			haveRates = true
			ops = (cur.cmds - pv.cmds) / dt
			netRate = (cur.netIn - pv.netIn + cur.netOut - pv.netOut) / dt
			cpu = (cur.cpu - pv.cpu) / dt * 100
			hitsPS, missesPS = (cur.hits-pv.hits)/dt, (cur.misses-pv.misses)/dt
			if look := cur.hits - pv.hits + cur.misses - pv.misses; look > 0 {
				hit, haveHit = (cur.hits-pv.hits)/look*100, true
			}
		}
	}
	p.prev = cur

	used, maxmem := in.num("used_memory"), in.num("maxmemory")
	memLabel := module.FormatBytes(used)
	if maxmem > 0 {
		memLabel += " / " + module.FormatBytes(maxmem)
	}
	p.emit(idMemory, module.SparklineData{Label: memLabel, Point: used, Unit: "B"})
	p.emit(idClients, module.SparklineData{Label: fmt.Sprintf("%d clients", in.int("connected_clients")), Point: in.num("connected_clients")})
	if haveRates {
		p.emit(idOps, module.SparklineData{Label: fmtCount(ops) + " ops/s", Point: ops, Unit: "ops/s"})
		p.emit(idNetwork, module.SparklineData{Label: module.FormatBytes(netRate) + "/s", Point: netRate, Unit: "B/s"})
		p.emit(idCPU, module.SparklineData{Label: fmt.Sprintf("%.0f%%", cpu), Point: cpu, Unit: "%"})
	}
	if haveHit {
		p.emit(idHitRate, module.SparklineData{Label: fmt.Sprintf("%.0f%% hits", hit), Point: hit, Unit: "%"})
	}

	if haveRates {
		n := module.FlowNode{ID: "redis", Rate: ops, Unit: "ops/s", Note: fmt.Sprintf("%d clients", in.int("connected_clients"))}
		if haveHit {
			n.Note += fmt.Sprintf(", %.0f%% hits", hit)
			n.Outcomes = []module.FlowPart{{Label: "hit", Rate: hitsPS, Severity: module.SevOK}, {Label: "miss", Rate: missesPS}}
		}
		p.emit(idFlow, module.FlowData{Nodes: []module.FlowNode{n}})
	}

	pub := publishCalls(in)
	if haveRates && p.prevPublish != nil && pub >= *p.prevPublish {
		r := (pub - *p.prevPublish) / dt
		p.emit(idPublish, module.SparklineData{Label: fmtCount(r) + " msg/s", Point: r, Unit: "msg/s"})
	}
	p.prevPublish = &pub
	p.emit(idStats, p.stats(in, ops, hit, haveRates, haveHit, used, maxmem))
	p.emit(idKeys, keyspaceTable(in))
	p.emit(idCommands, commandsTable(in, p.s.commandsKeep))
	p.emit(idMemoryInfo, memoryStat(in))
	p.emit(idPersistence, persistenceStat(in, now))
	p.emit(idReplication, replicationStat(in))
	p.emit(idErrors, errorsTable(in))
}

func sevIf(cond bool, s module.Severity) module.Severity {
	if cond {
		return s
	}
	return module.SevNone
}

func (p *poller) stats(in info, ops, hit float64, haveRates, haveHit bool, used, maxmem float64) module.StatData {
	mode := in.str("redis_mode")
	if mode == "" {
		mode = "standalone"
	}
	name := "redis"
	if v := in.str("valkey_version"); v != "" {
		name = "valkey " + v
	} else if v := in.str("redis_version"); v != "" {
		name = "redis " + v
	}
	ops0, hit0 := "…", "…"
	if haveRates {
		ops0 = fmtCount(ops)
	}
	if haveHit {
		hit0 = fmt.Sprintf("%.0f%%", hit)
	} else if l := in.num("keyspace_hits") + in.num("keyspace_misses"); l > 0 {
		hit0 = fmt.Sprintf("%.0f%% (since start)", in.num("keyspace_hits")/l*100)
	}
	mem := module.FormatBytes(used)
	memSev := module.SevNone
	if maxmem > 0 {
		mem += " / " + module.FormatBytes(maxmem)
		memSev = sevIf(used/maxmem >= 0.9, module.SevWarn)
	}
	blocked := in.int("blocked_clients")
	items := []module.KV{
		{Key: "server", Value: fmt.Sprintf("%s (%s)", name, mode)},
		{Key: "role", Value: in.str("role")},
		{Key: "uptime", Value: fmtDur(time.Duration(in.int("uptime_in_seconds")) * time.Second)},
		{Key: "clients", Value: fmt.Sprintf("%d (%d blocked)", in.int("connected_clients"), blocked), Severity: sevIf(blocked > 0, module.SevWarn)},
		{Key: "ops/s", Value: ops0},
		{Key: "hit rate", Value: hit0},
		{Key: "memory", Value: mem, Severity: memSev},
		{Key: "keys", Value: fmtCount(float64(in.totalKeys()))},
		{Key: "pub/sub", Value: fmt.Sprintf("%d channels, %d patterns", in.int("pubsub_channels"), in.int("pubsub_patterns"))},
		{Key: "evicted", Value: fmtCount(in.num("evicted_keys")), Severity: sevIf(in.num("evicted_keys") > 0, module.SevWarn)},
		{Key: "expired", Value: fmtCount(in.num("expired_keys"))},
		{Key: "rejected", Value: fmtCount(in.num("rejected_connections")), Severity: sevIf(in.num("rejected_connections") > 0, module.SevError)},
	}
	return module.StatData{Items: items}
}

func keyspaceTable(in info) module.TableData {
	td := module.TableData{Columns: []module.Column{{Title: "DB"}, {Title: "KEYS", Align: module.AlignRight},
		{Title: "EXPIRES", Align: module.AlignRight}, {Title: "AVG TTL", Align: module.AlignRight}}}
	for _, d := range in.keyspace() {
		ttl := "-"
		if d.avgTTL > 0 {
			ttl = fmtDur(d.avgTTL)
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: d.name}, {Text: fmtCount(float64(d.keys))}, {Text: fmtCount(float64(d.expires))}, {Text: ttl}})
	}
	if len(td.Rows) == 0 {
		td.Rows = [][]module.Cell{{{Text: "no keys"}, {Text: "0"}, {Text: ""}, {Text: ""}}}
	}
	return td
}

func commandsTable(in info, limit int) module.TableData {
	td := module.TableData{Columns: []module.Column{{Title: "COMMAND"}, {Title: "CALLS", Align: module.AlignRight},
		{Title: "PER CALL", Align: module.AlignRight}, {Title: "TOTAL", Align: module.AlignRight}, {Title: "SHARE", Align: module.AlignRight}, {Title: "FAILED", Align: module.AlignRight}}}
	cs := in.commandStats()
	if len(cs) == 0 {
		td.Rows = [][]module.Cell{{{Text: "no command statistics (INFO commandstats is empty)"}, {}, {}, {}, {}, {}}}
		return td
	}
	var total float64
	for _, c := range cs {
		total += c.usec
	}
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].usec != cs[j].usec {
			return cs[i].usec > cs[j].usec
		}
		return cs[i].name < cs[j].name
	})
	if limit > 0 && len(cs) > limit {
		cs = cs[:limit]
	}
	for _, c := range cs {
		per, share := 0.0, 0.0
		if c.calls > 0 {
			per = c.usec / c.calls
		}
		if total > 0 {
			share = c.usec / total * 100
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: strings.ToUpper(c.name)}, {Text: fmtCount(c.calls)}, {Text: fmtMicros(per)},
			{Text: fmtMicros(c.usec)}, {Text: fmt.Sprintf("%.1f%%", share)},
			{Text: fmtCount(c.failed), Severity: sevIf(c.failed > 0, module.SevWarn)}})
	}
	return td
}

func memoryStat(in info) module.StatData {
	frag := in.num("mem_fragmentation_ratio")
	limit := in.num("maxmemory")
	maxText := "no limit"
	if limit > 0 {
		maxText = module.FormatBytes(limit)
	}
	policy := in.str("maxmemory_policy")
	return module.StatData{Items: []module.KV{
		{Key: "used", Value: module.FormatBytes(in.num("used_memory"))},
		{Key: "resident (rss)", Value: module.FormatBytes(in.num("used_memory_rss"))},
		{Key: "peak", Value: module.FormatBytes(in.num("used_memory_peak"))},
		{Key: "dataset", Value: module.FormatBytes(in.num("used_memory_dataset"))},
		{Key: "fragmentation", Value: fmt.Sprintf("%.2f", frag), Severity: sevIf(frag > 1.5 || (frag > 0 && frag < 1), module.SevWarn)},
		{Key: "maxmemory", Value: maxText},
		{Key: "policy", Value: policy},
		{Key: "lazyfree pending", Value: fmt.Sprint(in.int("lazyfree_pending_objects"))},
	}}
}

func persistenceStat(in info, now time.Time) module.StatData {
	var last string
	if t := in.int("rdb_last_save_time"); t > 0 {
		last = fmtDur(now.Sub(time.Unix(t, 0))) + " ago"
	}
	status := in.str("rdb_last_bgsave_status")
	items := []module.KV{
		{Key: "last save", Value: last},
		{Key: "changes since", Value: fmtCount(in.num("rdb_changes_since_last_save"))},
		{Key: "background save", Value: status, Severity: sevIf(status != "" && status != "ok", module.SevError)},
		{Key: "saving now", Value: yesNo(in.int("rdb_bgsave_in_progress") == 1)},
		{Key: "append-only file", Value: yesNo(in.int("aof_enabled") == 1)},
	}
	if in.int("aof_enabled") == 1 {
		w := in.str("aof_last_write_status")
		items = append(items, module.KV{Key: "aof write", Value: w, Severity: sevIf(w != "" && w != "ok", module.SevError)})
	}
	if in.int("loading") == 1 {
		items = append(items, module.KV{Key: "loading", Value: fmt.Sprintf("%.0f%%", in.num("loading_loaded_perc")), Severity: module.SevWarn})
	}
	return module.StatData{Items: items}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func replicationStat(in info) module.StatData {
	role := in.str("role")
	items := []module.KV{{Key: "role", Value: role}}
	if role == "slave" || role == "replica" {
		link := in.str("master_link_status")
		items = append(items,
			module.KV{Key: "primary", Value: in.str("master_host") + ":" + in.str("master_port")},
			module.KV{Key: "link", Value: link, Severity: sevIf(link != "up", module.SevError)},
			module.KV{Key: "last io", Value: fmt.Sprintf("%ds ago", in.int("master_last_io_seconds_ago")), Severity: sevIf(in.int("master_last_io_seconds_ago") > 10, module.SevWarn)})
		return module.StatData{Items: items}
	}
	items = append(items, module.KV{Key: "replicas", Value: fmt.Sprint(in.int("connected_slaves"))})
	for _, r := range in.replicas() {
		items = append(items, module.KV{Key: "replica", Value: r, Severity: sevIf(!strings.Contains(r, "online"), module.SevWarn)})
	}
	return module.StatData{Items: items}
}

func errorsTable(in info) module.TableData {
	td := module.TableData{Columns: []module.Column{{Title: "ERROR"}, {Title: "COUNT", Align: module.AlignRight}}}
	for _, e := range in.errorStats() {
		td.Rows = append(td.Rows, []module.Cell{{Text: e.name}, {Text: fmtCount(e.count), Severity: module.SevWarn}})
	}
	if len(td.Rows) == 0 {
		if v := in.str("redis_version"); v != "" && v[0] < '6' {
			td.Rows = [][]module.Cell{{{Text: "this server (Redis " + v + ") does not count error replies: needs Redis 6.0 or newer", Severity: module.SevWarn}, {}}}
			return td
		}
		td.Rows = [][]module.Cell{{{Text: "no error replies"}, {Text: "0"}}}
	}
	return td
}

// readInfo asks for everything INFO has. Older servers do not know the
// "everything" section and answer with an empty string instead of an error
// (Redis 5), and a restricted ACL user may be refused it: fall back to "all",
// then to the plain INFO.
func readInfo(c *conn) (any, error) {
	var raw any
	for _, args := range [][]string{{"INFO", "everything"}, {"INFO", "all"}, {"INFO"}} {
		v, err := c.Do(args...)
		if err != nil {
			var se serverError
			if !errors.As(err, &se) {
				return nil, err
			}
			continue
		}
		if strings.Contains(asString(v), "redis_version") {
			return v, nil
		}
		raw = v
	}
	if raw == nil {
		return nil, serverError("INFO is not allowed for this user")
	}
	return raw, nil
}
