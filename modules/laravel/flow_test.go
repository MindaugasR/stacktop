package laravel

import (
	"testing"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func linkSet(d module.FlowData) map[string]float64 {
	m := map[string]float64{}
	for _, l := range d.Links {
		m[l.From+">"+l.To] = l.Rate
	}
	return m
}

func TestFlowFromEnv(t *testing.T) {
	env := map[string]string{"DB_CONNECTION": "pgsql", "CACHE_DRIVER": "redis", "SESSION_DRIVER": "database", "QUEUE_CONNECTION": "redis"}
	d := flowOf(env, composerInfo{}, 3, 0)
	got := linkSet(d)
	for _, want := range []string{"phpfpm>laravel", "laravel>postgres", "laravel>redis", "redis>workers", "workers>postgres"} {
		if r, ok := got[want]; !ok || r >= 0 {
			t.Errorf("link %s missing or measured: %v", want, got)
		}
	}
	if len(got) != 5 { // session=database is the same link as the database itself
		t.Errorf("links %v", got)
	}
	if n := d.Nodes[1]; n.ID != "workers" || n.Note != "3 running" || n.Severity != module.SevNone {
		t.Errorf("workers %+v", n)
	}
}

func TestFlowSyncQueueAndFileCache(t *testing.T) {
	d := flowOf(map[string]string{"DB_CONNECTION": "mariadb"}, composerInfo{Packages: []string{"octane"}}, 0, 12)
	got := linkSet(d)
	if len(got) != 1 || got["laravel>mysql"] != -1 { // octane: no php-fpm; sync queue: no workers; file cache: no node
		t.Errorf("links %v", got)
	}
	if d.Nodes[0].Severity != module.SevError || len(d.Nodes) != 1 {
		t.Errorf("nodes %+v", d.Nodes)
	}
}

func TestFlowWarnsWhenNobodyRunsTheQueue(t *testing.T) {
	d := flowOf(map[string]string{"QUEUE_CONNECTION": "rabbitmq"}, composerInfo{}, 0, 1)
	if n := d.Nodes[1]; n.Severity != module.SevWarn || n.Note != "none running here" {
		t.Errorf("workers %+v", n)
	}
	if d.Nodes[0].Severity != module.SevWarn {
		t.Errorf("app %+v", d.Nodes[0])
	}
}
