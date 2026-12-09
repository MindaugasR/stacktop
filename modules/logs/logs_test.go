package logs

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stacktop/stacktop/internal/services"
	"github.com/stacktop/stacktop/pkg/module"
)

func TestDetectLevelFixtures(t *testing.T) {
	f, err := os.Open("../../testdata/logs/levels.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := map[string]module.Level{"ERROR": module.LevelError, "WARN": module.LevelWarn, "INFO": module.LevelInfo,
		"DEBUG": module.LevelDebug, "NONE": module.LevelUnknown}
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "#") || sc.Text() == "" {
			continue
		}
		lvl, line, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			t.Fatalf("bad fixture line %q", sc.Text())
		}
		n++
		if got := DetectLevel(line); got != want[lvl] {
			t.Errorf("%q: got %v, want %s", line, got, lvl)
		}
	}
	if n < 10 {
		t.Errorf("only %d fixture lines", n)
	}
}

func TestDetect(t *testing.T) {
	env := services.FakeEnv{Files: map[string]string{
		"/var/log/syslog":                               "x",
		"/var/log/messages":                             "x", // only the first system log is used
		"/var/www/shop/storage/logs/laravel.log":        "x",
		"/var/www/blog/wp-content/debug.log":            "x",
		"/var/www/app/current/storage/logs/laravel.log": "x",
		"/var/www/shop/storage/logs/other.log":          "x",
	}}
	d := New().Detect(context.Background(), env)
	if !d.Found {
		t.Fatal("logs is always found")
	}
	got := splitLines(d.Details["auto_sources"])
	want := []string{"/var/log/syslog", "/var/www/shop/storage/logs/laravel.log",
		"/var/www/app/current/storage/logs/laravel.log", "/var/www/blog/wp-content/debug.log"}
	if !reflect.DeepEqual(sorted(got), sorted(want)) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	if d.Hint != "" {
		t.Errorf("unexpected hint %q", d.Hint)
	}

	bare := New().Detect(context.Background(), services.FakeEnv{})
	if !bare.Found || bare.Hint == "" || bare.Details["auto_sources"] != "" {
		t.Errorf("bare server: %+v", bare)
	}
	rhel := New().Detect(context.Background(), services.FakeEnv{Files: map[string]string{"/var/log/messages": "x"}})
	if rhel.Details["auto_sources"] != "/var/log/messages" {
		t.Errorf("rhel: %+v", rhel)
	}
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestResolveSources(t *testing.T) {
	detected := map[string]any{"nginx": map[string]any{"error_log": "/var/log/nginx/error.log", "access_log": "/var/log/nginx/access.log"}}
	cases := []struct {
		name string
		cfg  module.Config
		want []string
	}{
		{"auto only", module.Config{"auto_sources": "/a\n/b"}, []string{"/a", "/b"}},
		{"explicit replaces auto", module.Config{"auto_sources": "/a", "sources": []any{"/x"}}, []string{"/x"}},
		{"auto keyword plus extra", module.Config{"auto_sources": "/a", "sources": []any{"auto", "/x", "/a"}}, []string{"/a", "/x"}},
		{"module reference alias", module.Config{"sources": []any{"nginx.error"}, "detected": detected}, []string{"/var/log/nginx/error.log"}},
		{"module reference exact key", module.Config{"sources": []any{"nginx.access_log"}, "detected": detected}, []string{"/var/log/nginx/access.log"}},
		{"unknown reference ignored", module.Config{"sources": []any{"mysql.slow", "/x"}, "detected": detected}, []string{"/x"}},
		{"nothing", module.Config{}, nil},
	}
	for _, c := range cases {
		if got := resolveSources(c.cfg); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

type rec struct {
	mu    sync.Mutex
	lines []module.LogLine
	stat  []module.ModuleStatus
}

func (r *rec) Emit(_ string, d module.WidgetData) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, d.(module.LogLine))
}
func (r *rec) Status(s module.ModuleStatus) { r.mu.Lock(); r.stat = append(r.stat, s); r.mu.Unlock() }
func (r *rec) snapshot() ([]module.LogLine, []module.ModuleStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]module.LogLine(nil), r.lines...), append([]module.ModuleStatus(nil), r.stat...)
}

func appendTo(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(s)
}

func waitLines(t *testing.T, r *rec, n int) []module.LogLine {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		l, _ := r.snapshot()
		if len(l) >= n {
			return l
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d lines, want %d: %+v", len(l), n, l)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStartFollowsFilesAndEmitsLines(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "laravel.log"), filepath.Join(dir, "syslog")
	appendTo(t, a, "old\n")
	appendTo(t, b, "old\n")
	svc := services.New(services.Options{})
	defer svc.Close()
	r := &rec{}
	m := New()
	rt := module.Runtime{Config: module.Config{"sources": []any{a, b}}, Widgets: []string{"logs.stream"}, Emit: r, Services: svc, Log: module.NopLogger{}}
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), rt); err == nil {
		t.Error("double Start must fail")
	}
	appendTo(t, a, "[2026-01-02 03:04:05] production.ERROR: boom\n")
	appendTo(t, b, "Jan  2 sshd: plain message\n")
	lines := waitLines(t, r, 2)
	byText := map[string]module.LogLine{}
	for _, l := range lines {
		byText[l.Text] = l
	}
	if l := byText["[2026-01-02 03:04:05] production.ERROR: boom"]; l.Level != module.LevelError || l.Source != "laravel.log" || l.Time.IsZero() {
		t.Errorf("%+v", l)
	}
	if l := byText["Jan  2 sshd: plain message"]; l.Level != module.LevelUnknown || l.Source != "syslog" {
		t.Errorf("%+v", l)
	}
	_, st := r.snapshot()
	if len(st) == 0 || st[len(st)-1].State != module.OK {
		t.Errorf("status %+v", st)
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), rt); err != nil { // restartable
		t.Fatal(err)
	}
	m.Stop()
}

func TestStartReportsUnreadableSourcesAsWarn(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.log")
	appendTo(t, good, "x\n")
	svc := services.New(services.Options{})
	defer svc.Close()
	r := &rec{}
	rt := module.Runtime{
		Config:  module.Config{"sources": []any{good, "/nonexistent-dir-xyz/missing.log"}},
		Widgets: []string{"logs.stream"}, Emit: r, Services: svc, Log: module.NopLogger{},
	}
	m := New()
	if err := m.Start(context.Background(), rt); err != nil {
		t.Fatalf("an unreadable source must not fail Start: %v", err)
	}
	defer m.Stop()
	_, st := r.snapshot()
	if len(st) == 0 || st[0].State != module.Warn || !strings.Contains(st[0].Message, "1 of 2") || !strings.Contains(st[0].Message, "missing.log") {
		t.Errorf("status %+v", st)
	}
}

func TestStartWithoutSourcesWarns(t *testing.T) {
	r := &rec{}
	svc := services.New(services.Options{})
	defer svc.Close()
	m := New()
	if err := m.Start(context.Background(), module.Runtime{Config: module.Config{}, Emit: r, Services: svc}); err != nil {
		t.Fatal(err)
	}
	_, st := r.snapshot()
	if len(st) != 1 || st[0].State != module.Warn {
		t.Errorf("%+v", st)
	}
	m.Stop() // Stop without a running collector must be harmless
}

func TestStopCancelsViaContext(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	appendTo(t, p, "x\n")
	svc := services.New(services.Options{})
	defer svc.Close()
	ctx, cancel := context.WithCancel(context.Background())
	m := New()
	rt := module.Runtime{Config: module.Config{"sources": []any{p}}, Emit: &rec{}, Services: svc}
	if err := m.Start(ctx, rt); err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan struct{})
	go func() { m.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop hung after ctx cancel")
	}
}

func TestDescribe(t *testing.T) {
	if s := describe("/x", os.ErrPermission); !strings.Contains(s, "adm group") {
		t.Error(s)
	}
	if s := describe("/x", os.ErrNotExist); !strings.Contains(s, "not found") {
		t.Error(s)
	}
}
