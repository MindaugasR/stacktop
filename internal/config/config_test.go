package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const fx = "../../testdata/config/"

func TestLoadDefaultPreset(t *testing.T) {
	l, err := Load(LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := l.Config
	if c.Preset != "default" || c.Theme != "dark" || c.UI.MaxFPS != 4 {
		t.Errorf("%+v", c)
	}
	if len(c.Pages) != 3 || c.Pages[0].Name != "overview" || c.PagesFromUser {
		t.Errorf("pages %+v fromUser=%v", c.Pages, c.PagesFromUser)
	}
	if c.Module("system").Sub("intervals").Duration("cpu", 0) != time.Second {
		t.Errorf("system intervals: %v", c.Modules["system"])
	}
}

func TestPrecedence(t *testing.T) {
	l, err := Load(LoadOptions{SystemPath: fx + "system.yaml", UserPath: fx + "user.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	c := l.Config
	if c.Theme != "light" { // system layer beats preset
		t.Errorf("theme %q", c.Theme)
	}
	if c.UI.MaxFPS != 6 { // user layer beats system
		t.Errorf("max_fps %d", c.UI.MaxFPS)
	}
	ng := c.Module("nginx")
	if !reflect.DeepEqual(ng.Strings("ignore_paths"), []string{"/health", "/favicon.ico"}) || ng.String("access_log", "") != "auto" {
		t.Errorf("nginx section merge: %v", ng)
	}
	if c.Module("system") == nil { // preset section survives the merge
		t.Error("preset module section lost")
	}
	if len(l.Sources) != 2 {
		t.Errorf("sources %v", l.Sources)
	}
}

func TestExplicitBeatsUserAndKeepsPagesFlag(t *testing.T) {
	l, err := Load(LoadOptions{UserPath: fx + "user.yaml", ExplicitPath: fx + "explicit_pages.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Config.Pages) != 1 || l.Config.Pages[0].Name != "mine" || !l.Config.PagesFromUser {
		t.Errorf("%+v", l.Config.Pages)
	}
	if l.Config.UI.MaxFPS != 6 {
		t.Error("unrelated user setting lost")
	}
}

func TestMissingFiles(t *testing.T) {
	if _, err := Load(LoadOptions{SystemPath: "/nonexistent/a.yaml", UserPath: "/nonexistent/b.yaml"}); err != nil {
		t.Errorf("optional files must be skipped: %v", err)
	}
	if _, err := Load(LoadOptions{ExplicitPath: "/nonexistent/c.yaml"}); err == nil {
		t.Error("missing --config file must fail")
	}
}

func TestFlagPresetAndUnknownPreset(t *testing.T) {
	if _, err := Load(LoadOptions{Flags: Overrides{Preset: "nope"}}); err == nil || !strings.Contains(err.Error(), "available: default") {
		t.Errorf("err = %v", err)
	}
	l, err := Load(LoadOptions{Flags: Overrides{Preset: "default"}})
	if err != nil || l.Config.Preset != "default" {
		t.Errorf("%v", err)
	}
}

func TestStrictAndValidation(t *testing.T) {
	if _, err := Load(LoadOptions{ExplicitPath: fx + "typo.yaml"}); err == nil || !strings.Contains(err.Error(), "max_fsp") {
		t.Errorf("typo must be reported, got %v", err)
	}
	_, err := Load(LoadOptions{ExplicitPath: fx + "badwidget.yaml"})
	if err == nil || !strings.Contains(err.Error(), `widget "cpu"`) || !strings.Contains(err.Error(), "width must be") {
		t.Errorf("got %v", err)
	}
	c := Defaults()
	c.UI.MaxFPS = 99
	c.Theme = "neon"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "max_fps") || !strings.Contains(err.Error(), "theme") {
		t.Errorf("got %v", err)
	}
}

func TestParseWidgetRef(t *testing.T) {
	cases := []struct {
		in   string
		id   string
		w    int
		fail bool
	}{
		{"nginx.requests", "nginx.requests", 1, false},
		{"nginx.requests:2", "nginx.requests", 2, false},
		{" a.b:10 ", "a.b", 10, false},
		{"nginx", "", 0, true},
		{"a.b:x", "", 0, true},
		{"a.b:0", "", 0, true},
		{"a b.c", "", 0, true},
	}
	for _, c := range cases {
		id, w, err := ParseWidgetRef(c.in)
		if (err != nil) != c.fail || id != c.id || w != c.w {
			t.Errorf("%q -> %q %d %v", c.in, id, w, err)
		}
	}
}

func TestUserPathXDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x")
	if UserPath() != filepath.Join("/x", "stacktop", "config.yaml") {
		t.Error(UserPath())
	}
	_ = os.Getenv
}

func TestEmptyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "empty.yaml")
	os.WriteFile(p, nil, 0o644)
	if _, err := Load(LoadOptions{ExplicitPath: p}); err != nil {
		t.Errorf("empty file must be fine: %v", err)
	}
}

func TestZoomViews(t *testing.T) {
	c, err := Parse([]byte(`
zoom:
  mysql.queries:
    pages:
      - name: now
        rows:
          - widgets: [mysql.queries]
      - name: slow
        rows:
          - widgets: [mysql.slow, mysql.errors:2]
  nginx:
    rows:
      - widgets: [nginx.requests]
`))
	if err != nil {
		t.Fatal(err)
	}
	c.Theme, c.UI.MaxFPS = "dark", 4 // Parse alone leaves the defaults out
	if err := c.Validate(); err != nil {
		t.Errorf("valid zoom views: %v", err)
	}
	if p := c.Zoom["mysql.queries"].ResolvedPages("mysql.queries"); len(p) != 2 || p[1].Name != "slow" {
		t.Errorf("%+v", p)
	}
	if p := c.Zoom["nginx"].ResolvedPages("nginx"); len(p) != 1 || p[0].Name != "nginx" || len(p[0].Rows) != 1 {
		t.Errorf("a bare rows list is one page named after the key: %+v", p)
	}
}

func TestZoomValidationAndMerge(t *testing.T) {
	d := Defaults()
	d.Zoom = map[string]ZoomView{
		"a.b": {},
		"c.d": {Rows: []Row{{Widgets: []string{"x.y"}}}, Pages: []Page{{Name: "p", Rows: []Row{{Widgets: []string{"x.y"}}}}}},
		"e.f": {Rows: []Row{{Widgets: []string{"nodot"}}}},
	}
	err := d.Validate()
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, want := range []string{"zoom[a.b]: no rows or pages", "zoom[c.d]: give either rows or pages", "zoom[e.f].rows[0]"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
	base := Config{Zoom: map[string]ZoomView{"a.b": {Rows: []Row{{Widgets: []string{"a.b"}}}}, "k.l": {Rows: []Row{{Widgets: []string{"k.l"}}}}}}
	over := Config{Zoom: map[string]ZoomView{"a.b": {Rows: []Row{{Widgets: []string{"z.z"}}}}}}
	m := Merge(base, over)
	if len(m.Zoom) != 2 || m.Zoom["a.b"].Rows[0].Widgets[0] != "z.z" || m.Zoom["k.l"].Rows == nil {
		t.Errorf("zoom views merge key by key: %+v", m.Zoom)
	}
}

func TestTVConfig(t *testing.T) {
	c, err := Parse([]byte("tv:\n  enabled: true\n  rotate: 30s\n"))
	if err != nil || !c.TV.Enabled || c.TV.Rotate != 30*time.Second {
		t.Fatalf("%+v %v", c.TV, err)
	}
	out := Merge(Defaults(), c)
	if !out.TV.Enabled {
		t.Error("merge keeps enabled")
	}
	if err := out.Validate(); err != nil {
		t.Error(err)
	}
	bad := out
	bad.TV.Rotate = time.Second
	if bad.Validate() == nil {
		t.Error("1s is too fast to read")
	}
	l, err := Load(LoadOptions{Flags: Overrides{TV: true}})
	if err != nil || !l.Config.TV.Enabled {
		t.Errorf("--tv: %+v %v", l, err)
	}
}
