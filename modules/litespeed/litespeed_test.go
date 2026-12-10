package litespeed

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func TestMain(m *testing.M) {
	time.Local = time.UTC
	os.Exit(m.Run())
}

func TestWidgetSpecs(t *testing.T) {
	seen := map[string]bool{}
	for _, w := range New().Widgets() {
		if !strings.HasPrefix(w.ID, "litespeed.") || w.Title == "" || w.Type == 0 || seen[w.ID] {
			t.Errorf("%+v", w)
		}
		seen[w.ID] = true
	}
	if !seen["litespeed.flow"] {
		t.Error("the traffic map feeder is missing")
	}
}

func TestDetect(t *testing.T) {
	d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"litespeed"}, Files: map[string]string{
		"/usr/local/lsws/conf/httpd_config.conf": "", "/usr/local/lsws/logs/access.log": "", "/usr/local/lsws/logs/error.log": "",
	}})
	if !d.Found || d.Confidence != 1 || d.Details["access_log"] != "/usr/local/lsws/logs/access.log" || d.Details["error_log"] != "/usr/local/lsws/logs/error.log" {
		t.Errorf("%+v", d)
	}
	if d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"sshd"}}); d.Found {
		t.Error("litespeed is not installed")
	}
	if d := New().Detect(context.Background(), services.FakeEnv{Procs: []string{"openlitespeed"}}); !d.Found || !strings.Contains(d.Hint, "access log not found") {
		t.Errorf("a running server without a log should say where to look: %+v", d)
	}
}

func TestErrorLevels(t *testing.T) {
	for line, want := range map[string]module.Level{
		"2026-12-10 10:14:02.1 [ERROR] [1.2.3.4:5] boom": module.LevelError,
		"2026-12-10 10:14:02.1 [WARN] [*] slow":          module.LevelWarn,
		"2026-12-10 10:14:02.1 [NOTICE] [*] restarted":   module.LevelWarn,
		"2026-12-10 10:14:02.1 [INFO] [*] ready":         module.LevelInfo,
		"no brackets at all":                             module.LevelInfo,
	} {
		if got := parseErrorLine(module.Line{Text: line}).Level; got != want {
			t.Errorf("%q: %v want %v", line, got, want)
		}
	}
}

type recorder struct {
	module.NopControls
	mu    sync.Mutex
	last  map[string]module.WidgetData
	stats []module.ModuleStatus
}

func (r *recorder) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	r.last[id] = d
	r.mu.Unlock()
}
func (r *recorder) Status(s module.ModuleStatus) {
	r.mu.Lock()
	r.stats = append(r.stats, s)
	r.mu.Unlock()
}
func (r *recorder) get(id string) module.WidgetData {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last[id]
}

func TestStartFeedsTheTrafficMap(t *testing.T) {
	dir := t.TempDir()
	acc := filepath.Join(dir, "access.log")
	if err := os.WriteFile(acc, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	svc := services.New(services.Options{})
	defer svc.Close()
	r := &recorder{last: map[string]module.WidgetData{}}
	m := New()
	m.tickEvery = 20 * time.Millisecond
	rt := module.Runtime{Config: module.Config{"access_log": acc, "error_log": filepath.Join(dir, "none.log")}, Emit: r, Services: svc, Log: module.NopLogger{},
		Widgets: []string{"litespeed.status", "litespeed.flow", "litespeed.traffic"}}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Stop() }()
	f, err := os.OpenFile(acc, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	now := time.Now().Format("02/Jan/2006:15:04:05 -0700")
	for i := 0; i < 20; i++ {
		code := 200
		if i < 2 {
			code = 500
		}
		line := "1.2.3.4 - - [" + now + `] "GET /index.php HTTP/1.1" ` + map[int]string{200: "200", 500: "500"}[code] + ` 512 "-" "curl"` + "\n"
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if d, ok := r.get("litespeed.flow").(module.FlowData); ok {
			for _, n := range d.Nodes {
				if n.ID == "litespeed" && n.Rate > 0 && len(n.Outcomes) > 0 {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no traffic on the map: %+v", r.get("litespeed.flow"))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
