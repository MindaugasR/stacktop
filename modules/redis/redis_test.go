package redis

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type recorder struct {
	mu       sync.Mutex
	emits    map[string][]module.WidgetData
	statuses []module.ModuleStatus
	controls []module.ControlState
	cleared  []string
}

func newRecorder() *recorder { return &recorder{emits: map[string][]module.WidgetData{}} }
func (r *recorder) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	r.emits[id] = append(r.emits[id], d)
	r.mu.Unlock()
}
func (r *recorder) Status(s module.ModuleStatus) {
	r.mu.Lock()
	r.statuses = append(r.statuses, s)
	r.mu.Unlock()
}
func (r *recorder) Control(w, c string, st module.ControlState) {
	r.mu.Lock()
	r.controls = append(r.controls, st)
	r.mu.Unlock()
}
func (r *recorder) Clear(id string) {
	r.mu.Lock()
	r.cleared = append(r.cleared, id)
	r.mu.Unlock()
}
func (r *recorder) lastControl() module.ControlState {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.controls) == 0 {
		return module.ControlState{}
	}
	return r.controls[len(r.controls)-1]
}
func (r *recorder) last(id string) module.WidgetData {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.emits[id]; len(l) > 0 {
		return l[len(l)-1]
	}
	return nil
}
func (r *recorder) all(id string) []module.WidgetData {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]module.WidgetData(nil), r.emits[id]...)
}
func (r *recorder) status() module.ModuleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.statuses) == 0 {
		return module.ModuleStatus{Message: "(none)"}
	}
	return r.statuses[len(r.statuses)-1]
}

func eventually(t *testing.T, cond func() bool, what string) {
	t.Helper()
	for end := time.Now().Add(4 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// fakeServer speaks enough RESP to be polled.
type fakeServer struct {
	ln       net.Listener
	mu       sync.Mutex
	pass     string
	info     string
	slow     []string // RESP arrays, one per entry
	clients  string
	commands []string
	cmdCount int

	channels map[string]int    // pub/sub channel -> subscribers
	streams  map[string]string // stream -> RESP of XINFO STREAM
	groups   map[string]string // stream -> RESP of XINFO GROUPS
	push     []string          // payloads sent to a pattern subscriber
}

func newServer(t *testing.T) *fakeServer {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{ln: ln}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *fakeServer) addr() string { return s.ln.Addr().String() }

func (s *fakeServer) setInfo(v string) {
	s.mu.Lock()
	s.info = v
	s.mu.Unlock()
}

func bulk(v string) string { return fmt.Sprintf("$%d\r\n%s\r\n", len(v), v) }

func (s *fakeServer) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	r := bufio.NewReader(c)
	authed := false
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			return
		}
		n, _ := strconv.Atoi(strings.TrimSpace(l)[1:])
		var args []string
		for i := 0; i < n; i++ {
			hdr, _ := r.ReadString('\n')
			sz, _ := strconv.Atoi(strings.TrimSpace(hdr)[1:])
			buf := make([]byte, sz+2)
			if _, err := io.ReadFull(r, buf); err != nil {
				return
			}
			args = append(args, string(buf[:sz]))
		}
		s.mu.Lock()
		s.commands = append(s.commands, strings.Join(args, " "))
		s.cmdCount++
		pass, info, slow, clients := s.pass, s.info, s.slow, s.clients
		s.mu.Unlock()
		cmd := strings.ToUpper(args[0])
		switch {
		case cmd == "AUTH":
			if args[len(args)-1] == pass {
				authed = true
				_, _ = io.WriteString(c, "+OK\r\n")
			} else {
				_, _ = io.WriteString(c, "-WRONGPASS invalid username-password pair\r\n")
			}
		case pass != "" && !authed:
			_, _ = io.WriteString(c, "-NOAUTH Authentication required.\r\n")
		case cmd == "CLIENT" && strings.EqualFold(args[1], "SETNAME"):
			_, _ = io.WriteString(c, "+OK\r\n")
		case cmd == "INFO":
			_, _ = io.WriteString(c, bulk(info))
		case cmd == "SLOWLOG":
			_, _ = io.WriteString(c, fmt.Sprintf("*%d\r\n", len(slow))+strings.Join(slow, ""))
		case cmd == "CLIENT" && strings.EqualFold(args[1], "LIST"):
			_, _ = io.WriteString(c, bulk(clients))
		case cmd == "PUBSUB" && strings.EqualFold(args[1], "CHANNELS"):
			s.mu.Lock()
			var names []string
			for k := range s.channels {
				names = append(names, k)
			}
			s.mu.Unlock()
			out := fmt.Sprintf("*%d\r\n", len(names))
			for _, n := range names {
				out += bulk(n)
			}
			_, _ = io.WriteString(c, out)
		case cmd == "PUBSUB" && strings.EqualFold(args[1], "NUMSUB"):
			out := fmt.Sprintf("*%d\r\n", (len(args)-2)*2)
			s.mu.Lock()
			for _, n := range args[2:] {
				out += bulk(n) + fmt.Sprintf(":%d\r\n", s.channels[n])
			}
			s.mu.Unlock()
			_, _ = io.WriteString(c, out)
		case cmd == "SCAN":
			s.mu.Lock()
			var names []string
			for k := range s.streams {
				names = append(names, k)
			}
			s.mu.Unlock()
			out := "*2\r\n" + bulk("0") + fmt.Sprintf("*%d\r\n", len(names))
			for _, n := range names {
				out += bulk(n)
			}
			_, _ = io.WriteString(c, out)
		case cmd == "XINFO":
			s.mu.Lock()
			body, ok := s.streams[args[2]], true
			if strings.EqualFold(args[1], "GROUPS") {
				body = s.groups[args[2]]
			}
			s.mu.Unlock()
			if !ok || body == "" {
				_, _ = io.WriteString(c, "-ERR no such key\r\n")
				break
			}
			_, _ = io.WriteString(c, body)
		case cmd == "PSUBSCRIBE":
			for i, pat := range args[1:] {
				_, _ = io.WriteString(c, "*3\r\n"+bulk("psubscribe")+bulk(pat)+fmt.Sprintf(":%d\r\n", i+1))
			}
			s.mu.Lock()
			msgs := s.push
			s.mu.Unlock()
			for _, m := range msgs {
				ch, payload := "orders.new", m
				if a, b, ok := strings.Cut(m, "\x00"); ok { // "channel\x00payload"
					ch, payload = a, b
				}
				_, _ = io.WriteString(c, "*4\r\n"+bulk("pmessage")+bulk(args[1])+bulk(ch)+bulk(payload))
			}
			select {} // stay subscribed; the connection ends with the test
		default:
			_, _ = io.WriteString(c, "-ERR unknown command\r\n")
		}
	}
}

func slowEntryResp(id, ts, usec int, args ...string) string {
	a := fmt.Sprintf("*%d\r\n", len(args))
	for _, x := range args {
		a += bulk(x)
	}
	return fmt.Sprintf("*6\r\n:%d\r\n:%d\r\n:%d\r\n%s%s%s", id, ts, usec, a, bulk("10.0.0.5:5000"), bulk("worker"))
}

const infoA = `# Server
redis_version:7.2.4
redis_mode:standalone
uptime_in_seconds:90061
# Clients
connected_clients:12
blocked_clients:1
# Memory
used_memory:1073741824
used_memory_rss:1200000000
used_memory_peak:1100000000
maxmemory:1181116006
maxmemory_policy:allkeys-lru
mem_fragmentation_ratio:1.12
# Persistence
rdb_changes_since_last_save:5
rdb_last_save_time:%d
rdb_last_bgsave_status:ok
aof_enabled:0
# Stats
total_commands_processed:1000
total_net_input_bytes:1000
total_net_output_bytes:3000
keyspace_hits:90
keyspace_misses:10
evicted_keys:3
expired_keys:40
rejected_connections:0
used_cpu_sys:1.0
used_cpu_user:1.0
# Replication
role:master
connected_slaves:1
slave0:ip=10.0.0.9,port=6379,state=online,offset=1,lag=0
# Commandstats
cmdstat_get:calls=800,usec=1600,usec_per_call=2.00,rejected_calls=0,failed_calls=0
cmdstat_set:calls=200,usec=9000,usec_per_call=45.00,rejected_calls=0,failed_calls=2
# Errorstats
errorstat_ERR:count=2
# Keyspace
db0:keys=100,expires=40,avg_ttl=3600000
db1:keys=5,expires=0,avg_ttl=0
`

func infoWith(old, repl string) string {
	return strings.Replace(fmt.Sprintf(infoA, time.Now().Add(-90*time.Second).Unix()), old, repl, 1)
}

func start(t *testing.T, s *fakeServer, cfg module.Config, widgets ...string) (*Module, *recorder) {
	svc := services.New(services.Options{})
	t.Cleanup(func() { _ = svc.Close() })
	rec := newRecorder()
	m := New()
	if cfg == nil {
		cfg = module.Config{}
	}
	cfg["addr"] = s.addr()
	cfg["interval"] = "500ms"
	if err := m.Start(context.Background(), module.Runtime{Config: cfg, Widgets: widgets, Emit: rec, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop() })
	return m, rec
}

func kv(d module.WidgetData) map[string]module.KV {
	out := map[string]module.KV{}
	for _, i := range d.(module.StatData).Items {
		out[i.Key] = i
	}
	return out
}

func TestParseInfo(t *testing.T) {
	in := parseInfo(infoWith("", ""))
	if in.str("redis_version") != "7.2.4" || in.int("connected_clients") != 12 {
		t.Errorf("basic fields: %v", in)
	}
	ks := in.keyspace()
	if len(ks) != 2 || ks[0].name != "db0" || ks[0].keys != 100 || ks[0].avgTTL != time.Hour {
		t.Errorf("keyspace = %+v", ks)
	}
	if in.totalKeys() != 105 {
		t.Errorf("total keys = %d", in.totalKeys())
	}
	if cs := in.commandStats(); len(cs) != 2 {
		t.Errorf("command stats = %+v", cs)
	}
	if r := in.replicas(); len(r) != 1 || !strings.Contains(r[0], "online") {
		t.Errorf("replicas = %v", r)
	}
}

func TestStatsAndMemoryWarnings(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	_, rec := start(t, s, nil, idStats)
	eventually(t, func() bool { return rec.last(idStats) != nil }, "stats")
	st := kv(rec.last(idStats))
	if st["server"].Value != "redis 7.2.4 (standalone)" || st["role"].Value != "master" {
		t.Errorf("server/role: %+v", st)
	}
	if st["uptime"].Value != "1d 1h" {
		t.Errorf("uptime = %q", st["uptime"].Value)
	}
	if st["clients"].Value != "12 (1 blocked)" || st["clients"].Severity != module.SevWarn {
		t.Errorf("blocked clients warn: %+v", st["clients"])
	}
	if st["memory"].Value != "1.0G / 1.1G" || st["memory"].Severity != module.SevWarn { // 91% of maxmemory
		t.Errorf("memory = %+v", st["memory"])
	}
	if st["evicted"].Severity != module.SevWarn || st["keys"].Value != "105" {
		t.Errorf("evicted/keys: %+v %+v", st["evicted"], st["keys"])
	}
	if st["hit rate"].Value != "90% (since start)" {
		t.Errorf("hit rate before a second sample = %q", st["hit rate"].Value)
	}
}

func TestRatesFromTwoSamples(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	_, rec := start(t, s, nil, idStats, idOps, idHitRate, idNetwork, idCPU)
	eventually(t, func() bool { return rec.last(idStats) != nil }, "first sample")
	s.setInfo(infoWith("total_commands_processed:1000", "total_commands_processed:2000"))
	s.setInfo(strings.NewReplacer("keyspace_hits:90", "keyspace_hits:190", "keyspace_misses:10", "keyspace_misses:10",
		"total_commands_processed:1000", "total_commands_processed:2000", "total_net_input_bytes:1000", "total_net_input_bytes:3000").Replace(infoWith("", "")))
	eventually(t, func() bool { return rec.last(idOps) != nil }, "ops sparkline")
	ops := rec.last(idOps).(module.SparklineData)
	if ops.Point < 500 || ops.Point > 3000 { // 1000 commands over about 0.5 s
		t.Errorf("ops/s = %v", ops.Point)
	}
	eventually(t, func() bool { return rec.last(idHitRate) != nil }, "hit rate")
	if h := rec.last(idHitRate).(module.SparklineData); h.Point != 100 { // 100 hits, 0 misses since the last sample
		t.Errorf("recent hit rate = %v", h.Point)
	}
	if rec.last(idNetwork) == nil || rec.last(idCPU) == nil {
		t.Error("network and cpu sparklines get points")
	}
}

func TestTablesAndStats(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	_, rec := start(t, s, nil, idKeys, idCommands, idMemoryInfo, idPersistence, idReplication, idErrors)
	eventually(t, func() bool { return rec.last(idErrors) != nil }, "first poll")
	keys := rec.last(idKeys).(module.TableData)
	if len(keys.Rows) != 2 || keys.Rows[0][0].Text != "db0" || keys.Rows[0][3].Text != "1h 0m" {
		t.Errorf("keyspace = %+v", keys.Rows)
	}
	cmds := rec.last(idCommands).(module.TableData)
	if cmds.Rows[0][0].Text != "SET" || cmds.Rows[0][5].Severity != module.SevWarn { // SET costs the most time and failed twice
		t.Errorf("commands = %+v", cmds.Rows)
	}
	if cmds.Rows[0][2].Text != "45µs" {
		t.Errorf("per call = %q", cmds.Rows[0][2].Text)
	}
	mem := kv(rec.last(idMemoryInfo))
	if mem["policy"].Value != "allkeys-lru" || mem["fragmentation"].Value != "1.12" {
		t.Errorf("memory details = %+v", mem)
	}
	per := kv(rec.last(idPersistence))
	if per["background save"].Value != "ok" || per["last save"].Value != "1m 30s ago" {
		t.Errorf("persistence = %+v", per)
	}
	rep := kv(rec.last(idReplication))
	if rep["replicas"].Value != "1" || !strings.Contains(rep["replica"].Value, "online") {
		t.Errorf("replication = %+v", rep)
	}
	errs := rec.last(idErrors).(module.TableData)
	if errs.Rows[0][0].Text != "ERR" || errs.Rows[0][1].Text != "2" {
		t.Errorf("errors = %+v", errs.Rows)
	}
}

func TestReplicaStatus(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("role:master", "role:slave\nmaster_host:10.0.0.1\nmaster_port:6379\nmaster_link_status:down\nmaster_last_io_seconds_ago:30"))
	_, rec := start(t, s, nil, idReplication)
	eventually(t, func() bool { return rec.last(idReplication) != nil }, "replication")
	r := kv(rec.last(idReplication))
	if r["primary"].Value != "10.0.0.1:6379" || r["link"].Severity != module.SevError || r["last io"].Severity != module.SevWarn {
		t.Errorf("replica of a primary that is down: %+v", r)
	}
}

func TestSlowLogOnlyNewEntriesAndRedaction(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	ts := int(time.Now().Unix())
	s.mu.Lock()
	s.slow = []string{
		slowEntryResp(2, ts, 250000, "SET", "session:42", "very-secret-value"),
		slowEntryResp(1, ts-5, 12000, "GET", "session:42"),
	}
	s.mu.Unlock()
	_, rec := start(t, s, nil, idSlow)
	eventually(t, func() bool { return len(rec.all(idSlow)) >= 2 }, "backfill")
	first := rec.all(idSlow)
	a, b := first[0].(module.LogLine), first[1].(module.LogLine)
	if !strings.Contains(a.Text, "GET session:42") || !strings.Contains(b.Text, "SET session:42 … (1 more)") {
		t.Errorf("oldest first, values hidden:\n%q\n%q", a.Text, b.Text)
	}
	if strings.Contains(b.Text, "very-secret-value") {
		t.Error("values must not appear by default")
	}
	if b.Level != module.LevelWarn || a.Level != module.LevelInfo || b.Source != "worker" {
		t.Errorf("levels and source: %+v %+v", a, b)
	}
	s.mu.Lock()
	s.slow = append([]string{slowEntryResp(3, ts+1, 500, "AUTH", "hunter2")}, s.slow...)
	s.mu.Unlock()
	eventually(t, func() bool { return len(rec.all(idSlow)) >= 3 }, "new entry")
	time.Sleep(700 * time.Millisecond)
	all := rec.all(idSlow)
	if len(all) != 3 {
		t.Fatalf("entries already shown must not repeat: %d lines", len(all))
	}
	if l := all[2].(module.LogLine); strings.Contains(l.Text, "hunter2") || !strings.Contains(l.Text, "AUTH …") {
		t.Errorf("AUTH arguments never shown: %q", l.Text)
	}
}

func TestSlowLogValuesWhenAsked(t *testing.T) {
	e := slowEntry{args: []string{"SET", "k", "plain-value"}}
	if got := e.command(false, func(s string) string { return s }); got != "SET k plain-value" {
		t.Errorf("redact_values: false shows them: %q", got)
	}
	if got := e.command(true, nil); got != "SET k … (1 more)" {
		t.Errorf("default hides them: %q", got)
	}
}

func TestClientListSortedAndLimited(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	s.mu.Lock()
	s.clients = "id=1 addr=10.0.0.5:1 name= age=100 idle=50 db=0 cmd=get tot-mem=2048\n" +
		"id=2 addr=10.0.0.6:2 name=worker age=5 idle=0 db=1 cmd=set tot-mem=4096\n" +
		"id=3 addr=10.0.0.7:3 name= age=9 idle=7 db=0 cmd=ping tot-mem=1024\n"
	s.mu.Unlock()
	_, rec := start(t, s, module.Config{"clients_limit": 2}, idClientList)
	eventually(t, func() bool { return rec.last(idClientList) != nil }, "clients")
	td := rec.last(idClientList).(module.TableData)
	if len(td.Rows) != 3 || td.Rows[0][0].Text != "2" || td.Rows[1][0].Text != "3" {
		t.Fatalf("most recently active first, limited: %+v", td.Rows)
	}
	if td.Rows[0][7].Text != "4.0K" || !strings.Contains(td.Rows[2][1].Text, "1 more") {
		t.Errorf("memory and the count of the rest: %+v", td.Rows)
	}
}

func TestAuthAndHints(t *testing.T) {
	s := newServer(t)
	s.pass = "s3cret"
	s.setInfo(infoWith("", ""))
	_, rec := start(t, s, module.Config{"password": "wrong"}, idStats)
	eventually(t, func() bool { return strings.Contains(rec.status().Message, "WRONGPASS") }, "auth error")
	if !strings.Contains(rec.status().Message, "modules.redis.password") {
		t.Errorf("the message says what to set: %q", rec.status().Message)
	}
	_, rec2 := start(t, s, module.Config{"password": "s3cret"}, idStats)
	eventually(t, func() bool { return rec2.last(idStats) != nil }, "stats after login")
	s.mu.Lock()
	defer s.mu.Unlock()
	named := false
	for _, c := range s.commands {
		if c == "CLIENT SETNAME stacktop" {
			named = true
		}
	}
	if !named {
		t.Error("the connection names itself")
	}
}

func TestPasswordFromFileAndEnv(t *testing.T) {
	dir := t.TempDir()
	f := dir + "/pw"
	if err := writeFile(f, "from-file\n"); err != nil {
		t.Fatal(err)
	}
	m := New()
	m.rt = module.Runtime{Config: module.Config{"password_file": f}}
	if got := m.settings().pass; got != "from-file" {
		t.Errorf("password_file = %q", got)
	}
	t.Setenv("REDISCLI_AUTH", "from-env")
	m.rt = module.Runtime{Config: module.Config{}}
	if got := m.settings().pass; got != "from-env" {
		t.Errorf("REDISCLI_AUTH = %q", got)
	}
}

func TestOnlyWantedWidgetsAreFetched(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	_, rec := start(t, s, nil, idStats)
	eventually(t, func() bool { return rec.last(idStats) != nil }, "stats")
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.commands {
		if strings.HasPrefix(c, "SLOWLOG") || strings.HasPrefix(c, "CLIENT LIST") {
			t.Errorf("%q sent although no widget needs it", c)
		}
	}
}

func TestUnreachableServerWarns(t *testing.T) {
	s := newServer(t)
	addr := s.addr()
	_ = s.ln.Close()
	svc := services.New(services.Options{})
	defer func() { _ = svc.Close() }()
	rec := newRecorder()
	m := New()
	if err := m.Start(context.Background(), module.Runtime{Config: module.Config{"addr": addr, "interval": "500ms"}, Widgets: []string{idStats}, Emit: rec, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Stop() }()
	eventually(t, func() bool { return rec.status().State == module.Warn }, "warning")
	if msg := rec.status().Message; !strings.Contains(msg, "modules.redis.addr") {
		t.Errorf("hint expected: %q", msg)
	}
}

func TestDetect(t *testing.T) {
	m := New()
	env := services.FakeEnv{Procs: []string{"bash", "redis-server"}}
	if d := m.Detect(context.Background(), env); !d.Found {
		t.Error("process found")
	}
	if d := m.Detect(context.Background(), services.FakeEnv{Procs: []string{"nginx"}}); d.Found {
		t.Error("nothing to find")
	}
}

func TestEveryWidgetHasAnIDAndType(t *testing.T) {
	seen := map[string]bool{}
	for _, w := range New().Widgets() {
		if !strings.HasPrefix(w.ID, "redis.") || seen[w.ID] || w.Type == 0 || w.Title == "" {
			t.Errorf("bad widget %+v", w)
		}
		seen[w.ID] = true
	}
}

func writeFile(p, s string) error { return os.WriteFile(p, []byte(s), 0o600) }

func TestChannelsTable(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	s.mu.Lock()
	s.channels = map[string]int{"orders.new": 4, "chat": 12, "idle": 1}
	s.mu.Unlock()
	_, rec := start(t, s, nil, idChannels)
	eventually(t, func() bool { return rec.last(idChannels) != nil }, "channels")
	td := rec.last(idChannels).(module.TableData)
	if len(td.Rows) != 3 || td.Rows[0][0].Text != "chat" || td.Rows[0][1].Text != "12" || td.Rows[2][0].Text != "idle" {
		t.Errorf("most subscribed first: %+v", td.Rows)
	}
}

func TestPublishRate(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("# Errorstats", "cmdstat_publish:calls=100,usec=1,usec_per_call=0.01,rejected_calls=0,failed_calls=0\n# Errorstats"))
	_, rec := start(t, s, nil, idPublish)
	time.Sleep(100 * time.Millisecond)
	s.setInfo(strings.NewReplacer("calls=100,usec=1", "calls=400,usec=1", "total_commands_processed:1000", "total_commands_processed:1500").Replace(
		infoWith("# Errorstats", "cmdstat_publish:calls=100,usec=1,usec_per_call=0.01,rejected_calls=0,failed_calls=0\n# Errorstats")))
	eventually(t, func() bool { return rec.last(idPublish) != nil }, "publish rate")
	if r := rec.last(idPublish).(module.SparklineData); r.Point < 100 {
		t.Errorf("300 publishes in about half a second: %v", r.Point)
	}
}

func TestStreamsAndGroups(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	last := fmt.Sprintf("%d-0", time.Now().Add(-2*time.Minute).UnixMilli())
	s.mu.Lock()
	s.streams = map[string]string{"jobs": "*8\r\n" + bulk("length") + ":42\r\n" + bulk("last-generated-id") + bulk(last) + bulk("groups") + ":1\r\n" +
		bulk("first-entry") + "*2\r\n" + bulk("1-0") + "*0\r\n"}
	s.groups = map[string]string{"jobs": "*1\r\n*12\r\n" + bulk("name") + bulk("workers") + bulk("consumers") + ":3\r\n" + bulk("pending") + ":2500\r\n" +
		bulk("last-delivered-id") + bulk("40-0") + bulk("entries-read") + ":40\r\n" + bulk("lag") + ":2\r\n"}
	s.mu.Unlock()
	_, rec := start(t, s, nil, idStreams, idConsumers)
	eventually(t, func() bool { return rec.last(idConsumers) != nil }, "streams")
	st := rec.last(idStreams).(module.TableData)
	if st.Rows[0][0].Text != "jobs" || st.Rows[0][1].Text != "42" || st.Rows[0][2].Text != "1" || st.Rows[0][5].Text != "2m 0s ago" {
		t.Errorf("streams = %+v", st.Rows)
	}
	cg := rec.last(idConsumers).(module.TableData)
	if cg.Rows[0][1].Text != "workers" || cg.Rows[0][2].Text != "3" || cg.Rows[0][3].Severity != module.SevWarn || cg.Rows[0][4].Text != "2" {
		t.Errorf("groups = %+v", cg.Rows)
	}
}

func TestMessagesNeedPatterns(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	_, rec := start(t, s, nil, idMessages)
	eventually(t, func() bool { return rec.last(idMessages) != nil }, "hint")
	if l := rec.last(idMessages).(module.LogLine); !strings.Contains(l.Text, "pubsub_patterns") {
		t.Errorf("without patterns the widget says how to choose: %q", l.Text)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.commands {
		if strings.HasPrefix(c, "PSUBSCRIBE") {
			t.Error("must not subscribe unless asked")
		}
	}
}

func TestMessagesFollowChosenPatterns(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	s.mu.Lock()
	s.push = []string{"{\"id\": 7,\n \"total\": 12}", "second"}
	s.mu.Unlock()
	_, rec := start(t, s, module.Config{"pubsub_patterns": []any{"orders.*", "chat"}}, idMessages)
	eventually(t, func() bool { return len(rec.all(idMessages)) >= 3 }, "messages")
	var got []module.LogLine
	for _, d := range rec.all(idMessages) {
		got = append(got, d.(module.LogLine))
	}
	if !strings.Contains(got[0].Text, "orders.*, chat") {
		t.Errorf("says what it watches: %q", got[0].Text)
	}
	if got[1].Source != "orders.new" || got[1].Text != "{\"id\": 7, \"total\": 12}" {
		t.Errorf("channel as source, whitespace folded: %+v", got[1])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	named := false
	for _, c := range s.commands {
		if c == "PSUBSCRIBE orders.* chat" {
			named = true
		}
	}
	if !named {
		t.Errorf("subscribes to every pattern: %v", s.commands)
	}
}

func TestMessagesRedacted(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	s.mu.Lock()
	s.push = []string{"secret-token-123"}
	s.mu.Unlock()
	_, rec := start(t, s, module.Config{"pubsub_patterns": []any{"*"}, "pubsub_redact": true}, idMessages)
	eventually(t, func() bool { return len(rec.all(idMessages)) >= 2 }, "message")
	if l := rec.all(idMessages)[1].(module.LogLine); strings.Contains(l.Text, "secret") || l.Text != "16 bytes" {
		t.Errorf("pubsub_redact shows only the size: %q", l.Text)
	}
}

func TestChannelPicker(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	s.mu.Lock()
	s.push = []string{"orders.new\x00o1", "chat\x00hi", "orders.new\x00o2", "audit\x00a1"}
	s.mu.Unlock()
	m, rec := start(t, s, module.Config{"pubsub_patterns": []any{"*"}}, idMessages)
	eventually(t, func() bool { return len(rec.all(idMessages)) >= 5 }, "all messages")
	eventually(t, func() bool { return len(rec.lastControl().Options) == 4 }, "options")
	st := rec.lastControl()
	if st.Value != "all" || st.Options[0] != "all" || st.Options[1] != "audit" || st.Options[3] != "orders.new" {
		t.Errorf("all, then the channels seen by name: %+v", st)
	}
	m.Control(module.ControlEvent{Widget: idMessages, Control: ctlChannel, Value: "chat"})
	if m.selected() != "chat" {
		t.Fatal("chat selected")
	}
	rec.mu.Lock()
	cleared := len(rec.cleared)
	rec.mu.Unlock()
	if cleared == 0 {
		t.Error("the old lines (other channels) are cleared")
	}
	if st := rec.lastControl(); st.Value != "chat" {
		t.Errorf("the picker shows the choice: %+v", st)
	}
	if l := rec.last(idMessages).(module.LogLine); !strings.Contains(l.Text, "only chat") {
		t.Errorf("says what is shown: %q", l.Text)
	}
	m.Control(module.ControlEvent{Widget: idMessages, Control: ctlChannel, Value: "nonexistent"})
	if m.selected() != "chat" {
		t.Error("a channel never seen cannot be chosen")
	}
	m.Control(module.ControlEvent{Widget: idMessages, Control: ctlChannel, Value: "all"})
	if m.selected() != "all" {
		t.Error("back to all")
	}
}

func TestMessagesOfOtherChannelsAreDropped(t *testing.T) {
	s := newServer(t)
	s.setInfo(infoWith("", ""))
	s.mu.Lock()
	s.push = []string{"chat\x00one", "orders.new\x00two"}
	s.mu.Unlock()
	m, rec := start(t, s, module.Config{"pubsub_patterns": []any{"*"}}, idMessages)
	m.mu.Lock()
	m.sel, m.seen["chat"] = "chat", struct{}{}
	m.mu.Unlock()
	eventually(t, func() bool { return len(rec.lastControl().Options) >= 2 }, "picker")
	time.Sleep(300 * time.Millisecond)
	for _, d := range rec.all(idMessages) {
		if l := d.(module.LogLine); l.Source == "orders.new" {
			t.Errorf("only chat is shown, got %+v", l)
		}
	}
}
