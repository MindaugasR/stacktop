package demo

import (
	"fmt"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// Each demo module that would report a part of the traffic map has a feeder
// widget "<module>.flow". The parts are consistent with each other (what nginx
// sends to PHP is what PHP-FPM receives), the way real reports would be.

// feeders are the modules that report a part of the map in the demo.
var feeders = map[string]func(g *gen) module.FlowData{
	"nginx": flowNginx, "phpfpm": flowPHP, "laravel": flowLaravel, "mysql": flowMySQL, "redis": flowRedis, "rabbitmq": flowRabbit,
	"postgres": flowPostgres, "mongodb": flowMongo, "kafka": flowKafka,
	"apache": flowAs("apache"), "caddy": flowAs("caddy"), "litespeed": flowAs("litespeed"),
}

// flowAs is the nginx story told by another web server.
func flowAs(node string) func(g *gen) module.FlowData {
	return func(g *gen) module.FlowData {
		d := flowNginx(g)
		for i := range d.Nodes {
			if d.Nodes[i].ID == "nginx" {
				d.Nodes[i].ID = node
			}
		}
		for i := range d.Links {
			if d.Links[i].From == "nginx" {
				d.Links[i].From = node
			}
			if d.Links[i].To == "nginx" {
				d.Links[i].To = node
			}
		}
		return d
	}
}

// FlowSpec is the feeder widget of a module, or false if it does not feed the map.
func flowSpec(name string) (module.WidgetSpec, bool) {
	if _, ok := feeders[name]; !ok {
		return module.WidgetSpec{}, false
	}
	return module.WidgetSpec{ID: name + ".flow", Title: name + " traffic", Type: module.Flow, Description: "What " + name + " contributes to the traffic map"}, true
}

// traffic is the request rate from the outside, shared by every part of the story.
func (g *gen) traffic() float64 { return g.wave(142, 60, 45, 0) }

func flowNginx(g *gen) module.FlowData {
	r := g.traffic()
	ok, redir, notFound, boom := r*0.88, r*0.06, r*0.05, r*0.01
	if g.n%90 > 70 { // a bad minute now and then
		boom, ok = r*0.09, r*0.80
	}
	sev := module.SevNone
	if boom/r > 0.05 {
		sev = module.SevError
	}
	return module.FlowData{
		Nodes: []module.FlowNode{
			{ID: "clients", Label: "clients", Rate: r, Unit: "req/s"},
			{ID: "nginx", Rate: r, Unit: "req/s", Severity: sev, Note: "p95 84 ms", Outcomes: []module.FlowPart{
				{Label: "2xx", Rate: ok, Severity: module.SevOK}, {Label: "3xx", Rate: redir}, {Label: "4xx", Rate: notFound, Severity: module.SevWarn}, {Label: "5xx", Rate: boom, Severity: module.SevError}}},
			{ID: "static", Label: "static files", Rate: r * 0.2, Unit: "req/s"},
		},
		Links: []module.FlowLink{
			{From: "clients", To: "nginx", Rate: r, Unit: "req/s"},
			{From: "nginx", To: "static", Rate: r * 0.2, Unit: "req/s"},
			{From: "nginx", To: "phpfpm", Rate: r * 0.8, Unit: "req/s", Severity: sev},
		},
	}
}

func flowPHP(g *gen) module.FlowData {
	r := g.traffic() * 0.8
	busy := g.wave(6, 4, 33, 0)
	sev := module.SevNone
	if busy > 14 {
		sev = module.SevWarn
	}
	return module.FlowData{
		Nodes: []module.FlowNode{{ID: "phpfpm", Label: "php-fpm", Rate: r, Unit: "req/s", Note: fmt.Sprintf("%.0f of 20 workers busy", busy), Severity: sev}},
		Links: []module.FlowLink{{From: "phpfpm", To: "laravel", Rate: r, Unit: "req/s"}},
	}
}

func flowLaravel(g *gen) module.FlowData {
	r := g.traffic() * 0.8
	jobs := r * 0.12
	exc := r * 0.004
	return module.FlowData{
		Nodes: []module.FlowNode{
			{ID: "laravel", Rate: r, Unit: "req/s", Outcomes: []module.FlowPart{{Label: "ok", Rate: r - exc, Severity: module.SevOK}, {Label: "exceptions", Rate: exc, Severity: module.SevError}}},
			{ID: "workers", Label: "queue workers", Rate: jobs, Unit: "jobs/s", Note: "4 running"},
		},
		Links: []module.FlowLink{
			{From: "laravel", To: "mysql", Rate: r * 9, Unit: "q/s"},
			{From: "laravel", To: "redis", Rate: r * 14, Unit: "ops/s"},
			{From: "laravel", To: "rabbitmq", Rate: jobs, Unit: "msg/s"},
			{From: "rabbitmq", To: "workers", Rate: jobs, Unit: "msg/s"},
			{From: "workers", To: "mysql", Rate: jobs * 3, Unit: "q/s"},
		},
	}
}

func flowMySQL(g *gen) module.FlowData {
	r := g.traffic()*0.8*9 + g.traffic()*0.8*0.12*3
	slow := r * 0.002
	return module.FlowData{Nodes: []module.FlowNode{{ID: "mysql", Rate: r, Unit: "q/s", Note: "3 running", Outcomes: []module.FlowPart{
		{Label: "fast", Rate: r - slow, Severity: module.SevOK}, {Label: "slow", Rate: slow, Severity: module.SevWarn}}}}}
}

func flowRedis(g *gen) module.FlowData {
	r := g.traffic() * 0.8 * 14
	return module.FlowData{Nodes: []module.FlowNode{{ID: "redis", Rate: r, Unit: "ops/s", Note: "hit rate 97%"}}}
}

func flowRabbit(g *gen) module.FlowData {
	return module.FlowData{Nodes: []module.FlowNode{{ID: "rabbitmq", Rate: g.traffic() * 0.8 * 0.12, Unit: "msg/s", Note: "212 ready"}}}
}

func flowPostgres(g *gen) module.FlowData {
	r := g.traffic() * 0.8 * 5
	rb := r * 0.01
	return module.FlowData{Nodes: []module.FlowNode{{ID: "postgres", Rate: r, Unit: "tx/s", Note: "6 active of 41 connections", Outcomes: []module.FlowPart{
		{Label: "commit", Rate: r - rb, Severity: module.SevOK}, {Label: "rollback", Rate: rb, Severity: module.SevWarn}}}}}
}

func flowMongo(g *gen) module.FlowData {
	r := g.traffic() * 0.8 * 3
	return module.FlowData{Nodes: []module.FlowNode{{ID: "mongodb", Rate: r, Unit: "ops/s", Note: "38 connections", Outcomes: []module.FlowPart{
		{Label: "query", Rate: r * 0.7}, {Label: "insert", Rate: r * 0.1}, {Label: "update", Rate: r * 0.15}, {Label: "command", Rate: r * 0.05}}}}}
}

func flowKafka(g *gen) module.FlowData {
	return module.FlowData{Nodes: []module.FlowNode{{ID: "kafka", Rate: g.traffic() * 0.5, Unit: "msg/s", Note: "3 brokers, 12 topics, lag 40"}}}
}
