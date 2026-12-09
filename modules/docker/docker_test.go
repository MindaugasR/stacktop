package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type recorder struct {
	mu       sync.Mutex
	emits    map[string][]module.WidgetData
	statuses []module.ModuleStatus
	controls map[string]module.ControlState
	cleared  int
}

func newRecorder() *recorder {
	return &recorder{emits: map[string][]module.WidgetData{}, controls: map[string]module.ControlState{}}
}
func (r *recorder) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.emits[id] = append(r.emits[id], d)
}
func (r *recorder) Status(s module.ModuleStatus) {
	r.mu.Lock()
	r.statuses = append(r.statuses, s)
	r.mu.Unlock()
}
func (r *recorder) Control(w, c string, st module.ControlState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.controls[w+"/"+c] = st
}
func (r *recorder) Clear(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleared++
	delete(r.emits, id)
}
func (r *recorder) last(id string) module.WidgetData {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.emits[id]; len(l) > 0 {
		return l[len(l)-1]
	}
	return nil
}
func (r *recorder) count(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.emits[id])
}
func (r *recorder) control(w, c string) module.ControlState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.controls[w+"/"+c]
}
func (r *recorder) lastStatus() module.ModuleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.statuses) == 0 {
		return module.ModuleStatus{Message: "(none)"}
	}
	return r.statuses[len(r.statuses)-1]
}

func eventually(t *testing.T, cond func() bool, what string) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

func fixture(t *testing.T, name string) []byte {
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "docker", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeDocker serves the Engine API on a unix socket.
type fakeDocker struct {
	sock       string
	rmu        sync.Mutex
	reads      map[string]int64 // stats calls per container, drives its CPU counters
	listAll    atomic.Bool      // last /containers/json had all=1
	logStreams atomic.Int64
	logIDs     chan string
	logBody    func(id string) []byte
	srv        *httptest.Server
}

func newFakeDocker(t *testing.T) *fakeDocker {
	f := &fakeDocker{sock: filepath.Join(t.TempDir(), "docker.sock"), logIDs: make(chan string, 16), reads: map[string]int64{}}
	f.logBody = func(string) []byte { return nil }
	all := fixture(t, "containers.json")
	tmpl := string(fixture(t, "stats.json.tmpl"))
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		f.listAll.Store(r.URL.Query().Get("all") == "1")
		if r.URL.Query().Get("all") == "1" {
			w.Write(all)
			return
		}
		// running only: the first, second and fifth entries of the fixture
		w.Write(runningOnly(t, all))
	})
	mux.HandleFunc("/containers/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/stats"):
			id := strings.Split(r.URL.Path, "/")[2]
			f.rmu.Lock()
			f.reads[id]++
			n := f.reads[id]
			f.rmu.Unlock()
			// every reading: +0.5 s of CPU and +10 s of system time, so 20% of one core on 4 cpus
			fmt.Fprintf(w, tmpl, n*500_000_000, n*10_000_000_000)
		case strings.HasSuffix(r.URL.Path, "/json"):
			w.Write([]byte(`{"Config":{"Tty":false}}`))
		case strings.HasSuffix(r.URL.Path, "/logs"):
			id := strings.Split(r.URL.Path, "/")[2]
			f.logStreams.Add(1)
			f.logIDs <- id
			w.WriteHeader(200)
			w.Write(f.logBody(id))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			<-r.Context().Done() // follow: stay open
		default:
			http.NotFound(w, r)
		}
	})
	ln, err := net.Listen("unix", f.sock)
	if err != nil {
		t.Fatal(err)
	}
	f.srv = httptest.NewUnstartedServer(mux)
	f.srv.Listener = ln
	f.srv.Start()
	t.Cleanup(f.srv.Close)
	return f
}

// runningOnly is what the daemon answers without all=1: running and restarting
// containers.
func runningOnly(t *testing.T, all []byte) []byte {
	var items []json.RawMessage
	if err := json.Unmarshal(all, &items); err != nil {
		t.Fatal(err)
	}
	var keep []json.RawMessage
	for _, it := range items {
		var c container
		json.Unmarshal(it, &c)
		if c.State == "running" || c.State == "restarting" {
			keep = append(keep, it)
		}
	}
	out, _ := json.Marshal(keep)
	return out
}

func frame(stream byte, text string) []byte {
	b := make([]byte, 8, 8+len(text))
	b[0] = stream
	binary.BigEndian.PutUint32(b[4:], uint32(len(text)))
	return append(b, text...)
}

func start(t *testing.T, f *fakeDocker, widgets ...string) (*Module, *recorder) {
	svc := services.New(services.Options{})
	t.Cleanup(func() { svc.Close() })
	rec := newRecorder()
	m := New()
	rt := module.Runtime{
		Config:  module.Config{"socket": f.sock, "interval": "500ms"},
		Widgets: widgets, Emit: rec, Services: svc, Log: module.NopLogger{},
	}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Stop() })
	return m, rec
}

func TestDetect(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "run", "docker.sock")
	os.MkdirAll(filepath.Dir(sock), 0o755)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// the candidates are absolute paths, so test through a fake env
	if d := New().Detect(context.Background(), services.FakeEnv{}); d.Found {
		t.Errorf("no socket must not be detected: %+v", d)
	}
	d := New().Detect(context.Background(), services.OSEnv{Root: dir}) // dir/run/docker.sock exists
	if !d.Found || d.Details["socket"] != "/run/docker.sock" {
		t.Errorf("socket not detected: %+v", d)
	}
	if d := New().Detect(context.Background(), services.OSEnv{Root: t.TempDir()}); d.Found {
		t.Errorf("an ordinary file is not a socket: %+v", d)
	}
}

func TestWidgetsAreValid(t *testing.T) {
	ws := New().Widgets()
	if ws[0].Detail[0] != idLogs || len(ws[0].Controls) != 2 || ws[1].Type != module.LogStream {
		t.Errorf("%+v", ws)
	}
}

func TestContainersTable(t *testing.T) {
	f := newFakeDocker(t)
	_, rec := start(t, f, idContainers)
	eventually(t, func() bool { return rec.count(idContainers) >= 2 }, "two polls (CPU needs a baseline)")
	td := rec.last(idContainers).(module.TableData)
	if len(td.Rows) != 3 { // running only by default
		t.Fatalf("%d rows", len(td.Rows))
	}
	names := []string{td.Rows[0][0].Text, td.Rows[1][0].Text, td.Rows[2][0].Text}
	if !slices.Equal(names, []string{"db", "web", "crashy"}) { // running first (equal CPU: by name), then the rest
		t.Errorf("order = %v", names)
	}
	for _, r := range td.Rows {
		switch r[0].Text {
		case "web":
			if r[3].Text != "20.0" || r[4].Text != "200M" || r[5].Text != "19.5" || r[2].Severity != module.SevNone {
				t.Errorf("web: %+v", r)
			}
		case "db":
			if r[2].Severity != module.SevError {
				t.Errorf("unhealthy db: %+v", r[2])
			}
		case "crashy":
			if r[2].Severity != module.SevError || r[3].Text != "-" {
				t.Errorf("restarting: %+v", r)
			}
		}
	}
}

func TestShowStoppedToggle(t *testing.T) {
	f := newFakeDocker(t)
	m, rec := start(t, f, idContainers)
	eventually(t, func() bool { return rec.count(idContainers) >= 1 }, "first poll")
	m.Control(module.ControlEvent{Widget: idContainers, Control: ctlAll, On: true})
	eventually(t, func() bool {
		td, ok := rec.last(idContainers).(module.TableData)
		return ok && len(td.Rows) == 5
	}, "stopped containers listed")
	if !f.listAll.Load() || !rec.control(idContainers, ctlAll).On {
		t.Error("toggle state not published")
	}
	td := rec.last(idContainers).(module.TableData)
	var job, old []module.Cell
	for _, r := range td.Rows {
		switch r[0].Text {
		case "job":
			job = r
		case "old":
			old = r
		}
	}
	if job[2].Severity != module.SevWarn || old[2].Severity != module.SevNone {
		t.Errorf("exit codes: job=%v old=%v", job[2].Severity, old[2].Severity)
	}
}

func TestLogFollowerOnlyWhenVisibleAndSwitchesContainer(t *testing.T) {
	f := newFakeDocker(t)
	f.logBody = func(id string) []byte {
		name := map[string]string{"aaaaaaaaaaaa": "web", "bbbbbbbbbbbb": "db"}[id[:12]]
		ts := "2026-01-02T03:04:05.123456789Z "
		return append(frame(1, ts+"GET /index.html 200\n"), frame(2, ts+"ERROR "+name+" failed\n")...)
	}
	// 1. logs not visible: no stream is opened
	_, rec := start(t, f, idContainers)
	eventually(t, func() bool { return rec.count(idContainers) >= 1 }, "poll")
	time.Sleep(100 * time.Millisecond)
	if f.logStreams.Load() != 0 {
		t.Fatal("the log stream must only open while the log widget is visible")
	}

	// 2. visible: the default (first listed) container is followed
	f2 := newFakeDocker(t)
	f2.logBody = f.logBody
	m, rec2 := start(t, f2, idContainers, idLogs)
	eventually(t, func() bool { return rec2.count(idLogs) >= 2 }, "log lines")
	first := rec2.last(idLogs).(module.LogLine)
	if first.Source != "db" || first.Level != module.LevelError || !strings.Contains(first.Text, "ERROR db failed") ||
		first.Time.Year() != 2026 || strings.Contains(first.Text, "2026-01-02") {
		t.Errorf("%+v", first)
	}
	if st := rec2.control(idContainers, ctlContainer); st.Value != "db" || !slices.Equal(st.Options, []string{"db", "web", "crashy"}) {
		t.Errorf("control = %+v", st)
	}

	// 3. picking another container clears the log and follows that one
	before := rec2.cleared
	m.Control(module.ControlEvent{Widget: idContainers, Control: ctlContainer, Value: "web"})
	eventually(t, func() bool {
		l, ok := rec2.last(idLogs).(module.LogLine)
		return ok && l.Source == "web"
	}, "web log")
	if rec2.cleared <= before {
		t.Error("switching must clear the old container's lines")
	}
	if st := rec2.control(idContainers, ctlContainer); st.Value != "web" {
		t.Errorf("control = %+v", st)
	}
}

func TestReadLogStreamMultiplexedAndTTY(t *testing.T) {
	var got []logLine
	emit := func(l logLine) { got = append(got, l) }
	// a line split across two frames, stdout and stderr interleaved
	data := slices.Concat(
		frame(1, "2026-01-02T03:04:05Z hel"), frame(2, "2026-01-02T03:04:06Z oops\n"), frame(1, "lo\nsecond\n"))
	if err := readLogStream(bytes.NewReader(data), false, emit); err != nil {
		t.Fatal(err)
	}
	// stderr's line is complete first; stdout's "hello" is finished by the third frame
	if len(got) != 3 || got[0].text != "oops" || !got[0].stderr || got[1].text != "hello" || got[1].stderr || got[2].text != "second" {
		t.Fatalf("%+v", got)
	}
	if got[1].at.IsZero() || !got[2].at.IsZero() {
		t.Errorf("timestamps: %v %v", got[1].at, got[2].at)
	}
	got = nil
	if err := readLogStream(strings.NewReader("2026-01-02T03:04:05Z a\nb\n"), true, emit); err != nil || len(got) != 2 || got[1].text != "b" {
		t.Errorf("tty: %+v %v", got, err)
	}
	if err := readLogStream(bytes.NewReader([]byte{9, 0, 0, 0, 0, 0, 0, 5, 'x'}), false, emit); err == nil {
		t.Error("a bad frame header must be an error")
	}
	if err := readLogStream(bytes.NewReader(frame(1, "xyz")[:10]), false, emit); err == nil {
		t.Error("a truncated frame must be an error")
	}
}

func TestPermissionAndMissingSocketGetHints(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	rec := newRecorder()
	m := New()
	err := m.Start(context.Background(), module.Runtime{Config: module.Config{"socket": "/nonexistent/docker.sock", "interval": "500ms"},
		Widgets: []string{idContainers}, Emit: rec, Services: svc, Log: module.NopLogger{}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	eventually(t, func() bool { return rec.lastStatus().State == module.Warn }, "warn status")
	if msg := rec.lastStatus().Message; !strings.Contains(msg, "not found") || !strings.Contains(msg, "Docker running") {
		t.Errorf("message = %q", msg)
	}
	if !strings.Contains(describe("/var/run/docker.sock", os.ErrPermission), "docker group") {
		t.Error("permission hint")
	}
}

func TestCPUAndMemoryMath(t *testing.T) {
	if p := cpuPercent(cpuReading{100, 1000}, cpuReading{300, 1800}, 4); p != 100 { // 200/800*4*100
		t.Errorf("cpu = %v", p)
	}
	if cpuPercent(cpuReading{100, 1000}, cpuReading{100, 1000}, 4) != 0 || cpuPercent(cpuReading{500, 1000}, cpuReading{100, 2000}, 4) != 0 {
		t.Error("no elapsed time / counter reset must give 0")
	}
	var s stats
	s.Memory.Usage, s.Memory.Stats = 1000, map[string]uint64{"inactive_file": 400}
	if memUsage(s) != 600 {
		t.Error("cgroup v2 working set")
	}
	s.Memory.Stats = map[string]uint64{"cache": 5000}
	if memUsage(s) != 1000 { // like `docker stats`: an implausible cache figure is ignored
		t.Error("cache larger than usage must not underflow")
	}
}

func TestStopIsPromptAndIdempotent(t *testing.T) {
	f := newFakeDocker(t)
	f.logBody = func(string) []byte { return frame(1, "x\n") }
	m, rec := start(t, f, idContainers, idLogs)
	eventually(t, func() bool { return rec.count(idLogs) >= 1 }, "log line")
	done := make(chan struct{})
	go func() { m.Stop(); m.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop hangs while a log stream is open")
	}
}

func TestRowOrderIgnoresNoiseBelowTheDisplayedPrecision(t *testing.T) {
	// two containers whose CPU differs only in the second decimal must not
	// swap places from one poll to the next
	f := newFakeDocker(t)
	_, rec := start(t, f, idContainers)
	eventually(t, func() bool { return rec.count(idContainers) >= 3 }, "three polls")
	var orders []string
	rec.mu.Lock()
	for _, d := range rec.emits[idContainers] {
		var names []string
		for _, r := range d.(module.TableData).Rows {
			names = append(names, r[0].Text)
		}
		orders = append(orders, strings.Join(names, ","))
	}
	rec.mu.Unlock()
	for _, o := range orders[1:] {
		if o != orders[1] {
			t.Errorf("order changed between polls: %q", orders)
			break
		}
	}
}
