package systemd

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

type recorder struct {
	mu       sync.Mutex
	emits    map[string][]module.WidgetData
	statuses []module.ModuleStatus
	controls map[string]module.ControlState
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
func (r *recorder) Clear(string) {}
func (r *recorder) last(id string) module.WidgetData {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.emits[id]; len(l) > 0 {
		return l[len(l)-1]
	}
	return nil
}
func (r *recorder) control(w, c string) module.ControlState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.controls[w+"/"+c]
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
	for end := time.Now().Add(3 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

type fakeMgr struct {
	mu    sync.Mutex
	units []unit
	props map[string]map[string]any
	err   error
	calls int
}

func (f *fakeMgr) ListUnits(context.Context) ([]unit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return slices.Clone(f.units), f.err
}
func (f *fakeMgr) UnitProps(_ context.Context, u unit) (map[string]any, error) {
	return f.props[u.Name], nil
}
func (f *fakeMgr) Close() {}

func (f *fakeMgr) set(units []unit) { f.mu.Lock(); f.units = units; f.mu.Unlock() }

func sampleUnits() []unit {
	u := func(name, desc, load, active, sub string) unit {
		return unit{Name: name, Description: desc, Load: load, Active: active, Sub: sub, Path: dbus.ObjectPath("/unit/" + strings.ReplaceAll(name, ".", "_"))}
	}
	return []unit{
		u("nginx.service", "A high performance web server", "loaded", "active", "running"),
		u("mysql.service", "MySQL Server", "loaded", "active", "running"),
		u("backup.service", "Nightly backup", "loaded", "failed", "failed"),
		u("cron.service", "Regular background program", "loaded", "active", "running"),
		u("apt-daily.service", "Daily apt", "loaded", "inactive", "dead"),
		u("php8.1-fpm.service", "PHP FastCGI", "loaded", "activating", "start"),
		u("sshd.socket", "OpenSSH socket", "loaded", "failed", "failed"),
	}
}

func startModule(t *testing.T, f *fakeMgr, cfg module.Config, widgets ...string) (*Module, *recorder) {
	svc := services.New(services.Options{})
	t.Cleanup(func() { svc.Close() })
	rec := newRecorder()
	m := New()
	m.dial = func() (manager, error) { return f, nil }
	if cfg == nil {
		cfg = module.Config{}
	}
	cfg["interval"] = "1s"
	if err := m.Start(context.Background(), module.Runtime{Config: cfg, Widgets: widgets, Emit: rec, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Stop() })
	return m, rec
}

func names(td module.TableData) []string {
	var out []string
	for _, r := range td.Rows {
		out = append(out, r[0].Text)
	}
	return out
}

func TestDetect(t *testing.T) {
	d := New().Detect(context.Background(), services.FakeEnv{Files: map[string]string{"/run/systemd/system/default.target": ""}})
	if !d.Found {
		t.Errorf("%+v", d)
	}
	if d := New().Detect(context.Background(), services.FakeEnv{}); d.Found {
		t.Errorf("no systemd: %+v", d)
	}
}

func TestSelectUnitsFailedAndWatched(t *testing.T) {
	got := selectUnits(sampleUnits(), []string{"nginx.service", "apt-daily.service", "ghost.service"}, false)
	var n []string
	for _, u := range got {
		n = append(n, u.Name)
	}
	// errors first (failed), then warnings (watched but inactive, unknown), then ok
	want := []string{"backup.service", "sshd.socket", "apt-daily.service", "ghost.service", "nginx.service"}
	if !slices.Equal(n, want) {
		t.Errorf("got %v, want %v", n, want)
	}
	if got[3].Description != "not found" {
		t.Errorf("an unknown watched unit must be shown as such: %+v", got[3])
	}
	all := selectUnits(sampleUnits(), nil, true)
	var an []string
	for _, u := range all {
		an = append(an, u.Name)
	}
	if slices.Contains(an, "apt-daily.service") || !slices.Contains(an, "cron.service") || !slices.Contains(an, "php8.1-fpm.service") {
		t.Errorf("show all lists running and starting services, not inactive ones: %v", an)
	}
	if an[0] != "backup.service" {
		t.Errorf("failed first: %v", an)
	}
}

func TestTableAndStatus(t *testing.T) {
	f := &fakeMgr{units: sampleUnits()}
	_, rec := startModule(t, f, module.Config{"watch": []any{"nginx", "mysql"}}, idServices)
	eventually(t, func() bool { return rec.last(idServices) != nil }, "table")
	td := rec.last(idServices).(module.TableData)
	if got := names(td); !slices.Equal(got, []string{"backup.service", "sshd.socket", "mysql.service", "nginx.service"}) {
		t.Errorf("rows = %v", got)
	}
	if td.Rows[0][0].Severity != module.SevError || td.Rows[0][1].Text != "failed (failed)" || td.Rows[2][0].Severity != module.SevNone {
		t.Errorf("%+v", td.Rows)
	}
	eventually(t, func() bool { return rec.status().State == module.Warn }, "warn status for failed units")
	if msg := rec.status().Message; msg != "2 failed, 0 not running" {
		t.Errorf("status = %q", msg)
	}

	// everything is fixed: the header goes back to OK
	f.set([]unit{{Name: "nginx.service", Load: "loaded", Active: "active", Sub: "running"}, {Name: "mysql.service", Load: "loaded", Active: "active", Sub: "running"}})
	eventually(t, func() bool { return rec.status().State == module.OK }, "ok status")
	if msg := rec.status().Message; msg != "ok" {
		t.Errorf("status = %q", msg)
	}
}

func TestControlsAndUnitProperties(t *testing.T) {
	f := &fakeMgr{units: sampleUnits(), props: map[string]map[string]any{
		"backup.service": {"Description": "Nightly backup job", "MainPID": uint32(0), "Result": "exit-code", "NRestarts": uint32(3),
			"FragmentPath": "/etc/systemd/system/backup.service", "MemoryCurrent": uint64(math.MaxUint64), "TasksCurrent": uint64(0)},
		"nginx.service": {"MainPID": uint32(812), "MemoryCurrent": uint64(52428800), "TasksCurrent": uint64(5),
			"CPUUsageNSec": uint64(2_500_000_000), "Result": "success",
			"ActiveEnterTimestamp": uint64(time.Now().Add(-49 * time.Hour).UnixMicro())},
	}}
	m, rec := startModule(t, f, module.Config{"watch": []any{"nginx"}}, idServices, idUnit)
	eventually(t, func() bool { return rec.last(idUnit) != nil }, "unit panel")
	if st := rec.control(idServices, ctlUnit); st.Value != "backup.service" || !slices.Equal(st.Options, []string{"backup.service", "sshd.socket", "nginx.service"}) {
		t.Errorf("control = %+v", st)
	}
	kv := map[string]module.KV{}
	for _, i := range rec.last(idUnit).(module.StatData).Items {
		kv[i.Key] = i
	}
	if kv["description"].Value != "Nightly backup job" || kv["result"].Severity != module.SevError || kv["restarts"].Severity != module.SevWarn ||
		kv["state"].Severity != module.SevError || kv["file"].Value != "/etc/systemd/system/backup.service" {
		t.Errorf("%+v", kv)
	}
	if _, ok := kv["memory"]; ok {
		t.Error("an unset (all ones) memory value must not be shown")
	}
	if _, ok := kv["main pid"]; ok {
		t.Error("pid 0 means not running")
	}

	m.Control(module.ControlEvent{Widget: idServices, Control: ctlUnit, Value: "nginx.service"})
	eventually(t, func() bool { return rec.control(idServices, ctlUnit).Value == "nginx.service" }, "selection applied")
	eventually(t, func() bool {
		s := rec.last(idUnit).(module.StatData)
		return len(s.Items) > 0 && s.Items[0].Value == "nginx.service"
	}, "nginx panel")
	kv = map[string]module.KV{}
	for _, i := range rec.last(idUnit).(module.StatData).Items {
		kv[i.Key] = i
	}
	if kv["main pid"].Value != "812" || kv["memory"].Value != "50.0M" || kv["tasks"].Value != "5" || kv["cpu time"].Value != "2.5s" ||
		kv["active since"].Value != "2d 1h ago" {
		t.Errorf("%+v", kv)
	}

	m.Control(module.ControlEvent{Widget: idServices, Control: ctlAll, On: true})
	eventually(t, func() bool {
		return slices.Contains(names(rec.last(idServices).(module.TableData)), "cron.service")
	}, "all services toggle")
	if !rec.control(idServices, ctlAll).On {
		t.Error("toggle state not published")
	}
}

func TestUnitPanelOnlyWhenVisible(t *testing.T) {
	f := &fakeMgr{units: sampleUnits(), props: map[string]map[string]any{"backup.service": {"Result": "x"}}}
	_, rec := startModule(t, f, nil, idServices)
	eventually(t, func() bool { return rec.last(idServices) != nil }, "table")
	time.Sleep(50 * time.Millisecond)
	if rec.last(idUnit) != nil {
		t.Error("properties must not be fetched while the unit panel is hidden")
	}
}

func TestConnectionErrorsBecomeWarnings(t *testing.T) {
	svc := services.New(services.Options{})
	defer svc.Close()
	rec := newRecorder()
	m := New()
	m.dial = func() (manager, error) {
		return nil, errors.New("dial unix /run/dbus/system_bus_socket: connect: no such file or directory")
	}
	if err := m.Start(context.Background(), module.Runtime{Config: module.Config{"interval": "1s"}, Widgets: []string{idServices}, Emit: rec, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	eventually(t, func() bool { return rec.status().State == module.Warn }, "warn")
	if msg := rec.status().Message; !strings.Contains(msg, "system D-Bus") {
		t.Errorf("message = %q", msg)
	}
	if d := describe(dbus.Error{Name: "org.freedesktop.DBus.Error.AccessDenied"}); !strings.Contains(d, "polkit") {
		t.Errorf("access denied hint: %q", d)
	}
}

func TestNormalizeUnits(t *testing.T) {
	if got := normalizeUnits([]string{" nginx ", "docker.socket", ""}); !slices.Equal(got, []string{"nginx.service", "docker.socket"}) {
		t.Errorf("%v", got)
	}
}

// TestAgainstTheRealSystemBus talks to the machine's systemd when there is one
// (skipped otherwise): the D-Bus plumbing is the part fakes cannot cover.
func TestAgainstTheRealSystemBus(t *testing.T) {
	mgr, err := dialSystem()
	if err != nil {
		t.Skip("no system bus:", err)
	}
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	units, err := mgr.ListUnits(ctx)
	if err != nil {
		t.Skip("systemd not reachable:", err)
	}
	if len(units) == 0 {
		t.Fatal("systemd lists no units")
	}
	var svc *unit
	for i := range units {
		if strings.HasSuffix(units[i].Name, ".service") && units[i].Active == "active" {
			svc = &units[i]
			break
		}
	}
	if svc == nil {
		t.Skip("no active service")
	}
	props, err := mgr.UnitProps(ctx, *svc)
	if err != nil || str(props, "Id") != svc.Name {
		t.Fatalf("%v %v", props["Id"], err)
	}
	if len(unitItems(*svc, props, time.Now())) < 3 {
		t.Error("a running service has at least a name, description and state")
	}
}

func TestUnknownUnitStillGetsAnExplanation(t *testing.T) {
	f := &fakeMgr{units: []unit{{Name: "nginx.service", Load: "loaded", Active: "active", Sub: "running"}}}
	m, rec := startModule(t, f, module.Config{"watch": []any{"ghost"}}, idServices, idUnit)
	eventually(t, func() bool { return rec.last(idUnit) != nil }, "unit panel")
	items := rec.last(idUnit).(module.StatData).Items
	var note string
	for _, i := range items {
		if i.Key == "note" {
			note = i.Value
		}
	}
	if !strings.Contains(note, "no unit of this name") || items[0].Value != "ghost.service" {
		t.Errorf("%+v", items)
	}
	_ = m
}
