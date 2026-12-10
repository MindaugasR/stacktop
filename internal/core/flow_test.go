package core

import (
	"reflect"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func TestMergeFlowsJoinsByNodeID(t *testing.T) {
	web := module.FlowData{
		Nodes: []module.FlowNode{{ID: "clients", Rate: 100, Unit: "req/s"}, {ID: "nginx", Rate: 100, Unit: "req/s", Severity: module.SevWarn}},
		Links: []module.FlowLink{{From: "clients", To: "nginx", Rate: 100, Unit: "req/s"}, {From: "nginx", To: "phpfpm", Rate: 90, Unit: "req/s"}},
	}
	app := module.FlowData{
		Nodes: []module.FlowNode{{ID: "phpfpm", Label: "php-fpm", Rate: 88, Unit: "req/s", Note: "3 of 20 busy"}, {ID: "nginx", Label: "nginx", Rate: 99, Severity: module.SevError}},
		Links: []module.FlowLink{{From: "nginx", To: "phpfpm", Rate: 88, Severity: module.SevWarn}, {From: "phpfpm", To: "phpfpm"}, {From: "", To: "x"}},
	}
	got := MergeFlows(web, app)
	if len(got.Nodes) != 3 || got.Nodes[0].ID != "clients" || got.Nodes[1].ID != "nginx" || got.Nodes[2].ID != "phpfpm" {
		t.Fatalf("nodes: %+v", got.Nodes)
	}
	ng := got.Nodes[1]
	if ng.Label != "nginx" || ng.Rate != 100 || ng.Severity != module.SevError {
		t.Errorf("the same service reported twice should become one box (label kept, largest rate, worst severity): %+v", ng)
	}
	if len(got.Links) != 2 {
		t.Fatalf("links: %+v", got.Links)
	}
	if l := got.Links[1]; l.From != "nginx" || l.Rate != 90 || l.Severity != module.SevWarn || l.Unit != "req/s" {
		t.Errorf("link: %+v", l)
	}
}

func TestMergeFlowsGivesUnreportedServicesABox(t *testing.T) {
	got := MergeFlows(module.FlowData{Links: []module.FlowLink{{From: "laravel", To: "mysql", Rate: 5}}})
	if len(got.Nodes) != 2 {
		t.Fatalf("nodes: %+v", got.Nodes)
	}
	for _, n := range got.Nodes {
		if n.Rate >= 0 {
			t.Errorf("a service nobody measured has an unknown rate: %+v", n)
		}
	}
}

func TestMergeFlowsIsIndependentOfReportOrder(t *testing.T) {
	a := module.FlowData{Nodes: []module.FlowNode{{ID: "b", Rate: 1}, {ID: "a", Rate: 2}}, Links: []module.FlowLink{{From: "b", To: "a", Rate: 1}}}
	b := module.FlowData{Nodes: []module.FlowNode{{ID: "c", Rate: 3}}, Links: []module.FlowLink{{From: "a", To: "c", Rate: 1}}}
	if !reflect.DeepEqual(MergeFlows(a, b), MergeFlows(b, a)) {
		t.Error("the map must not change when modules report in another order")
	}
}

func flowRegistry(t *testing.T) (*Registry, *stubMod, *stubMod, *stubMod) {
	web := &stubMod{name: "nginx", started: make(chan []string, 8), stopped: make(chan struct{}, 8), widgets: []module.WidgetSpec{spec("nginx.flow", module.Flow)}}
	db := &stubMod{name: "mysql", started: make(chan []string, 8), stopped: make(chan struct{}, 8), widgets: []module.WidgetSpec{spec("mysql.flow", module.Flow)}}
	m := &stubMod{name: "flow", started: make(chan []string, 8), stopped: make(chan struct{}, 8),
		widgets: []module.WidgetSpec{{ID: "flow.map", Title: "map", Type: module.Flow, Merge: true}}}
	return mustReg(t, web, db, m), web, db, m
}

func TestRegistryListsFeedersAndRefusesMergeOnOtherTypes(t *testing.T) {
	reg, _, _, _ := flowRegistry(t)
	if got := reg.Feeders(); !reflect.DeepEqual(got, []string{"nginx.flow", "mysql.flow"}) {
		t.Errorf("feeders = %v (a map is not its own feeder)", got)
	}
	bad := &stubMod{name: "x", widgets: []module.WidgetSpec{{ID: "x.t", Type: module.Table, Merge: true}}}
	if _, err := NewRegistry(bad); err == nil {
		t.Error("only a flow widget can merge")
	}
}

// While the map is on screen, the modules that feed it run: those detected here.
// One that is not detected is not started just to be asked about traffic.
func TestSchedulerRunsDetectedFeedersWhileTheMapIsVisible(t *testing.T) {
	reg, web, db, mp := flowRegistry(t)
	bus := NewBus(BusOptions{Registry: reg})
	bus.Start()
	t.Cleanup(bus.Close)
	s := NewScheduler(SchedulerOptions{Registry: reg, Bus: bus, Services: services.New(services.Options{}),
		StartTimeout: 200 * time.Millisecond, StopTimeout: 200 * time.Millisecond})
	t.Cleanup(s.StopAll)
	s.ApplyDetections([]DetectResult{
		{Module: "nginx", Detection: module.Detection{Found: true}},
		{Module: "mysql", Detection: module.Detection{Found: false}},
		{Module: "flow", Detection: module.Detection{Found: true}},
	})

	s.SetVisible([]string{"flow.map"})
	if got := recv(t, web.started, "nginx start"); !reflect.DeepEqual(got, []string{"nginx.flow"}) {
		t.Errorf("nginx widgets = %v", got)
	}
	recv(t, mp.started, "flow start")
	noEvent(t, db.started, "start of an undetected module")

	s.SetVisible(nil)
	recv(t, web.stopped, "nginx stop")
}

func TestBusMergesFeedersAndDropsStaleOnes(t *testing.T) {
	reg, _, _, _ := flowRegistry(t)
	clk := &services.FakeClock{T: time.Now()}
	b := NewBus(BusOptions{Registry: reg, Clock: clk})
	b.Start()
	t.Cleanup(b.Close)
	b.Emitter("nginx").Emit("nginx.flow", module.FlowData{Nodes: []module.FlowNode{{ID: "nginx", Rate: 10}}, Links: []module.FlowLink{{From: "nginx", To: "mysql", Rate: 4}}})
	b.Sync()
	if _, ok := b.Widget("flow.map", 0); !ok {
		t.Fatal("the map has nothing yet")
	}
	clk.Advance(5 * time.Second)
	b.Emitter("mysql").Emit("mysql.flow", module.FlowData{Nodes: []module.FlowNode{{ID: "mysql", Rate: 4, Unit: "q/s"}}})
	b.Sync()
	snap, _ := b.Widget("flow.map", 0)
	if len(snap.Flow.Nodes) != 2 || snap.Type != module.Flow {
		t.Fatalf("merged map: %+v", snap)
	}
	if snap.Flow.Nodes[0].Unit != "q/s" {
		t.Errorf("the report of the other module did not reach the box: %+v", snap.Flow.Nodes)
	}
	// nginx falls silent: its part of the map goes away, mysql's stays
	clk.Advance(flowStale)
	b.Emitter("mysql").Emit("mysql.flow", module.FlowData{Nodes: []module.FlowNode{{ID: "mysql", Rate: 5}}})
	b.Sync()
	snap, _ = b.Widget("flow.map", 0)
	if len(snap.Flow.Nodes) != 1 || snap.Flow.Nodes[0].ID != "mysql" {
		t.Errorf("stale part still drawn: %+v", snap.Flow.Nodes)
	}
}
