package nginx

import (
	"bufio"
	"os"
	"testing"
	"time"
)

func fixtureLines(t *testing.T, name string) []string {
	t.Helper()
	f, err := os.Open("../../testdata/nginx/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

func TestCombinedFormat(t *testing.T) {
	f, err := compileFormat(combinedTemplate)
	if err != nil {
		t.Fatal(err)
	}
	if f.hasRequestTime {
		t.Error("combined has no request_time")
	}
	lines := fixtureLines(t, "access_combined.log")
	e, ok := f.parse(lines[0])
	if !ok || e.remote != "203.0.113.7" || e.method != "GET" || e.path != "/api/users" || e.status != 200 || e.bytes != 1532 || e.hasDur {
		t.Fatalf("%+v ok=%v", e, ok)
	}
	if want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC); !e.time.Equal(want) {
		t.Errorf("time %v", e.time)
	}
	if e, ok := f.parse(lines[1]); !ok || e.method != "POST" || e.status != 302 || e.path != "/login" {
		t.Errorf("%+v", e)
	}
	if e, ok := f.parse(lines[4]); !ok || e.status != 500 || e.path != "/api/orders/17" {
		t.Errorf("http/2 line: %+v", e)
	}
	// A request line that is not a request at all (TLS bytes sent to port 80).
	if e, ok := f.parse(lines[5]); !ok || e.status != 400 || e.method != `\x16\x03\x01` || e.path != "" {
		t.Errorf("binary request: %+v ok=%v", e, ok)
	}
	if _, ok := f.parse(lines[6]); ok {
		t.Error("garbage must not match")
	}
}

func TestTimedFormatWithRequestTime(t *testing.T) {
	lemp := loadedTemplate(t)
	f, err := compileFormat(lemp)
	if err != nil {
		t.Fatal(err)
	}
	if !f.hasRequestTime {
		t.Fatal("timed format has request_time")
	}
	lines := fixtureLines(t, "access_timed.log")
	want := []time.Duration{12 * time.Millisecond, 250 * time.Millisecond, time.Millisecond, 0, 2345 * time.Millisecond, 1500 * time.Millisecond}
	for i, l := range lines {
		e, ok := f.parse(l)
		if !ok || !e.hasDur || e.duration != want[i] {
			t.Errorf("line %d: %+v ok=%v", i, e, ok)
		}
	}
}

func loadedTemplate(t *testing.T) string {
	c, _ := loadFixture(t, "lemp")
	return c.formats["timed"].template
}

func TestISO8601AndMsecTime(t *testing.T) {
	f, _ := compileFormat(`$time_iso8601 $status "$request"`)
	e, ok := f.parse(`2026-01-02T03:04:05+02:00 404 "GET /x HTTP/1.1"`)
	if !ok || e.status != 404 || e.time.UTC().Hour() != 1 {
		t.Errorf("%+v", e)
	}
	g, _ := compileFormat(`$msec $status "$request"`)
	e, ok = g.parse(`1767323045.123 200 "GET /x HTTP/1.1"`)
	if !ok || e.time.Unix() != 1767323045 {
		t.Errorf("%+v", e)
	}
}

func TestCompileFormatErrors(t *testing.T) {
	if _, err := compileFormat("no variables here"); err == nil {
		t.Error("a template without variables is useless")
	}
}

func BenchmarkParseCombined(b *testing.B) {
	f, _ := compileFormat(combinedTemplate)
	line := `203.0.113.7 - - [02/Jan/2026:03:04:05 +0000] "GET /api/users?page=2 HTTP/1.1" 200 1532 "-" "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36"`
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := f.parse(line); !ok {
			b.Fatal("no match")
		}
	}
}
