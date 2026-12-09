package rabbitmq

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

const overviewJSON = `{"rabbitmq_version":"3.13.7","erlang_version":"26.2.5","cluster_name":"rabbit@mq","node":"rabbit@mq",
 "object_totals":{"queues":3,"connections":2,"channels":4,"consumers":2,"exchanges":6},
 "queue_totals":{"messages":150,"messages_ready":120,"messages_unacknowledged":30},
 "message_stats":{"publish_details":{"rate":12.5},"deliver_get_details":{"rate":10.0},"ack_details":{"rate":9.5}}}`

const nodesJSON = `[{"name":"rabbit@mq","running":true,"mem_used":4e8,"mem_limit":6.4e9,"mem_alarm":false,"disk_free":8e10,"disk_free_limit":5e7,"disk_free_alarm":true,
 "fd_used":118,"fd_total":1048576,"sockets_used":4,"sockets_total":900000,"proc_used":400,"proc_total":1048576,"uptime":3723000,"partitions":[]}]`

const queuesJSON = `{"items":[
 {"name":"emails","vhost":"/","state":"running","type":"classic","durable":true,"node":"rabbit@mq","policy":"ha","messages":100,"messages_ready":90,"messages_unacknowledged":10,"consumers":0,"memory":2048,"message_stats":{"publish_details":{"rate":3.2}}},
 {"name":"orders","vhost":"/","state":"running","messages":50,"messages_ready":30,"messages_unacknowledged":20,"consumers":2,"memory":1024},
 {"name":"stuck","vhost":"shop","state":"down","messages":0,"messages_ready":0,"messages_unacknowledged":0,"consumers":0,"memory":0}]}`

func apiHandler(w http.ResponseWriter, r *http.Request) {
	if u, p, ok := r.BasicAuth(); !ok || u != "mon" || p != "pw" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.URL.Path == "/api/overview":
		fmt.Fprint(w, overviewJSON)
	case r.URL.Path == "/api/nodes":
		fmt.Fprint(w, nodesJSON)
	case strings.HasPrefix(r.URL.Path, "/api/queues"):
		fmt.Fprint(w, queuesJSON)
	case r.URL.Path == "/api/connections":
		fmt.Fprint(w, `[{"name":"10.0.0.5:5 -> 10.0.0.2:5672","user":"shop","vhost":"/","state":"blocked","channels":2,"peer_host":"10.0.0.5","peer_port":5,"recv_oct_details":{"rate":2048},"send_oct_details":{"rate":0},"client_properties":{"connection_name":"web-1"}}]`)
	case r.URL.Path == "/api/consumers":
		fmt.Fprint(w, `[{"consumer_tag":"ctag-b","prefetch_count":10,"ack_required":true,"active":true,"queue":{"name":"orders","vhost":"/"},"channel_details":{"name":"c1"}},{"consumer_tag":"ctag-a","prefetch_count":0,"ack_required":false,"active":false,"queue":{"name":"emails","vhost":"/"},"channel_details":{"name":"c2"}}]`)
	case r.URL.Path == "/api/exchanges":
		fmt.Fprint(w, `[{"name":"","vhost":"/","type":"direct","message_stats":{"publish_in_details":{"rate":5}}},{"name":"amq.fanout","vhost":"/","type":"fanout"},{"name":"app.events","vhost":"/","type":"topic","message_stats":{"publish_in_details":{"rate":9},"publish_out_details":{"rate":18}}}]`)
	default:
		http.NotFound(w, r)
	}
}

type rec struct {
	module.NopControls
	mu   sync.Mutex
	last map[string]module.WidgetData
	n    map[string]int
	ctl  map[string]module.ControlState
	stat []module.ModuleStatus
}

func newRec() *rec {
	return &rec{last: map[string]module.WidgetData{}, n: map[string]int{}, ctl: map[string]module.ControlState{}}
}
func (r *rec) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last[id] = d
	r.n[id]++
}
func (r *rec) Control(w, c string, s module.ControlState) {
	r.mu.Lock()
	r.ctl[w+"/"+c] = s
	r.mu.Unlock()
}
func (r *rec) Status(s module.ModuleStatus) { r.mu.Lock(); r.stat = append(r.stat, s); r.mu.Unlock() }
func (r *rec) get(id string) (module.WidgetData, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last[id], r.n[id]
}
func (r *rec) lastStatus() module.ModuleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.stat) == 0 {
		return module.ModuleStatus{}
	}
	return r.stat[len(r.stat)-1]
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestPollerWidgets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(apiHandler))
	defer srv.Close()
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	p := &poller{m: m, rt: module.Runtime{Emit: r, Services: svc, Log: module.NopLogger{}}, c: newClient(srv.URL, "mon", "pw", false),
		show: map[string]bool{}, limit: 10}
	for _, id := range apiWidgets {
		p.show[id] = true
	}
	p.tick(context.Background())

	if d, _ := r.get(idPublish); d.(module.SparklineData).Point != 12.5 {
		t.Errorf("%+v", d)
	}
	if d, _ := r.get(idMessages); d.(module.SparklineData).Point != 150 {
		t.Errorf("%+v", d)
	}
	st, _ := r.get(idStats)
	var alarm bool
	for _, kv := range st.(module.StatData).Items {
		if kv.Key == "alarm" && strings.Contains(kv.Value, "disk") && kv.Severity == module.SevError {
			alarm = true
		}
	}
	if !alarm {
		t.Errorf("disk alarm not shown: %+v", st)
	}
	q, _ := r.get(idQueues)
	qt := q.(module.TableData)
	if len(qt.Rows) != 3 || qt.Rows[0][0].Text != "emails" || qt.Rows[0][7].Severity != module.SevWarn || // ready but no consumers
		qt.Rows[2][2].Severity != module.SevError || qt.Rows[0][5].Text != "3.2" {
		t.Errorf("%+v", qt.Rows)
	}
	if g, _ := r.get(idMemory); g.(module.GaugeData).Max != 6.4e9 {
		t.Errorf("%+v", g)
	}
	c, _ := r.get(idConnections)
	if row := c.(module.TableData).Rows[0]; row[0].Text != "web-1" || row[3].Severity != module.SevWarn {
		t.Errorf("%+v", row)
	}
	cs, _ := r.get(idConsumers)
	if rows := cs.(module.TableData).Rows; rows[0][0].Text != "emails" || rows[0][6].Severity != module.SevWarn {
		t.Errorf("%+v", rows)
	}
	ex, _ := r.get(idExchanges)
	if rows := ex.(module.TableData).Rows; len(rows) != 2 || rows[0][0].Text != "app.events" || rows[1][0].Text != "(AMQP default)" {
		t.Errorf("%+v", rows) // idle amq.* is hidden, busiest first
	}
	n, _ := r.get(idNodes)
	if row := n.(module.TableData).Rows[0]; row[2].Text != "1h2m3s" || row[8].Text != "disk" {
		t.Errorf("%+v", row)
	}
	// the picker defaults to the deepest queue and the detail follows it
	if cs := r.ctl[idQueue+"/"+ctlQueue]; cs.Value != "//emails" || len(cs.Options) != 3 {
		t.Errorf("%+v", cs)
	}
	if d, _ := r.get(idQueue); d.(module.StatData).Items[0].Value != "emails" {
		t.Errorf("%+v", d)
	}
	m.Control(module.ControlEvent{Widget: idQueue, Control: ctlQueue, Value: "shop/stuck"})
	p.tick(context.Background())
	if d, _ := r.get(idDepth); !strings.HasPrefix(d.(module.SparklineData).Label, "stuck:") {
		t.Errorf("%+v", d)
	}
}

func TestErrorsAreExplained(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	srv := httptest.NewServer(http.HandlerFunc(apiHandler))
	for _, c := range []struct{ user, want string }{{"bad", "401"}} {
		r := newRec()
		p := &poller{m: New(), rt: module.Runtime{Emit: r, Services: svc, Log: module.NopLogger{}}, c: newClient(srv.URL, c.user, "pw", false),
			show: map[string]bool{idStats: true}, limit: 10}
		p.tick(context.Background())
		if s := r.lastStatus(); s.State != module.Warn || !strings.Contains(s.Message, c.want) {
			t.Errorf("%+v", s)
		}
	}
	url := srv.URL
	srv.Close()
	r := newRec()
	p := &poller{m: New(), rt: module.Runtime{Emit: r, Services: svc, Log: module.NopLogger{}}, c: newClient(url, "mon", "pw", false),
		show: map[string]bool{idStats: true}, limit: 10}
	p.tick(context.Background())
	if s := r.lastStatus(); !strings.Contains(s.Message, "rabbitmq-plugins enable rabbitmq_management") {
		t.Errorf("%+v", s)
	}
}

func TestPlainArrayQueues(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"name":"a","vhost":"/","messages":1}]`)
	}))
	defer srv.Close()
	qs, err := newClient(srv.URL, "u", "p", false).queues(context.Background(), "", 10)
	if err != nil || len(qs) != 1 || qs[0].Name != "a" {
		t.Errorf("%v %+v", err, qs)
	}
}

func TestLogLines(t *testing.T) {
	read := time.Unix(1, 0)
	l := parseLogLine("2026-12-09 10:14:02.123456+02:00 [warning] <0.512.0> memory resource limit alarm set on node rabbit@mq", read)
	if l.Level != module.LevelWarn || l.Text != "memory resource limit alarm set on node rabbit@mq" || l.Time.UTC().Hour() != 8 {
		t.Errorf("%+v", l)
	}
	if l := parseLogLine("2026-12-09 10:14:02.123 [error] boom", read); l.Level != module.LevelError || l.Text != "boom" {
		t.Errorf("%+v", l)
	}
	if l := parseLogLine("  stack trace", read); l.Text != "  stack trace" || !l.Time.Equal(read) {
		t.Errorf("%+v", l)
	}
}

func TestDetect(t *testing.T) {
	d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"rabbitmq-server"}, Files: map[string]string{
		"/etc/rabbitmq/rabbitmq.conf":             "management.tcp.port = 15673\n",
		"/etc/rabbitmq/enabled_plugins":           "[rabbitmq_management].\n",
		"/var/log/rabbitmq/rabbit@mq.log":         "",
		"/var/log/rabbitmq/rabbit@mq_upgrade.log": "",
	}})
	if !d.Found || d.Confidence != 1 || d.Details["url"] != "http://127.0.0.1:15673" || d.Details["log_file"] != "/var/log/rabbitmq/rabbit@mq.log" || d.Hint != "" {
		t.Errorf("%+v", d)
	}
	d = New().Detect(context.Background(), services.FakeEnv{Files: map[string]string{"/etc/rabbitmq/enabled_plugins": "[rabbitmq_shovel].\n"}})
	if d.Confidence != 0.7 || d.Hint != HintManagement || d.Details["url"] != defaultURL {
		t.Errorf("%+v", d)
	}
	if New().Detect(context.Background(), services.FakeEnv{Procs: []string{"beam.smp"}}).Found {
		t.Error("a bare beam.smp is not enough")
	}
}

func TestStartLogAndAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(apiHandler))
	defer srv.Close()
	dir := t.TempDir()
	logp := dir + "/rabbit@mq.log"
	if err := os.WriteFile(logp, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	rt := module.Runtime{
		Config:  module.Config{"url": srv.URL, "username": "mon", "password": "pw", "log_file": logp, "interval": "1s"},
		Widgets: []string{idStats, idQueues, idLog}, Emit: r, Services: svc, Log: module.NopLogger{},
	}
	m := New()
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	eventually(t, "queues", func() bool { _, n := r.get(idQueues); return n > 0 })
	f, _ := os.OpenFile(logp, os.O_APPEND|os.O_WRONLY, 0o600)
	fmt.Fprintln(f, "2026-12-09 10:14:02.1+00:00 [error] <0.1.0> boom")
	f.Close()
	eventually(t, "log line", func() bool {
		d, _ := r.get(idLog)
		l, ok := d.(module.LogLine)
		return ok && l.Text == "boom" && l.Level == module.LevelError
	})
}

func TestStartWithoutLogFileWarns(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	r := newRec()
	m := New()
	if err := m.Start(context.Background(), module.Runtime{Widgets: []string{idLog}, Emit: r, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	if s := r.lastStatus(); s.State != module.Warn || !strings.Contains(s.Message, "log_file") {
		t.Errorf("%+v", s)
	}
}
