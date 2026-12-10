// Package mongodb watches a MongoDB server: operations running now, throughput,
// connections, cache, the profiler's slow operations, biggest collections and
// replica set health. It only reads, with commands that change nothing.
//
// Every widget copes with a server that does not provide its data (no
// privilege, profiler off, standalone): it says what is missing and how to fix
// it, and the other widgets keep working.
package mongodb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func init() { module.Register(New()) }

const (
	idStats       = "mongodb.stats"
	idFlow        = "mongodb.flow"
	idOps         = "mongodb.operations"
	idRate        = "mongodb.ops"
	idConns       = "mongodb.connections"
	idDatabases   = "mongodb.databases"
	idCollections = "mongodb.collections"
	idSlow        = "mongodb.slow"
	idRepl        = "mongodb.replication"

	defaultInterval = 2 * time.Second
	minInterval     = 500 * time.Millisecond
	slowEvery       = 15 * time.Second
	collEvery       = time.Minute
	queryTimeout    = 8 * time.Second
	minMajor        = 4
)

var socketCandidates = []string{"/tmp/mongodb-27017.sock", "/var/run/mongodb/mongodb-27017.sock", "/run/mongodb/mongodb-27017.sock"}

// Module implements module.Module.
type Module struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	rt     module.Runtime
	open   func(context.Context, conn) (db, error) // swapped in tests
}

// New returns the mongodb module.
func New() *Module { return &Module{open: openMongo} }

// Name implements module.Module.
func (*Module) Name() string { return "mongodb" }

// Widgets implements module.Module.
func (*Module) Widgets() []module.WidgetSpec {
	def := []string{"prod", "dev"}
	return []module.WidgetSpec{
		{ID: idStats, Title: "mongodb", Type: module.Stat, Description: "Version and role, uptime, operations/s, connections, memory, WiredTiger cache, network, asserts, cursors", DefaultIn: def,
			Detail: []string{idOps, idSlow, idDatabases, idCollections, idRepl}},
		{ID: idOps, Title: "running operations", Type: module.Table, Description: "Operations executing now, longest first: user, namespace, plan, the command's shape without its values", DefaultIn: def},
		{ID: idFlow, Title: "mongodb traffic", Type: module.Flow, Description: "MongoDB's part of the traffic map: operations per second by kind, connections"},
		{ID: idRate, Title: "operations/s", Type: module.Sparkline, Description: "Operations per second over time", DefaultIn: def},
		{ID: idConns, Title: "connections", Type: module.Sparkline, Description: "Open connections over time"},
		{ID: idSlow, Title: "slow operations", Type: module.Table, Description: "The profiler's latest operations (system.profile): time, plan, documents examined vs returned. Needs profiling on", DefaultIn: def},
		{ID: idDatabases, Title: "databases", Type: module.Table, Description: "Size on disk per database"},
		{ID: idCollections, Title: "biggest collections", Type: module.Table, Description: "Collections of one database by size: documents, data, storage, indexes (refreshed every minute)"},
		{ID: idRepl, Title: "replication", Type: module.Stat, Description: "Replica set members, their state and lag, the oplog window; says so for a standalone"},
	}
}

// Detect implements module.Module: a server process or its socket. A server in
// a container is not seen here; point `host` at it in the config instead.
func (*Module) Detect(_ context.Context, env module.DetectEnv) module.Detection {
	d := module.Detection{Details: map[string]string{}}
	for _, p := range env.Processes() {
		if p == "mongod" || p == "mongos" {
			d.Found, d.Confidence = true, 1
			break
		}
	}
	for _, s := range socketCandidates {
		if fi, err := env.Stat(s); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			d.Found, d.Confidence = true, 1
			d.Details["host"] = s
			break
		}
	}
	if !d.Found {
		return module.Detection{}
	}
	return d
}

// connection resolves how to log in: an explicit `uri`, else the pieces in the
// config; the default is this machine's port 27017 without credentials.
func connection(cfg module.Config) conn {
	if uri := cfg.String("uri", ""); uri != "" {
		return conn{URI: uri, Display: hide(uri), Direct: cfg.Bool("direct", false)}
	}
	pw := cfg.String("password", "")
	if f := cfg.String("password_file", ""); f != "" && pw == "" {
		if b, err := os.ReadFile(f); err == nil {
			pw = strings.TrimSpace(string(b))
		}
	}
	c := buildConn(cfg.String("host", ""), cfg.String("port", ""), cfg.String("user", ""), pw, cfg.String("auth_source", ""), cfg.Bool("tls", false))
	c.Direct = cfg.Bool("direct", true)
	return c
}

// Start implements module.Module.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("mongodb: already started")
	}
	m.rt = rt
	c := connection(rt.Config)
	ctx, m.cancel = context.WithCancel(ctx)
	every := max(rt.Config.Duration("interval", defaultInterval), minInterval)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.run(ctx, c, every)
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

func (m *Module) visible(id string) bool {
	for _, w := range m.rt.Widgets {
		if w == id {
			return true
		}
	}
	return false
}

type session struct {
	m        *Module
	d        db
	info     info
	have     bool
	prev     status
	prevAt   time.Time
	hasPrev  bool
	lastSlow time.Time
	lastColl time.Time
	dbs      []database
	target   string // the database whose collections and profile are shown
}

func (m *Module) run(ctx context.Context, c conn, every time.Duration) {
	s := &session{m: m}
	defer s.drop()
	failing := false
	poll := func() {
		err := s.poll(ctx, c)
		switch {
		case err != nil && ctx.Err() == nil:
			failing = true
			m.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: describe(c, err)})
			s.drop()
		case err == nil && failing:
			failing = false
			m.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
		}
	}
	poll()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			poll()
		}
	}
}

func (s *session) drop() {
	if s.d != nil {
		_ = s.d.Close()
		s.d = nil
	}
	s.have, s.hasPrev, s.lastSlow, s.lastColl = false, false, time.Time{}, time.Time{}
}

func (s *session) poll(ctx context.Context, c conn) error {
	qctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if s.d == nil {
		d, err := s.m.open(qctx, c)
		if err != nil {
			return err
		}
		s.d = d
	}
	if !s.have {
		i, err := s.d.Info(qctx)
		if err != nil {
			return err
		}
		if verMajor(i.Version) < minMajor {
			return fmt.Errorf("MongoDB %s is older than the %d.x that stacktop supports", i.Version, minMajor)
		}
		s.info, s.have = i, true
	}
	st, err := s.d.Status(qctx)
	if err != nil {
		if isConn(err) {
			return err
		}
		s.m.rt.Emit.Emit(idStats, module.StatData{Items: []module.KV{{Key: "server", Value: "MongoDB " + s.info.Version},
			{Key: "serverStatus", Value: "cannot run: " + fmtErr(err) + hintFor(err), Severity: module.SevWarn}}})
	} else {
		s.emitStats(st)
	}
	if s.m.visible(idOps) {
		ops, own, err := s.d.Ops(qctx)
		s.m.rt.Emit.Emit(idOps, s.opsTable(ops, own, err))
	}
	if time.Since(s.lastSlow) >= slowEvery {
		s.lastSlow = time.Now()
		s.pollSlow(qctx)
	}
	return nil
}

func isConn(err error) bool {
	var ce interface{ Timeout() bool }
	if errors.As(err, &ce) && ce.Timeout() {
		return true
	}
	return errCode(err) == 0 && !errors.Is(err, ErrNotReplica)
}

func (s *session) pollSlow(ctx context.Context) {
	emit := s.m.rt.Emit.Emit
	needDBs := s.m.visible(idDatabases) || s.m.visible(idCollections) || s.m.visible(idSlow)
	var derr error
	if needDBs {
		s.dbs, derr = s.d.Databases(ctx)
		if derr == nil {
			s.target = pickTarget(s.m.rt.Config.String("dbname", ""), s.dbs)
		}
	}
	if s.m.visible(idDatabases) {
		if derr != nil {
			emit(idDatabases, note(databaseCols, 0, "cannot list databases: "+fmtErr(derr)+hintFor(derr), module.SevWarn))
		} else {
			emit(idDatabases, databaseTable(s.dbs))
		}
	}
	if s.m.visible(idSlow) {
		switch {
		case derr != nil:
			emit(idSlow, note(slowCols, 7, "cannot find the database to read the profiler from: "+fmtErr(derr), module.SevWarn))
		case s.target == "":
			emit(idSlow, note(slowCols, 7, "no user database yet", module.SevNone))
		default:
			es, level, err := s.d.Profile(ctx, s.target, 40)
			emit(idSlow, s.slowTable(es, level, err))
		}
	}
	if s.m.visible(idCollections) && time.Since(s.lastColl) >= collEvery {
		s.lastColl = time.Now()
		switch {
		case derr != nil || s.target == "":
			emit(idCollections, note(collCols, 0, "no user database to look at (set modules.mongodb.dbname)", module.SevWarn))
		default:
			cs, err := s.d.Collections(ctx, s.target, 15)
			emit(idCollections, collectionTable(s.target, cs, err))
		}
	}
	if s.m.visible(idRepl) {
		r, err := s.d.Replication(ctx)
		emit(idRepl, replicationStat(s.info, r, err))
	}
}

// pickTarget is the configured database, else the biggest user database.
func pickTarget(configured string, dbs []database) string {
	if configured != "" {
		return configured
	}
	best, size := "", int64(-1)
	for _, d := range dbs {
		switch d.Name {
		case "admin", "local", "config":
			continue
		}
		if d.Size > size {
			best, size = d.Name, d.Size
		}
	}
	return best
}

// ---- stats ----

func sevIf(cond bool, sev module.Severity) module.Severity {
	if cond {
		return sev
	}
	return module.SevNone
}

func (s *session) emitStats(st status) {
	emit := s.m.rt.Emit.Emit
	now := time.Now()
	dt := now.Sub(s.prevAt).Seconds()
	rate := func(cur, prev float64) float64 {
		if !s.hasPrev || dt <= 0 || cur < prev { // first sample, or a restart
			return 0
		}
		return (cur - prev) / dt
	}
	total := func(m map[string]float64) float64 {
		t := 0.0
		for _, v := range m {
			t += v
		}
		return t
	}
	ops := rate(total(st.Ops), total(s.prev.Ops))
	role := s.info.Role
	if s.info.SetName != "" {
		role += " of " + s.info.SetName
	}
	items := []module.KV{{Key: "server", Value: fmt.Sprintf("MongoDB %s (%s)", s.info.Version, role)}, {Key: "uptime", Value: humanDuration(time.Duration(st.Uptime) * time.Second)}}
	if s.hasPrev {
		items = append(items, module.KV{Key: "operations", Value: fmt.Sprintf("%.0f/s  (query %.0f, insert %.0f, update %.0f, delete %.0f, getmore %.0f, command %.0f)", ops,
			rate(st.Ops["query"], s.prev.Ops["query"]), rate(st.Ops["insert"], s.prev.Ops["insert"]), rate(st.Ops["update"], s.prev.Ops["update"]),
			rate(st.Ops["delete"], s.prev.Ops["delete"]), rate(st.Ops["getmore"], s.prev.Ops["getmore"]), rate(st.Ops["command"], s.prev.Ops["command"]))})
	} else {
		items = append(items, module.KV{Key: "operations", Value: "measuring…"})
	}
	conns := fmt.Sprintf("%.0f open, %.0f available", st.ConnCurrent, st.ConnAvl)
	sev := module.SevNone
	if t := st.ConnCurrent + st.ConnAvl; t > 0 {
		switch f := st.ConnCurrent / t; {
		case f >= 0.95:
			sev = module.SevError
		case f >= 0.8:
			sev = module.SevWarn
		}
	}
	items = append(items, module.KV{Key: "connections", Value: conns, Severity: sev})
	if st.QueueTotal > 0 {
		items = append(items, module.KV{Key: "waiting for a lock", Value: fmt.Sprintf("%.0f operations", st.QueueTotal), Severity: module.SevWarn})
	}
	mem := fmt.Sprintf("%s resident", humanBytes(st.ResidentMB*1024*1024))
	if st.CacheMax > 0 {
		pct := 100 * st.CacheUsed / st.CacheMax
		items = append(items, module.KV{Key: "cache", Value: fmt.Sprintf("%s of %s (%.0f%%), %s dirty", humanBytes(st.CacheUsed), humanBytes(st.CacheMax), pct, humanBytes(st.Dirty)),
			Severity: sevIf(pct >= 95, module.SevWarn)})
	}
	items = append(items, module.KV{Key: "memory", Value: mem})
	if s.hasPrev {
		items = append(items, module.KV{Key: "network", Value: fmt.Sprintf("in %s/s, out %s/s", humanBytes(rate(st.NetIn, s.prev.NetIn)), humanBytes(rate(st.NetOut, s.prev.NetOut)))})
	}
	items = append(items, module.KV{Key: "cursors", Value: fmt.Sprintf("%.0f open, %.0f timed out", st.CursorsOpen, st.CursorsTimedOut), Severity: sevIf(st.CursorsTimedOut > 0 && s.hasPrev && st.CursorsTimedOut > s.prev.CursorsTimedOut, module.SevWarn)})
	if st.Asserts > 0 {
		items = append(items, module.KV{Key: "asserts", Value: fmt.Sprintf("%.0f since start", st.Asserts), Severity: sevIf(s.hasPrev && st.Asserts > s.prev.Asserts, module.SevWarn)})
	}
	emit(idStats, module.StatData{Items: items})
	if s.hasPrev && s.m.visible(idRate) {
		emit(idRate, module.SparklineData{Label: "operations", Point: ops, Unit: "/s"})
	}
	if s.hasPrev && s.m.visible(idFlow) {
		n := module.FlowNode{ID: "mongodb", Rate: ops, Unit: "ops/s", Severity: sev, Note: fmt.Sprintf("%.0f connections", st.ConnCurrent)}
		if st.QueueTotal > 0 {
			n.Note += fmt.Sprintf(", %.0f waiting for a lock", st.QueueTotal)
			n.Severity = max(n.Severity, module.SevWarn)
		}
		if ops > 0 {
			for _, k := range []string{"query", "insert", "update", "delete", "getmore", "command"} {
				if r := rate(st.Ops[k], s.prev.Ops[k]); r > 0 {
					n.Outcomes = append(n.Outcomes, module.FlowPart{Label: k, Rate: r})
				}
			}
		}
		emit(idFlow, module.FlowData{Nodes: []module.FlowNode{n}})
	}
	if s.m.visible(idConns) {
		emit(idConns, module.SparklineData{Label: "connections", Point: st.ConnCurrent})
	}
	s.prev, s.prevAt, s.hasPrev = st, now, true
}

// ---- tables ----

var (
	opCols = []module.Column{{Title: "OPID", Align: module.AlignRight}, {Title: "USER"}, {Title: "CLIENT"}, {Title: "OP"}, {Title: "NAMESPACE"},
		{Title: "TIME", Align: module.AlignRight}, {Title: "PLAN"}, {Title: "COMMAND"}}
	slowCols = []module.Column{{Title: "TIME"}, {Title: "MS", Align: module.AlignRight}, {Title: "OP"}, {Title: "NAMESPACE"}, {Title: "PLAN"},
		{Title: "EXAMINED/RETURNED", Align: module.AlignRight}, {Title: "USER"}, {Title: "COMMAND"}}
	databaseCols = []module.Column{{Title: "DATABASE"}, {Title: "SIZE ON DISK", Align: module.AlignRight}}
	collCols     = []module.Column{{Title: "COLLECTION"}, {Title: "DOCUMENTS", Align: module.AlignRight}, {Title: "DATA", Align: module.AlignRight},
		{Title: "STORAGE", Align: module.AlignRight}, {Title: "INDEXES", Align: module.AlignRight}, {Title: "AVG DOC", Align: module.AlignRight}}
)

// note is a table with one line of text and no data, in the column that should
// carry it. The UI never lets a column shrink, so the message goes in a column
// that is wide anyway.
func note(cols []module.Column, at int, text string, sev module.Severity) module.TableData {
	row := make([]module.Cell, len(cols))
	row[at].Text, row[at].Severity = text, sev
	return module.TableData{Columns: cols, Rows: [][]module.Cell{row}}
}

func (s *session) opsTable(ops []op, own bool, err error) module.TableData {
	if err != nil {
		return note(opCols, 7, "cannot read current operations: "+fmtErr(err)+hintFor(err), module.SevWarn)
	}
	literals := !s.m.rt.Config.Bool("redact_literals", true)
	td := module.TableData{Columns: opCols}
	for _, o := range ops {
		if o.App == "stacktop" || (o.NS == "" && o.Type == "none") && !strings.HasPrefix(o.Desc, "conn") || isHeartbeat(o) {
			continue
		}
		if len(td.Rows) >= 50 {
			break
		}
		cmd := ""
		if len(o.Command) > 0 {
			cmd = s.m.rt.Services.Mask(oneLine(shape(o.Command, literals), 300))
		} else if o.Progress != "" {
			cmd = o.Progress
		} else {
			cmd = o.Desc
		}
		sev := module.SevNone
		switch {
		case o.Secs >= 30:
			sev = module.SevError
		case o.Secs >= 5 || o.Waiting:
			sev = module.SevWarn
		}
		plan := o.Plan
		if o.Waiting {
			plan = "waiting for a lock"
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: o.ID}, {Text: o.User}, {Text: o.Client}, {Text: o.Type}, {Text: o.NS},
			{Text: fmtSecs(o.Secs), Severity: sev}, {Text: plan, Severity: sevIf(strings.HasPrefix(plan, "COLLSCAN") || o.Waiting, module.SevWarn)}, {Text: cmd}})
	}
	if len(td.Rows) == 0 {
		msg := "nothing is running right now"
		if own {
			msg = "nothing of yours is running; other users' operations need the inprog privilege (clusterMonitor)"
		}
		return note(opCols, 7, msg, sevIf(own, module.SevWarn))
	}
	if own {
		td.Rows = append(td.Rows, note(opCols, 7, "only this session's operations are visible: grant clusterMonitor to see all", module.SevWarn).Rows[0])
	}
	return td
}

// isHeartbeat recognises the awaitable hello every driver connection keeps
// open to follow the topology: it is always "running" and says nothing.
func isHeartbeat(o op) bool {
	if len(o.Command) == 0 {
		return false
	}
	switch strings.ToLower(o.Command[0].Key) {
	case "hello", "ismaster":
		return true
	}
	return false
}

func (s *session) slowTable(es []profileEntry, level int, err error) module.TableData {
	if err != nil {
		return note(slowCols, 7, "cannot read "+s.target+".system.profile: "+fmtErr(err)+hintFor(err), module.SevWarn)
	}
	if len(es) == 0 {
		msg := fmt.Sprintf("profiling is off for %s. To record slow operations: db.setProfilingLevel(1, {slowms: 100}) in that database; stacktop never changes it", s.target)
		if level > 0 {
			msg = fmt.Sprintf("profiling is on for %s (level %d), nothing slow has been recorded yet", s.target, level)
		}
		return note(slowCols, 7, msg, sevIf(level == 0, module.SevWarn))
	}
	literals := !s.m.rt.Config.Bool("redact_literals", true)
	td := module.TableData{Columns: slowCols}
	for _, e := range es {
		ratio := fmt.Sprintf("%d/%d", e.Examined, e.Returned)
		sev := module.SevNone
		if e.Examined > 1000 && e.Examined > 100*max(e.Returned, 1) {
			sev = module.SevWarn
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: e.Time.Local().Format("15:04:05")}, {Text: strconv.FormatInt(e.Millis, 10), Severity: sevIf(e.Millis >= 1000, module.SevWarn)},
			{Text: e.Op}, {Text: e.NS}, {Text: e.Plan, Severity: sevIf(strings.HasPrefix(e.Plan, "COLLSCAN"), module.SevWarn)}, {Text: ratio, Severity: sev}, {Text: e.User},
			{Text: s.m.rt.Services.Mask(oneLine(shape(e.Command, literals), 300))}})
	}
	return td
}

func databaseTable(dbs []database) module.TableData {
	sorted := append([]database(nil), dbs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Size > sorted[j].Size })
	td := module.TableData{Columns: databaseCols}
	for _, d := range sorted {
		td.Rows = append(td.Rows, []module.Cell{{Text: d.Name}, {Text: humanBytes(float64(d.Size))}})
	}
	return td
}

func collectionTable(dbname string, cs []collection, err error) module.TableData {
	if err != nil {
		return note(collCols, 0, "cannot read the collections of "+dbname+": "+fmtErr(err)+hintFor(err), module.SevWarn)
	}
	if len(cs) == 0 {
		return note(collCols, 0, dbname+" has no collections (set modules.mongodb.dbname to look at another database)", module.SevWarn)
	}
	td := module.TableData{Columns: collCols}
	for _, c := range cs {
		td.Rows = append(td.Rows, []module.Cell{{Text: dbname + "." + c.Name}, {Text: strconv.FormatInt(c.Count, 10)}, {Text: humanBytes(float64(c.Size))},
			{Text: humanBytes(float64(c.Storage))}, {Text: fmt.Sprintf("%s (%d)", humanBytes(float64(c.Index)), c.Indexes)}, {Text: humanBytes(float64(c.AvgObj))}})
	}
	return td
}

func replicationStat(i info, r replication, err error) module.StatData {
	switch {
	case errors.Is(err, ErrNotReplica):
		role := "standalone server: no replication"
		if i.Role == "mongos" {
			role = "mongos router: ask a shard's replica set directly"
		}
		return module.StatData{Items: []module.KV{{Key: "role", Value: role}}}
	case err != nil:
		return module.StatData{Items: []module.KV{{Key: "replication", Value: "cannot read replica set status: " + fmtErr(err) + hintFor(err), Severity: module.SevWarn}}}
	}
	items := []module.KV{{Key: "set", Value: r.Set}}
	for _, m := range r.Members {
		v := strings.ToLower(m.State)
		sev := module.SevNone
		switch {
		case m.Health == 0:
			v, sev = "DOWN ("+m.State+")", module.SevError
		case m.State == "SECONDARY" && m.LagSecs >= 0:
			v = fmt.Sprintf("secondary, %s behind", fmtSecs(m.LagSecs))
			sev = sevIf(m.LagSecs > 30, module.SevWarn)
		case m.State != "PRIMARY" && m.State != "SECONDARY" && m.State != "ARBITER":
			sev = module.SevWarn
		}
		name := m.Name
		if m.Self {
			name += " (this node)"
		}
		items = append(items, module.KV{Key: name, Value: v, Severity: sev})
	}
	if r.OplogSecs >= 0 {
		items = append(items, module.KV{Key: "oplog window", Value: humanDuration(time.Duration(r.OplogSecs)*time.Second) + " (how long a member may be away and still catch up)",
			Severity: sevIf(r.OplogSecs < 3600, module.SevWarn)})
	}
	return module.StatData{Items: items}
}

// ---- errors ----

func hintFor(err error) string {
	switch errCode(err) {
	case 13:
		return ". Missing privilege: grant the role clusterMonitor (and read on the database) to this user"
	case 18:
		return ". Authentication failed: check user, password and auth_source"
	}
	return ""
}

func describe(c conn, err error) string {
	msg := err.Error()
	switch {
	case errCode(err) == 18 || strings.Contains(msg, "Authentication failed") || strings.Contains(msg, "auth error"):
		return fmt.Sprintf("mongodb %s: login refused. Create a read-only user: db.getSiblingDB('admin').createUser({user: 'stacktop', pwd: '…', roles: [{role: 'clusterMonitor', db: 'admin'}, {role: 'read', db: '<your database>'}]}); then set modules.mongodb.user and password (or uri)", c.Display)
	case errors.Is(err, fs.ErrNotExist) || strings.Contains(msg, "no such file or directory"):
		return fmt.Sprintf("mongodb %s: the socket does not exist. Is the server running? Set modules.mongodb.host", c.Display)
	case strings.Contains(msg, "connection refused"):
		return fmt.Sprintf("mongodb %s: connection refused. Is the server listening there? Set modules.mongodb.host and port", c.Display)
	case strings.Contains(msg, "server selection timeout") || strings.Contains(msg, "context deadline exceeded") || strings.Contains(msg, "i/o timeout"):
		return fmt.Sprintf("mongodb %s: no answer from the server (timeout). Wrong host or port, a firewall, or tls needed (modules.mongodb.tls: true)", c.Display)
	case strings.Contains(msg, "tls") || strings.Contains(msg, "certificate"):
		return fmt.Sprintf("mongodb %s: TLS problem: %v. Set modules.mongodb.tls or use a uri with tlsCAFile", c.Display, err)
	}
	return fmt.Sprintf("mongodb %s: %v", c.Display, err)
}

// ---- formatting ----

func verMajor(v string) int {
	n, _ := strconv.Atoi(strings.SplitN(v, ".", 2)[0])
	return n
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func humanDuration(d time.Duration) string {
	s := int64(d.Seconds())
	days, h, m := s/86400, s/3600%24, s/60%60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %dm", days, h, m)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm %ds", m, s%60)
}

func fmtSecs(sec float64) string {
	switch {
	case sec < 0:
		return "-"
	case sec < 1:
		return fmt.Sprintf("%.0fms", sec*1000)
	case sec < 60:
		return fmt.Sprintf("%.1fs", sec)
	case sec < 3600:
		return fmt.Sprintf("%dm%02ds", int(sec)/60, int(sec)%60)
	}
	return fmt.Sprintf("%dh%02dm", int(sec)/3600, int(sec)/60%60)
}

func humanBytes(b float64) string {
	const k = 1024.0
	for _, u := range []string{"B", "KB", "MB", "GB", "TB"} {
		if b < k || u == "TB" {
			if u == "B" {
				return fmt.Sprintf("%.0f B", b)
			}
			return fmt.Sprintf("%.1f %s", b, u)
		}
		b /= k
	}
	return ""
}
