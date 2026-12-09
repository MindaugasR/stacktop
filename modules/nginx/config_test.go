package nginx

import (
	"reflect"
	"strings"
	"testing"

	"github.com/MindaugasR/stacktop/internal/services"
)

func parse(t *testing.T, src string) []directive {
	t.Helper()
	toks, err := tokenize(src)
	if err != nil {
		t.Fatal(err)
	}
	d, err := parseDirectives(toks)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestParseDirectives(t *testing.T) {
	d := parse(t, `
		# comment line
		user www-data;   # trailing comment
		http {
			log_format x '$a'
			             "$b ${c}";
			server { listen 80; }
		}
		map $host $v { default "a;b{c}"; }
	`)
	if len(d) != 3 || d[0].name != "user" || d[0].args[0] != "www-data" {
		t.Fatalf("%+v", d)
	}
	http := d[1]
	if http.name != "http" || len(http.block) != 2 {
		t.Fatalf("%+v", http)
	}
	if lf := http.block[0]; lf.name != "log_format" || !reflect.DeepEqual(lf.args, []string{"x", "$a", "$b ${c}"}) {
		t.Errorf("log_format %+v", lf)
	}
	if srv := http.block[1]; srv.name != "server" || srv.block[0].name != "listen" {
		t.Errorf("%+v", srv)
	}
	if m := d[2]; m.name != "map" || !reflect.DeepEqual(m.args, []string{"$host", "$v"}) || m.block[0].args[0] != "a;b{c}" {
		t.Errorf("quoted punctuation: %+v", m)
	}
}

func TestParseErrors(t *testing.T) {
	for name, src := range map[string]string{
		"unterminated string":  `log_format x 'abc;`,
		"unclosed block":       `http { server { listen 80;`,
		"stray close":          `listen 80; }`,
		"missing semicolon":    `listen 80`,
		"block without a name": `{ a; }`,
	} {
		toks, err := tokenize(src)
		if err == nil {
			_, err = parseDirectives(toks)
		}
		if err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func envFor(dir string) services.OSEnv { return services.OSEnv{Root: "../../testdata/nginx/" + dir} }

func loadFixture(t *testing.T, dir string) (nginxConfig, *loader) {
	t.Helper()
	l := &loader{env: envFor(dir), baseDir: "/etc/nginx"}
	dirs, err := l.load("/etc/nginx/nginx.conf", 0)
	if err != nil {
		t.Fatal(err)
	}
	return extract(dirs), l
}

func TestExtractLEMP(t *testing.T) {
	c, l := loadFixture(t, "lemp")
	wantFiles := []string{"/etc/nginx/nginx.conf", "/etc/nginx/conf.d/app.conf", "/etc/nginx/sites-enabled/default"}
	if !reflect.DeepEqual(l.files, wantFiles) {
		t.Errorf("files %v", l.files)
	}
	a, ok := c.pickAccess()
	if !ok || a.path != "/var/log/nginx/access.log" || a.format != "timed" || a.depth != 1 {
		t.Errorf("access %+v", a)
	}
	if len(c.access) != 2 { // http-level and the server's; "access_log off" is ignored
		t.Errorf("access logs %+v", c.access)
	}
	if e, _ := c.pickError(); e != "/var/log/nginx/error.log" {
		t.Errorf("error log %q", e)
	}
	def := c.formats["timed"]
	if !strings.HasPrefix(def.template, `$remote_addr - $remote_user [$time_local] "$request" $status`) || !strings.HasSuffix(def.template, `$request_time`) {
		t.Errorf("template %q", def.template)
	}
}

func TestExtractPlainAndBare(t *testing.T) {
	c, _ := loadFixture(t, "plain")
	if a, _ := c.pickAccess(); a.path != "/var/log/nginx/access.log" || a.format != "combined" {
		t.Errorf("%+v", a)
	}
	c, _ = loadFixture(t, "bare")
	if _, ok := c.pickAccess(); ok {
		t.Error("bare config has no access_log")
	}
	if _, ok := c.pickError(); ok {
		t.Error("bare config has no error_log")
	}
}

func TestExtractJSONFormat(t *testing.T) {
	c, _ := loadFixture(t, "json")
	if def := c.formats["jsonlog"]; def.escape != "json" || !strings.Contains(def.template, `"status":"$status"`) {
		t.Errorf("%+v", def)
	}
}

func TestExtractIgnoresSyslogAndStderr(t *testing.T) {
	c := extract(parse(t, `error_log stderr; error_log syslog:server=x; access_log syslog:server=y; access_log off;`))
	if len(c.access) != 0 || len(c.errors) != 0 {
		t.Errorf("%+v", c)
	}
}

func TestIncludeDepthLimit(t *testing.T) {
	env := services.FakeEnv{Files: map[string]string{
		"/etc/nginx/nginx.conf": "include /etc/nginx/a.conf;",
		"/etc/nginx/a.conf":     "include /etc/nginx/a.conf; error_log /x/err.log;", // includes itself
	}}
	l := &loader{env: env, baseDir: "/etc/nginx"}
	dirs, err := l.load("/etc/nginx/nginx.conf", 0)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := extract(dirs).pickError(); !ok || e != "/x/err.log" {
		t.Errorf("%v %v", e, ok)
	}
	if len(l.files) > maxIncludeDepth+2 {
		t.Errorf("recursion not bounded: %d files", len(l.files))
	}
}
