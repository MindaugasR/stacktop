package ui

import (
	"math/rand/v2"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/MindaugasR/stacktop/internal/core"
	"github.com/MindaugasR/stacktop/pkg/module"
)

// webStack is what a PHP site with a queue reports, joined the way the core joins it.
func webStack(web string) module.FlowData {
	return core.MergeFlows(
		module.FlowData{
			Nodes: []module.FlowNode{{ID: "clients", Rate: 142, Unit: "req/s"},
				{ID: web, Rate: 142, Unit: "req/s", Note: "p95 84 ms", Outcomes: []module.FlowPart{
					{Label: "2xx", Rate: 125, Severity: module.SevOK}, {Label: "4xx", Rate: 14, Severity: module.SevWarn}, {Label: "5xx", Rate: 3, Severity: module.SevError}}}},
			Links: []module.FlowLink{{From: "clients", To: web, Rate: 142, Unit: "req/s"}, {From: web, To: "phpfpm", Rate: 140, Unit: "req/s"}},
		},
		module.FlowData{
			Nodes: []module.FlowNode{{ID: "phpfpm", Label: "php-fpm", Rate: 140, Unit: "req/s", Note: "6 of 20 busy"}},
			Links: []module.FlowLink{{From: "phpfpm", To: "laravel", Rate: 140, Unit: "req/s"}},
		},
		module.FlowData{
			Nodes: []module.FlowNode{{ID: "laravel", Rate: 140, Unit: "req/s"}, {ID: "workers", Label: "queue workers", Rate: 17, Unit: "jobs/s"}},
			Links: []module.FlowLink{{From: "laravel", To: "mysql", Rate: 1260, Unit: "q/s"}, {From: "laravel", To: "redis", Rate: 1960, Unit: "ops/s"},
				{From: "laravel", To: "rabbitmq", Rate: 17, Unit: "msg/s"}, {From: "rabbitmq", To: "workers", Rate: 17, Unit: "msg/s"}, {From: "workers", To: "mysql", Rate: 51, Unit: "q/s"}},
		},
		module.FlowData{Nodes: []module.FlowNode{{ID: "mysql", Rate: 1311, Unit: "q/s"}, {ID: "redis", Rate: 1960, Unit: "ops/s"}, {ID: "rabbitmq", Rate: 17, Unit: "msg/s"}}},
	)
}

func flowText(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(strings.TrimRight(l, " ") + "\n")
	}
	return b.String()
}

func TestFlowPicture(t *testing.T) {
	d := core.MergeFlows(webStack("nginx"), module.FlowData{Nodes: []module.FlowNode{{ID: "static", Label: "static files", Rate: 28, Unit: "req/s"}},
		Links: []module.FlowLink{{From: "nginx", To: "static", Rate: 28, Unit: "req/s"}}})
	d.Nodes[indexOf(d, "nginx")].Outcomes = []module.FlowPart{{Label: "2xx", Rate: 125, Severity: module.SevOK}, {Label: "3xx", Rate: 9}, {Label: "4xx", Rate: 14, Severity: module.SevWarn}, {Label: "5xx", Rate: 3, Severity: module.SevError}}
	out := flowText(renderFlow(plain, d, 166, 34))
	t.Log("\n" + out)
	for _, want := range []string{"nginx", "php-fpm", "laravel", "mysql", "redis", "rabbitmq", "queue workers", "2xx", "▶"} {
		if !strings.Contains(out, want) {
			t.Errorf("the map lacks %q", want)
		}
	}
}

func TestFlowWidth(t *testing.T) {
	d := webStack("nginx")
	d = core.MergeFlows(d, module.FlowData{Nodes: []module.FlowNode{{ID: "static", Label: "static files", Rate: 28, Unit: "req/s"}},
		Links: []module.FlowLink{{From: "nginx", To: "static", Rate: 28, Unit: "req/s"}}})
	lo, ok := buildLayout(d, 400, 60)
	if !ok {
		t.Fatal("does not fit 400x60")
	}
	t.Logf("natural size %dx%d, %d columns", lo.W, lo.H, len(lo.cols))
}

func indexOf(d module.FlowData, id string) int {
	for i, n := range d.Nodes {
		if n.ID == id {
			return i
		}
	}
	return -1
}

// Whichever web server is in front, the same map comes out: the service is
// named by what reported it, nothing else changes.
func TestFlowFollowsTheWebServerThatIsThere(t *testing.T) {
	for _, web := range []string{"nginx", "apache", "caddy", "litespeed"} {
		out := flowText(renderFlow(plain, webStack(web), 160, 30))
		if !strings.Contains(out, web) || !strings.Contains(out, "clients") || !strings.Contains(out, "php-fpm") || !strings.Contains(out, "mysql") {
			t.Errorf("%s:\n%s", web, out)
		}
		for _, other := range []string{"nginx", "apache", "caddy", "litespeed"} {
			if other != web && strings.Contains(out, other) {
				t.Errorf("%s: %q must not appear", web, other)
			}
		}
	}
}

func TestFlowLaysOutLeftToRight(t *testing.T) {
	lo, ok := buildLayout(webStack("nginx"), 200, 40)
	if !ok {
		t.Fatal("does not fit")
	}
	col := map[string]int{}
	for _, n := range lo.nodes {
		col[n.id] = n.layer
	}
	order := []string{"clients", "nginx", "phpfpm", "laravel"}
	for i := 1; i < len(order); i++ {
		if col[order[i]] != col[order[i-1]]+1 {
			t.Errorf("%s should be one column right of %s: %v", order[i], order[i-1], col)
		}
	}
	// mysql is fed by laravel directly and by the workers: it sits right of the workers
	if col["mysql"] <= col["workers"] || col["workers"] <= col["rabbitmq"] || col["rabbitmq"] <= col["laravel"] {
		t.Errorf("queue path: %v", col)
	}
}

func TestFlowBoxesNeverOverlapAndEveryServiceHasAnArrowInto(t *testing.T) {
	lo, ok := buildLayout(webStack("nginx"), 200, 40)
	if !ok {
		t.Fatal("does not fit")
	}
	for i, a := range lo.nodes {
		for _, b := range lo.nodes[i+1:] {
			if a.x < b.x+b.wd && b.x < a.x+a.wd && a.y < b.y+b.ht && b.y < a.y+a.ht {
				t.Errorf("%s and %s overlap", a.id, b.id)
			}
		}
	}
	arrows := strings.Count(flowText(renderFlow(plain, webStack("nginx"), 200, 40)), "▶")
	into := map[string]bool{} // links into one service share its entry, so one arrow each
	for _, l := range lo.links {
		if !l.to.virtual {
			into[l.to.id] = true
		}
	}
	if arrows != len(into) {
		t.Errorf("arrows = %d, services with traffic into them = %d", arrows, len(into))
	}
}

func TestFlowShowsRateLabelsWhenThereIsRoom(t *testing.T) {
	wide := flowText(renderFlow(plain, webStack("nginx"), 260, 30))
	for _, want := range []string{"142 req/s", "1.3k q/s", "2.0k ops/s"} {
		if strings.Count(wide, want) < 2 { // in the box and on the link
			t.Errorf("a wide map should label the links with %q:\n%s", want, wide)
		}
	}
}

func TestFlowCyclesAndStrangersDoNotBreakIt(t *testing.T) {
	d := module.FlowData{
		Nodes: []module.FlowNode{{ID: "a", Rate: 1}, {ID: "b", Rate: 1}, {ID: "alone", Rate: 2, Unit: "x/s"}},
		Links: []module.FlowLink{{From: "a", To: "b", Rate: 1}, {From: "b", To: "a", Rate: 1}, {From: "a", To: "ghost", Rate: 1}, {From: "a", To: "b", Rate: 3}},
	}
	out := flowText(renderFlow(plain, d, 100, 20))
	for _, want := range []string{"a", "b", "alone"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}

func TestFlowFallsBackToAListWhenTheScreenIsTooSmall(t *testing.T) {
	out := flowText(renderFlow(plain, webStack("nginx"), 60, 12))
	if !strings.Contains(out, "too small") || !strings.Contains(out, "nginx → php-fpm") {
		t.Errorf("\n%s", out)
	}
}

// Real data is stranger than any test: whatever a module reports, drawing it
// returns exactly the size asked for and never panics.
func TestFlowNeverPanicsOnStrangeData(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	names := []string{"a", "b", "c", "d", "e", "f", "g", "clients", "very-long-service-name-indeed", "ü-ö", ""}
	sevs := []module.Severity{module.SevNone, module.SevOK, module.SevWarn, module.SevError}
	for i := 0; i < 400; i++ {
		var d module.FlowData
		for k := rng.IntN(9); k > 0; k-- {
			n := module.FlowNode{ID: names[rng.IntN(len(names))], Label: names[rng.IntN(len(names))], Rate: rng.Float64()*3000 - 10, Unit: "r/s",
				Note: strings.Repeat("n", rng.IntN(60)), Severity: sevs[rng.IntN(4)]}
			for j := rng.IntN(5); j > 0; j-- {
				n.Outcomes = append(n.Outcomes, module.FlowPart{Label: names[rng.IntN(len(names))], Rate: rng.Float64() * 100, Severity: sevs[rng.IntN(4)]})
			}
			d.Nodes = append(d.Nodes, n)
		}
		for k := rng.IntN(14); k > 0; k-- {
			d.Links = append(d.Links, module.FlowLink{From: names[rng.IntN(len(names))], To: names[rng.IntN(len(names))], Rate: rng.Float64()*2000 - 5, Severity: sevs[rng.IntN(4)]})
		}
		d = core.MergeFlows(d)
		w, h := 1+rng.IntN(220), 1+rng.IntN(50)
		lines := renderFlow(NewTheme("dark"), d, w, h)
		if len(lines) != h {
			t.Fatalf("got %d lines for height %d (%+v)", len(lines), h, d)
		}
		for _, l := range lines {
			if lipglossWidth(l) != w {
				t.Fatalf("a line is %d cells wide, want %d (%+v)", lipglossWidth(l), w, d)
			}
		}
	}
}

func lipglossWidth(s string) int { return lipgloss.Width(s) }
