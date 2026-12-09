package kafka

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// fakeBroker speaks just enough of the protocol for one single-broker cluster
// with topic "orders" (2 partitions) and group "billing".
type fakeBroker struct {
	ln      net.Listener
	mu      sync.Mutex
	end     [2]int64
	calls   map[int16]int
	isr1    []int32 // in-sync replicas of orders/1
	version map[int16][2]int16
}

func newFake(t *testing.T) *fakeBroker {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeBroker{ln: ln, end: [2]int64{100, 50}, calls: map[int16]int{}, isr1: []int32{1}}
	f.version = map[int16][2]int16{}
	for api, v := range wantVersions {
		f.version[api] = [2]int16{v, v}
	}
	go f.serve()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeBroker) addr() string { return f.ln.Addr().String() }

func (f *fakeBroker) serve() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.handle(c)
	}
}

func (f *fakeBroker) handle(c net.Conn) {
	defer c.Close()
	for {
		var szb [4]byte
		if _, err := io.ReadFull(c, szb[:]); err != nil {
			return
		}
		req := make([]byte, binary.BigEndian.Uint32(szb[:]))
		if _, err := io.ReadFull(c, req); err != nil {
			return
		}
		d := &dec{b: req}
		api, _, corr := d.i16(), d.i16(), d.i32()
		d.str() // client id
		f.mu.Lock()
		f.calls[api]++
		body := f.respond(api, d)
		f.mu.Unlock()
		var out enc
		out.i32(corr)
		out.b = append(out.b, body...)
		frame := binary.BigEndian.AppendUint32(nil, uint32(len(out.b)))
		if _, err := c.Write(append(frame, out.b...)); err != nil {
			return
		}
	}
}

func (f *fakeBroker) respond(api int16, d *dec) []byte {
	var e enc
	host, portStr, _ := net.SplitHostPort(f.addr())
	port := int32(0)
	for _, ch := range portStr {
		port = port*10 + int32(ch-'0')
	}
	switch api {
	case apiVersions:
		e.i16(0)
		e.i32(int32(len(f.version)))
		for k, v := range f.version {
			e.i16(k)
			e.i16(v[0])
			e.i16(v[1])
		}
	case apiMetadata:
		e.i32(0) // throttle
		e.i32(1)
		e.i32(1)
		e.str(host)
		e.i32(port)
		e.nullStr()
		e.str("cluster-x")
		e.i32(1) // controller
		e.i32(2) // topics: orders and the internal one
		for _, name := range []string{"orders", "__consumer_offsets"} {
			e.i16(0)
			e.str(name)
			if name == "orders" {
				e.i8(0)
			} else {
				e.i8(1)
			}
			e.i32(2)
			for p := int32(0); p < 2; p++ {
				e.i16(0)
				e.i32(p)
				e.i32(1)
				e.i32(2) // replicas 1,2
				e.i32(1)
				e.i32(2)
				isr := []int32{1, 2}
				if name == "orders" && p == 1 {
					isr = f.isr1
				}
				e.i32(int32(len(isr)))
				for _, r := range isr {
					e.i32(r)
				}
			}
		}
	case apiListOffsets:
		d.i32() // replica
		var topics []string
		var parts [][]int32
		var tss [][]int64
		for i, n := 0, d.arr(); i < n; i++ {
			topics = append(topics, d.str())
			var ps []int32
			var ts []int64
			for j, pn := 0, d.arr(); j < pn; j++ {
				ps = append(ps, d.i32())
				ts = append(ts, d.i64())
			}
			parts, tss = append(parts, ps), append(tss, ts)
		}
		e.i32(int32(len(topics)))
		for i, t := range topics {
			e.str(t)
			e.i32(int32(len(parts[i])))
			for j, p := range parts[i] {
				e.i32(p)
				e.i16(0)
				e.i64(-1)
				if tss[i][j] == -2 {
					e.i64(10)
				} else {
					e.i64(f.end[p])
				}
			}
		}
	case apiListGroups:
		e.i32(0)
		e.i16(0)
		e.i32(1)
		e.str("billing")
		e.str("consumer")
	case apiFindCoordinator:
		e.i32(0)
		e.i16(0)
		e.nullStr()
		e.i32(1)
		e.str(host)
		e.i32(port)
	case apiDescribeGroups:
		e.i32(0)
		e.i32(1)
		e.i16(0)
		e.str("billing")
		e.str("Stable")
		e.str("consumer")
		e.str("range")
		e.i32(2)
		for _, m := range []string{"m1", "m2"} {
			e.str(m)
			e.str("client-" + m)
			e.str("/10.0.0.1")
			e.i32(3) // metadata bytes
			e.b = append(e.b, 1, 2, 3)
			e.i32(0) // assignment bytes
		}
	case apiOffsetFetch:
		e.i32(0)
		e.i32(1)
		e.str("orders")
		e.i32(3)
		for p, off := range map[int32]int64{0: 90, 1: 50, 2: -1} { // partition 2 has no commit
			e.i32(p)
			e.i64(off)
			e.nullStr()
			e.i16(0)
		}
		e.i16(0)
	}
	return e.b
}

type rec struct {
	module.NopControls
	mu   sync.Mutex
	last map[string]module.WidgetData
	ctl  map[string]module.ControlState
	stat []module.ModuleStatus
}

func newRec() *rec {
	return &rec{last: map[string]module.WidgetData{}, ctl: map[string]module.ControlState{}}
}
func (r *rec) Emit(id string, d module.WidgetData) { r.mu.Lock(); r.last[id] = d; r.mu.Unlock() }
func (r *rec) Control(w, c string, s module.ControlState) {
	r.mu.Lock()
	r.ctl[w+"/"+c] = s
	r.mu.Unlock()
}
func (r *rec) Status(s module.ModuleStatus) { r.mu.Lock(); r.stat = append(r.stat, s); r.mu.Unlock() }
func (r *rec) get(id string) module.WidgetData {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last[id]
}

func newPoller(t *testing.T, f *fakeBroker, clk *services.FakeClock) (*poller, *rec) {
	t.Helper()
	svc := services.New(services.Options{Clock: clk})
	t.Cleanup(func() { svc.Close() })
	r := newRec()
	p := &poller{m: New(), rt: module.Runtime{Emit: r, Services: svc, Log: module.NopLogger{}}, boot: []string{f.addr()},
		limit: 30, groupLimit: 50, show: map[string]bool{}, conns: map[string]*conn{}, prevEnd: map[tp]int64{}, prevCommit: map[tp]int64{}}
	for _, id := range allWidgets {
		p.show[id] = true
	}
	t.Cleanup(func() {
		for _, c := range p.conns {
			c.close()
		}
	})
	return p, r
}

func TestPollerAgainstFakeBroker(t *testing.T) {
	f := newFake(t)
	clk := &services.FakeClock{T: time.Unix(1_700_000_000, 0)}
	p, r := newPoller(t, f, clk)
	ctx := context.Background()
	p.tick(ctx)
	f.mu.Lock()
	f.end = [2]int64{300, 150} // +200 and +100 in 10s
	f.mu.Unlock()
	clk.T = clk.T.Add(10 * time.Second)
	p.tick(ctx)

	if d := r.get(idIn).(module.SparklineData); d.Point != 30 {
		t.Errorf("in rate %+v", d)
	}
	st := r.get(idStats).(module.StatData)
	got := map[string]module.KV{}
	for _, kv := range st.Items {
		got[kv.Key] = kv
	}
	if got["cluster"].Value != "cluster-x" || got["topics"].Value != "1" || got["partitions"].Value != "2" ||
		got["under-replicated"].Value != "1" || got["under-replicated"].Severity != module.SevWarn || got["groups"].Value != "1" {
		t.Errorf("%+v", got)
	}
	// committed 90/50 against ends 300/150: lag 210 + 100; partition 2 has no commit and no end
	if got["total lag"].Value != "310" {
		t.Errorf("total lag %+v", got["total lag"])
	}
	groups := r.get(idGroups).(module.TableData)
	if row := groups.Rows[0]; row[0].Text != "billing" || row[1].Text != "Stable" || row[2].Text != "2" || row[3].Text != "orders" || row[4].Text != "310" {
		t.Errorf("%+v", row)
	}
	lag := r.get(idLag).(module.TableData)
	if len(lag.Rows) != 2 || lag.Rows[0][2].Text != "0" || lag.Rows[0][5].Text != "210" {
		t.Errorf("%+v", lag.Rows)
	}
	topics := r.get(idTopics).(module.TableData)
	if len(topics.Rows) != 1 { // the internal topic is hidden
		t.Fatalf("%+v", topics.Rows)
	}
	if row := topics.Rows[0]; row[0].Text != "orders" || row[2].Text != "2" || row[3].Text != "430" || row[4].Text != "30.0" || row[5].Text != "1" {
		t.Errorf("%+v", row) // (300-10)+(150-10) = 430 messages kept
	}
	probs := r.get(idProblems).(module.TableData)
	if len(probs.Rows) != 1 || probs.Rows[0][1].Text != "1" || probs.Rows[0][5].Text != "under-replicated" {
		t.Errorf("%+v", probs.Rows)
	}
	br := r.get(idBrokers).(module.TableData)
	if row := br.Rows[0]; row[0].Text != "1" || row[3].Text != "controller" || row[4].Text != "2" {
		t.Errorf("%+v", row)
	}
	if c := r.ctl[idPartitions+"/"+ctlTopic]; c.Value != "orders" || len(c.Options) != 1 {
		t.Errorf("%+v", c)
	}
	if pt := r.get(idPartitions).(module.TableData); len(pt.Rows) != 2 || pt.Rows[1][6].Text != "140" {
		t.Errorf("%+v", pt.Rows)
	}
	if d := r.get(idLagTotal).(module.SparklineData); d.Point != 310 {
		t.Errorf("%+v", d)
	}

	// a partition without a leader is an error
	f.mu.Lock()
	f.isr1 = []int32{1, 2}
	f.mu.Unlock()
	p.tick(ctx)
	if probs := r.get(idProblems).(module.TableData); len(probs.Rows) != 0 {
		t.Errorf("recovered cluster still reports problems: %+v", probs.Rows)
	}
}

func TestTopicFilterAndInternal(t *testing.T) {
	f := newFake(t)
	p, r := newPoller(t, f, &services.FakeClock{T: time.Unix(1, 0)})
	p.internal = true
	p.tick(context.Background())
	if tb := r.get(idTopics).(module.TableData); len(tb.Rows) != 2 {
		t.Errorf("show_internal: %+v", tb.Rows)
	}
	p, r = newPoller(t, f, &services.FakeClock{T: time.Unix(1, 0)})
	p.topics = []string{"ord*"}
	p.tick(context.Background())
	if tb := r.get(idTopics).(module.TableData); len(tb.Rows) != 1 || tb.Rows[0][0].Text != "orders" {
		t.Errorf("%+v", tb.Rows)
	}
}

func TestUnsupportedVersionAndErrors(t *testing.T) {
	f := newFake(t)
	f.mu.Lock()
	f.version[apiOffsetFetch] = [2]int16{5, 7}
	f.mu.Unlock()
	p, r := newPoller(t, f, &services.FakeClock{T: time.Unix(1, 0)})
	p.tick(context.Background())
	if len(r.stat) != 1 || !strings.Contains(r.stat[0].Message, "OffsetFetch v3") {
		t.Errorf("%+v", r.stat)
	}

	// nothing listens
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	p2, r2 := newPoller(t, f, &services.FakeClock{T: time.Unix(1, 0)})
	p2.boot = []string{addr}
	p2.tick(context.Background())
	if len(r2.stat) != 1 || !strings.Contains(r2.stat[0].Message, "cannot reach Kafka") {
		t.Errorf("%+v", r2.stat)
	}

	// not a Kafka port: garbage with a huge "size"
	bad, _ := net.Listen("tcp", "127.0.0.1:0")
	defer bad.Close()
	go func() {
		c, err := bad.Accept()
		if err == nil {
			c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n")) //nolint:errcheck
			c.Close()
		}
	}()
	c, err := dial(context.Background(), bad.Addr().String(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if err := c.checkVersions(context.Background()); err == nil {
		t.Error("an HTTP server is not Kafka")
	}
}

func TestDecoderBounds(t *testing.T) {
	d := &dec{b: []byte{0, 0, 0xff, 0xff}}
	if n := d.arr(); n != 0 || d.err == nil { // claims 65535 entries in 0 bytes
		t.Errorf("n=%d err=%v", n, d.err)
	}
	d = &dec{b: []byte{0xff, 0xff, 0xff, 0xff}}
	if n := d.arr(); n != 0 || d.err != nil { // null array
		t.Errorf("n=%d err=%v", n, d.err)
	}
	d = &dec{b: []byte{0, 5, 'a'}}
	if d.str(); d.err == nil {
		t.Error("short string must fail")
	}
}

func TestListenerFromProperties(t *testing.T) {
	for _, c := range []struct{ in, addr, scheme string }{
		{"listeners=PLAINTEXT://:9092,CONTROLLER://:9093\n", "127.0.0.1:9092", "PLAINTEXT"},
		{"listeners=PLAINTEXT://0.0.0.0:9092\nadvertised.listeners=PLAINTEXT://kafka-1.internal:19092\n", "kafka-1.internal:19092", "PLAINTEXT"},
		{"listeners=CONTROLLER://:9093,SASL_SSL://0.0.0.0:9094\n", "127.0.0.1:9094", "SASL_SSL"},
		{"# nothing\n", "", ""},
	} {
		if a, s := listenerFromProperties(c.in); a != c.addr || s != c.scheme {
			t.Errorf("%q -> %q %q", c.in, a, s)
		}
	}
}

func TestDetect(t *testing.T) {
	m := New()
	d := m.Detect(context.Background(), services.FakeEnv{Procs: []string{"java"}, Files: map[string]string{
		"/opt/kafka/config/server.properties": "listeners=PLAINTEXT://:9092\n"}})
	if !d.Found || d.Confidence != 1 || d.Details["brokers"] != "127.0.0.1:9092" || d.Hint != "" {
		t.Errorf("%+v", d)
	}
	d = m.Detect(context.Background(), services.FakeEnv{Files: map[string]string{"/etc/kafka/server.properties": "listeners=SASL_PLAINTEXT://:9092\n"}})
	if d.Confidence != 0.7 || !strings.Contains(d.Hint, "SASL") {
		t.Errorf("%+v", d)
	}
	d = m.Detect(context.Background(), services.FakeEnv{Files: map[string]string{"/etc/kafka/server.properties": "listeners=SSL://:9093\n"}})
	if d.Details["tls"] != "true" {
		t.Errorf("%+v", d)
	}
	if m.Detect(context.Background(), services.FakeEnv{Procs: []string{"java"}}).Found {
		t.Error("a bare java process is not Kafka")
	}
	if !m.Detect(context.Background(), services.FakeEnv{Procs: []string{"redpanda"}}).Found {
		t.Error("redpanda speaks the Kafka protocol")
	}
}

func TestStartStop(t *testing.T) {
	f := newFake(t)
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{Config: module.Config{"brokers": []any{f.addr()}, "interval": "1s"}, Widgets: []string{idStats, idTopics}, Emit: r, Services: svc, Log: module.NopLogger{}}
	m := New()
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && r.get(idTopics) == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if r.get(idTopics) == nil {
		t.Fatal("no topics emitted")
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err) // restartable
	}
	_ = m.Stop()
}
