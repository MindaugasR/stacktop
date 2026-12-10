package demo

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

func (g *gen) spark(id, label string, v float64, unit string) {
	g.emit(id, module.SparklineData{Label: label, Point: v, Unit: unit})
}

// points emits one point to every sparkline.
func (g *gen) points(time.Time) {
	rx, tx := g.wave(1.2e6, 6e5, 40, 0), g.wave(8e4, 4e4, 25, 1)
	g.spark("system.network", fmt.Sprintf("↓%s/s ↑%s/s", module.FormatBytes(rx), module.FormatBytes(tx)), rx+tx, "B/s")
	rate := g.wave(42, 25, 50, 0)
	g.spark("nginx.traffic", fmt.Sprintf("%.1f req/s", rate), rate, "req/s")
	g.webPoints("apache", 36, 18)
	ar := g.wave(36, 18, 47, 0.3)
	g.spark("apache.rate", fmt.Sprintf("%.1f req/s", ar), ar, "req/s")
	ab := g.wave(9, 3, 41, 0)
	g.spark("apache.busy", fmt.Sprintf("%.0f busy", ab), ab, "workers")
	at := g.wave(2.2e6, 9e5, 37, 1)
	g.spark("apache.throughput", module.FormatBytes(at)+"/s", at, "B/s")
	ac := g.wave(14, 8, 55, 0)
	g.spark("apache.cpu", fmt.Sprintf("%.1f%%", ac), ac, "%")
	g.webPoints("caddy", 52, 24)
	g.webPoints("litespeed", 44, 20)
	cr := g.wave(52, 24, 43, 0.9)
	g.spark("caddy.rate", fmt.Sprintf("%.1f req/s", cr), cr, "req/s")
	cf := g.wave(5, 3, 36, 0.4)
	g.spark("caddy.inflight", fmt.Sprintf("%.0f in flight", cf), cf, "req")
	cl := g.wave(18, 9, 52, 0)
	g.spark("caddy.latency", fmt.Sprintf("%.1f ms", cl), cl, "ms")
	cm := g.wave(64e6, 4e6, 80, 0)
	g.spark("caddy.memory", module.FormatBytes(cm), cm, "B")
	cc := g.wave(9, 5, 39, 0.1)
	g.spark("caddy.cpu", fmt.Sprintf("%.1f%%", cc), cc, "%")
	cg := g.wave(140, 30, 60, 0)
	g.spark("caddy.goroutines", fmt.Sprintf("%.0f", cg), cg, "")
	mqTotal := g.wave(2400, 900, 48, 0.3)
	g.spark("rabbitmq.messages", fmt.Sprintf("%.0f messages", mqTotal), mqTotal, "msgs")
	mqReady := g.wave(2100, 800, 48, 0.5)
	g.spark("rabbitmq.ready", fmt.Sprintf("%.0f ready", mqReady), mqReady, "msgs")
	mqUnacked := g.wave(300, 60, 30, 0)
	g.spark("rabbitmq.unacked", fmt.Sprintf("%.0f unacked", mqUnacked), mqUnacked, "msgs")
	mqPub := g.wave(180, 70, 42, 0)
	g.spark("rabbitmq.publish", fmt.Sprintf("%.1f msg/s", mqPub), mqPub, "msg/s")
	mqDel := g.wave(165, 60, 42, 0.4)
	g.spark("rabbitmq.deliver", fmt.Sprintf("%.1f msg/s", mqDel), mqDel, "msg/s")
	g.spark("rabbitmq.ack", fmt.Sprintf("%.1f msg/s", mqDel-3), mqDel-3, "msg/s")
	g.spark("rabbitmq.depth", fmt.Sprintf("emails: %.0f messages", mqTotal/2), mqTotal/2, "msgs")
	kIn := g.wave(420, 160, 46, 0.2)
	g.spark("kafka.in", fmt.Sprintf("%.1f msg/s", kIn), kIn, "msg/s")
	kOut := g.wave(400, 150, 46, 0.5)
	g.spark("kafka.out", fmt.Sprintf("%.1f msg/s", kOut), kOut, "msg/s")
	kLag := g.wave(1800, 900, 55, 0)
	g.spark("kafka.lagtotal", fmt.Sprintf("%.0f messages", kLag), kLag, "msgs")
	lqe := g.wave(3, 2, 33, 0)
	g.spark("laravel.errors", fmt.Sprintf("%.0f errors/min", lqe), lqe, "err/min")
	lqj := g.wave(240, 180, 49, 0.2)
	g.spark("laravel.queue", fmt.Sprintf("%.0f ready", lqj), lqj, "jobs")
	q := g.wave(1850, 900, 45, 0.5)
	g.spark("mysql.qps", fmt.Sprintf("%.0f queries/s", q), q, "q/s")
	th := g.wave(4, 3, 30, 0)
	g.spark("mysql.threads", fmt.Sprintf("%.0f running", th), th, "")
	tr := g.wave(2.4e6, 1e6, 35, 2)
	g.spark("mysql.traffic", module.FormatBytes(tr)+"/s", tr, "B/s")
	mm := g.wave(3.1e9, 6e7, 90, 0)
	g.spark("mysql.memory", module.FormatBytes(mm), mm, "B")
	mc := g.wave(38, 22, 40, 1)
	g.spark("mysql.cpu", fmt.Sprintf("%.0f%%", mc), mc, "%")
	pgt := g.wave(920, 400, 42, 0.5)
	g.spark("postgres.tps", fmt.Sprintf("%.0f transactions/s", pgt), pgt, "/s")
	pgc := g.wave(64, 20, 70, 0.3)
	g.spark("postgres.connections", fmt.Sprintf("%.0f connections", pgc), pgc, "")
	mgo := g.wave(1400, 600, 38, 0.5)
	g.spark("mongodb.ops", fmt.Sprintf("%.0f operations/s", mgo), mgo, "/s")
	mgc := g.wave(140, 40, 60, 0.3)
	g.spark("mongodb.connections", fmt.Sprintf("%.0f connections", mgc), mgc, "")
	act := g.wave(6, 4, 33, 0)
	g.spark("phpfpm.active", fmt.Sprintf("%.0f busy", act), act, "")
	rr := g.wave(38, 20, 50, 0.4)
	g.spark("phpfpm.rate", fmt.Sprintf("%.1f req/s", rr), rr, "req/s")
	pm := g.wave(7.5e8, 4e7, 80, 0)
	g.spark("phpfpm.memory", module.FormatBytes(pm), pm, "B")
	pc := g.wave(55, 30, 37, 0)
	g.spark("phpfpm.cpu", fmt.Sprintf("%.0f%%", pc), pc, "%")
	rops := g.wave(5200, 2500, 38, 0)
	g.spark("redis.ops", fmt.Sprintf("%.1fk ops/s", rops/1000), rops, "ops/s")
	rm := g.wave(412e6, 8e6, 70, 0)
	g.spark("redis.memory", module.FormatBytes(rm)+" / 1.0G", rm, "B")
	rc := g.wave(38, 6, 30, 0)
	g.spark("redis.clients", fmt.Sprintf("%.0f clients", rc), rc, "")
	rh := math.Min(g.wave(96, 3, 45, 0), 100)
	g.spark("redis.hitrate", fmt.Sprintf("%.0f%% hits", rh), rh, "%")
	rn := g.wave(3.1e6, 1.2e6, 33, 0)
	g.spark("redis.network", module.FormatBytes(rn)+"/s", rn, "B/s")
	rpub := g.wave(140, 60, 36, 0)
	g.spark("redis.publish", fmt.Sprintf("%.0f msg/s", rpub), rpub, "msg/s")
	rcpu := g.wave(24, 12, 41, 0)
	g.spark("redis.cpu", fmt.Sprintf("%.0f%%", rcpu), rcpu, "%")
	pq := g.wave(1.2, 1.2, 28, 0)
	if g.n%9 > 5 {
		pq = 0
	}
	g.spark("phpfpm.queue", fmt.Sprintf("%.0f waiting", pq), pq, "")
}

// snapshots replaces gauges, stats and tables.
func (g *gen) snapshots(now time.Time) {
	const gib = 1 << 30
	if f, ok := feeders[g.name]; ok {
		g.emit(g.name+".flow", f(g))
	}
	g.emit("system.cpu", module.GaugeData{Label: "8 cores", Value: g.wave(37, 20, 42, 0), Max: 100, Unit: "%"})
	g.emit("system.memory", module.GaugeData{Label: "memory", Value: g.wave(6.2, 0.15, 70, 0) * gib, Max: 16 * gib, Unit: "B"})
	g.emit("system.disk", module.GaugeData{Label: "/", Value: 118 * gib, Max: 250 * gib, Unit: "B"})
	g.emit("system.processes", tbl([]string{">PID", "USER", ">CPU%", ">MEM", "COMMAND"},
		[]string{"2210", "mysql", fmt.Sprintf("%.1f", g.wave(38, 15, 40, 1)), "3.1G", "mysqld"},
		[]string{"3341", "www-data", fmt.Sprintf("%.1f", g.wave(21, 10, 30, 0)), "128M", "php-fpm: pool www"},
		[]string{"3342", "www-data", fmt.Sprintf("%.1f", g.wave(18, 10, 31, 1)), "131M", "php-fpm: pool www"},
		[]string{"1180", "www-data", fmt.Sprintf("%.1f", g.wave(6, 3, 44, 0)), "42M", "nginx: worker process"},
		[]string{"905", "root", "1.2", "88M", "dockerd"},
		[]string{"1", "root", "0.1", "12M", "systemd"}))
	g.emit("system.cpu.info", stat("model", "AMD EPYC 7543 32-Core", "clock", "2.8 GHz", "load", "0.84 0.91 0.88",
		"user", "29%", "system", "7%", "iowait", "1%", "idle", "63%"))
	g.emit("system.cpu.cores", tbl([]string{"CPU", ">USE%", ">MHZ"},
		[]string{"cpu0", fmt.Sprintf("%.0f", g.wave(40, 20, 30, 0)), "2800"},
		[]string{"cpu1", fmt.Sprintf("%.0f", g.wave(35, 20, 31, 1)), "2790"},
		[]string{"cpu2", fmt.Sprintf("%.0f", g.wave(30, 20, 32, 2)), "2801"},
		[]string{"cpu3", fmt.Sprintf("%.0f", g.wave(42, 20, 33, 3)), "2799"}))
	g.emit("system.memory.top", tbl([]string{"PROGRAM", ">PROCS", ">MEM", ">% OF RAM", ">BIGGEST"},
		[]string{"mysqld", "1", "3.1G", "19.4%", "3.1G (pid 2210)"},
		[]string{"php-fpm", "20", "2.4G", "15.0%", "131M (pid 3342)"},
		[]string{"redis-server", "1", "612M", "3.7%", "612M (pid 1420)"},
		[]string{"dockerd", "1", "88M", "0.5%", "88M (pid 905)"},
		[]string{"nginx", "5", "74M", "0.5%", "42M (pid 1180)"}))
	g.emit("system.cpu.top", tbl([]string{">PID", ">CPU%", ">MEM", "COMMAND"},
		[]string{"2210", fmt.Sprintf("%.1f", g.wave(38, 15, 40, 1)), "3.1G", "mysqld"},
		[]string{"3341", fmt.Sprintf("%.1f", g.wave(21, 10, 30, 0)), "128M", "php-fpm"},
		[]string{"3342", fmt.Sprintf("%.1f", g.wave(18, 10, 31, 1)), "131M", "php-fpm"},
		[]string{"1180", fmt.Sprintf("%.1f", g.wave(6, 3, 44, 0)), "42M", "nginx"}))
	g.emit("system.memory.info", stat("total", "16.0G", "used", "6.2G", "cache", "7.9G", "free", "1.9G", "swap", "0 / 2.0G"))
	g.emit("system.disk.mounts", tbl([]string{"MOUNT", "DEVICE", ">SIZE", ">USED", ">USE%"},
		[]string{"/", "/dev/nvme0n1p2", "250G", "118G", "47%"},
		[]string{"/var/lib/mysql", "/dev/nvme1n1", "500G", "212G", "42%"}))
	g.emit("system.disk.io", tbl([]string{"DEVICE", ">READ/s", ">WRITE/s", ">BUSY%"},
		[]string{"nvme0n1", "1.2M", "640K", "3"}, []string{"nvme1n1", "8.4M", "11.2M", "18"}))
	g.emit("system.network.ifaces", tbl([]string{"IFACE", ">RX/s", ">TX/s", ">RX TOTAL", ">TX TOTAL", ">ERR"},
		[]string{"eth0", "1.2M", "80K", "412G", "96G", "0"}))
	g.emit("system.network.top", tbl([]string{"CONNECTION", ">RX/s", ">TX/s", ">RX TOTAL", ">TX TOTAL"},
		[]string{"10.0.0.5:51120 → :443", "420K", "30K", "1.1G", "88M"},
		[]string{"10.0.0.9:44018 → :3306", "380K", "1.4M", "2.2G", "9.1G"},
		[]string{"203.0.113.7:60322 → :443", "120K", "9K", "400M", "21M"}))

	g.emit("nginx.status", stat("requests", "2514", "2xx", "2398", "3xx", "41", "4xx", "58", "5xx", "17", "avg", "38 ms", "max", "1240 ms"))
	g.emit("nginx.requests", sev(g.requestRows(now, 14), 1, statusSev))
	g.emit("nginx.slowest", tbl([]string{"time", ">status", "method", "path", ">ms"},
		[]string{now.Add(-40 * time.Second).Format("15:04:05"), "200", "GET", "/reports/monthly", "1240"},
		[]string{now.Add(-95 * time.Second).Format("15:04:05"), "200", "POST", "/api/orders", "860"},
		[]string{now.Add(-3 * time.Minute).Format("15:04:05"), "200", "GET", "/search?q=lamp", "512"}))

	g.emit("apache.stats", stat("version", "Apache/2.4.58 (Ubuntu)", "mpm", "event", "uptime", "6d4h12m0s", "workers", "9 busy / 141 idle",
		"requests/s", fmt.Sprintf("%.1f", g.wave(36, 18, 47, 0.3)), "traffic", "2.1 MiB/s", "requests", "18442071", "sent", "412.0 GiB", "cpu", "14.2%", "load", "0.82 0.64 0.51"))
	g.emit("apache.workers", module.GaugeData{Label: "9 / 150 busy", Value: 9, Max: 150})
	g.emit("apache.scoreboard", tbl([]string{"state", ">workers", ">share"},
		[]string{"_ waiting", "132", "88%"}, []string{"W sending", "6", "4%"}, []string{"K keepalive", "3", "2%"}, []string{". open slot", "9", "6%"}))
	g.webSnapshots("apache", now)

	g.emit("caddy.stats", stat("servers", "2", "sites", "4", "upstreams", "3 (1 failing)", "requests/s", fmt.Sprintf("%.1f", g.wave(52, 24, 43, 0.9)),
		"in flight", "5", "requests", "9120344", "memory", "64.0 MiB", "goroutines", "142", "open fds", "211"))
	g.emit("caddy.sites", tbl([]string{"HOST", "PATH", "SERVER", "LISTEN", "HANDLERS"},
		[]string{"shop.example.com", "/api/*", "srv0", ":443", "reverse_proxy"},
		[]string{"shop.example.com", "", "srv0", ":443", "encode, headers, reverse_proxy"},
		[]string{"static.example.com", "", "srv0", ":443", "encode, file_server"},
		[]string{"*", "", "srv1", ":80", "static_response"}))
	g.emit("caddy.upstreams", sev(tbl([]string{"UPSTREAM", ">IN FLIGHT", ">FAILS"},
		[]string{"127.0.0.1:8000", "3", "0"}, []string{"127.0.0.1:8001", "2", "0"}, []string{"127.0.0.1:9000", "0", "14"}), 2, func(s string) module.Severity {
		if s != "0" {
			return module.SevWarn
		}
		return module.SevNone
	}))
	g.webSnapshots("caddy", now)
	g.webSnapshots("litespeed", now)

	g.emit("supervisor.stats", stat("version", "4.2.5", "state", "RUNNING", "pid", "812", "running", "5", "backoff", "1", "fatal", "1", "restarts seen", "3"))
	g.emit("supervisor.health", module.GaugeData{Label: "5 / 7 running", Value: 5, Max: 7, Severity: module.SevWarn})
	g.emit("supervisor.processes", sev(tbl([]string{"PROGRAM", "STATE", ">PID", ">UPTIME", ">RESTARTS", "INFO"},
		[]string{"horizon", "RUNNING", "2210", "6d4h12m0s", "", ""},
		[]string{"queue-worker:00", "RUNNING", "2231", "3h20m5s", "1", ""},
		[]string{"queue-worker:01", "RUNNING", "2232", "3h20m5s", "1", ""},
		[]string{"scheduler", "RUNNING", "2240", "6d4h12m0s", "", ""},
		[]string{"websockets", "RUNNING", "2255", "41m2s", "1", ""},
		[]string{"mailer", "BACKOFF", "", "", "", "Exited too quickly (process log may have details)"},
		[]string{"importer", "FATAL", "", "", "", "can't find command '/srv/app/import'"}), 1, supervisorSev))
	g.emit("supervisor.problems", sev(tbl([]string{"PROGRAM", "STATE", ">SINCE", "WHY"},
		[]string{"mailer", "BACKOFF", "2s ago", "Exited too quickly (process log may have details)"},
		[]string{"importer", "FATAL", "12m0s ago", "can't find command '/srv/app/import'"}), 1, supervisorSev))

	g.emit("rabbitmq.stats", stat("cluster", "rabbit@mq-01", "version", "3.13.7 (erlang 26.2.5)", "queues", "14", "connections", "38", "channels", "61", "consumers", "22", "ready", "2104", "unacked", "312"))
	g.emit("rabbitmq.memory", module.GaugeData{Label: "412 MiB / 6.4 GiB", Value: 412, Max: 6554})
	g.emit("rabbitmq.fds", module.GaugeData{Label: "118 / 1048576 fds", Value: 118, Max: 1048576})
	g.emit("rabbitmq.queues", sev(tbl([]string{"QUEUE", "VHOST", "STATE", ">READY", ">UNACKED", ">IN/s", ">OUT/s", ">CONSUMERS", ">MEMORY"},
		[]string{"emails", "/", "running", "1840", "120", "92.0", "88.4", "4", "18 MiB"},
		[]string{"orders", "/", "running", "210", "180", "64.2", "63.9", "6", "6.1 MiB"},
		[]string{"reports", "/", "running", "54", "12", "3.1", "3.0", "2", "1.2 MiB"},
		[]string{"dead-letters", "/", "running", "0", "0", "", "", "0", "88 KiB"}), 2, func(s string) module.Severity {
		if s != "running" {
			return module.SevError
		}
		return module.SevNone
	}))
	g.emit("rabbitmq.queue", stat("queue", "emails", "vhost", "/", "state", "running", "type", "classic", "durable", "true", "node", "rabbit@mq-01", "messages", "1960",
		"ready", "1840", "unacked", "120", "consumers", "4", "publish/s", "92.0", "deliver/s", "88.4", "ack/s", "88.1", "redeliver/s", "0.2", "memory", "18 MiB"))
	g.emit("rabbitmq.connections", tbl([]string{"CLIENT", "USER", "VHOST", "STATE", ">CHANNELS", ">RECV/s", ">SEND/s"},
		[]string{"app-web-1", "shop", "/", "running", "4", "42 KiB", "9 KiB"},
		[]string{"worker-emails", "shop", "/", "running", "6", "3 KiB", "61 KiB"},
		[]string{"10.0.0.9:51422", "admin", "/", "running", "1", "0 B", "0 B"}))
	g.emit("rabbitmq.consumers", tbl([]string{"QUEUE", "VHOST", "TAG", "CHANNEL", ">PREFETCH", "ACK", "ACTIVE"},
		[]string{"emails", "/", "amq.ctag-x1", "10.0.0.5:51120 -> 10.0.0.2:5672 (1)", "20", "yes", "yes"},
		[]string{"orders", "/", "amq.ctag-x2", "10.0.0.6:44018 -> 10.0.0.2:5672 (2)", "10", "yes", "yes"}))
	g.emit("rabbitmq.exchanges", tbl([]string{"EXCHANGE", "VHOST", "TYPE", ">IN/s", ">OUT/s"},
		[]string{"app.events", "/", "topic", "184.0", "190.2"}, []string{"(AMQP default)", "/", "direct", "64.2", "64.2"}))
	g.emit("rabbitmq.nodes", tbl([]string{"NODE", "STATE", ">UPTIME", ">MEMORY", ">DISK FREE", ">FDS", ">SOCKETS", ">PROCS", "ALARMS"},
		[]string{"rabbit@mq-01", "running", "12d4h3m0s", "412 MiB / 6.4 GiB", "88 GiB", "118 / 1048576", "41 / 943626", "812 / 1048576", ""}))

	g.emit("kafka.stats", stat("cluster", "5L6g3nShT-eMCtK--X86sw", "brokers", "3", "topics", "12", "partitions", "48", "under-replicated", "1", "offline", "0", "groups", "5", "total lag", "1840"))
	g.emit("kafka.brokers", tbl([]string{">ID", "ADDRESS", "RACK", "ROLE", ">LEADS", ">HOLDS"},
		[]string{"1", "kafka-1:9092", "a", "controller", "16", "32"}, []string{"2", "kafka-2:9092", "b", "", "16", "32"}, []string{"3", "kafka-3:9092", "c", "", "16", "32"}))
	g.emit("kafka.topics", sev(tbl([]string{"TOPIC", ">PARTS", ">RF", ">MESSAGES", ">IN/s", ">URP"},
		[]string{"orders", "12", "2", "18420311", "212.4", "0"}, []string{"events", "24", "2", "92311840", "168.0", "1"},
		[]string{"emails", "3", "2", "412030", "31.2", "0"}, []string{"audit", "3", "2", "88120", "", "0"}), 5, func(s string) module.Severity {
		if s != "0" {
			return module.SevWarn
		}
		return module.SevNone
	}))
	g.emit("kafka.partitions", tbl([]string{">PART", ">LEADER", "REPLICAS", "IN SYNC", ">START", ">END", ">MESSAGES"},
		[]string{"0", "1", "1,2", "1,2", "0", "1535026", "1535026"}, []string{"1", "2", "2,3", "2,3", "0", "1535290", "1535290"},
		[]string{"2", "3", "3,1", "3", "0", "1534802", "1534802"}))
	g.emit("kafka.problems", tbl([]string{"TOPIC", ">PART", ">LEADER", "REPLICAS", "IN SYNC", "WHY"},
		[]string{"events", "7", "3", "3,1", "3", "under-replicated"}))
	g.emit("kafka.groups", tbl([]string{"GROUP", "STATE", ">MEMBERS", "TOPICS", ">LAG"},
		[]string{"billing", "Empty", "0", "orders", "1500"}, []string{"search-indexer", "Stable", "4", "events", "336"},
		[]string{"mailer", "Stable", "2", "emails", "4"}, []string{"audit-sink", "Stable", "1", "audit", "0"}))
	g.emit("kafka.lag", tbl([]string{"GROUP", "TOPIC", ">PART", ">COMMITTED", ">END", ">LAG"},
		[]string{"billing", "orders", "0", "1534802", "1536302", "1500"}, []string{"search-indexer", "events", "7", "3842011", "3842290", "279"},
		[]string{"search-indexer", "events", "9", "3841120", "3841177", "57"}, []string{"mailer", "emails", "0", "137402", "137406", "4"}))

	g.emit("laravel.app", stat("app", "Shop", "env", "production", "debug", "off", "url", "https://shop.example.com", "laravel", "11.31.0 (horizon, livewire, sanctum)",
		"database", "mysql @ db:3306/shop", "failed jobs", "3", "migrations", "2 pending", "scheduler", "4 tasks, run by schedule:work", "queue", "redis", "cache", "redis", "session", "redis", "log", "daily", "cached", "config, routes, events",
		"workers", "horizon ×1, queue:work --queue=emails ×2, schedule:work ×1"))
	g.emit("laravel.levels", stat("error", "7", "warning", "31", "info", "412", "critical", "1"))
	g.emit("laravel.exceptions", sev(tbl([]string{"LEVEL", ">COUNT", ">LAST", "WHAT"},
		[]string{"error", "4", "2m", "UniqueConstraintViolationException: SQLSTATE[23000]: Duplicate entry '?' for key 'users_email_unique' at app/Models/User.php:88"},
		[]string{"error", "2", "9m", "ConnectException: cURL error 28: Operation timed out at vendor/guzzlehttp/guzzle/src/Handler/CurlFactory.php:210"},
		[]string{"critical", "1", "14m", "Payment gateway down"},
		[]string{"warning", "27", "1m", "Cache miss storm for products:{n}"}), 0, func(s string) module.Severity {
		switch s {
		case "error", "critical":
			return module.SevError
		}
		return module.SevWarn
	}))
	g.emit("laravel.queues", tbl([]string{"QUEUE", ">READY", ">DELAYED", ">RESERVED"},
		[]string{"emails", "1840", "12", "4"}, []string{"default", "212", "0", "6"}, []string{"reports", "3", "40", "1"}))
	g.emit("laravel.workers", tbl([]string{"PROCESS", ">COUNT", ">MEMORY"},
		[]string{"horizon", "1", "62.1 MiB"}, []string{"queue:work --queue=emails", "2", "98.4 MiB"}, []string{"schedule:work", "1", "46.0 MiB"}))

	g.emit("laravel.failed", sev(tbl([]string{"FAILED", "QUEUE", "JOB", "ERROR"},
		[]string{"14:02:11", "emails", "SendInvoice", "Swift_TransportException: Connection could not be established with host smtp.example.com:587"},
		[]string{"13:48:40", "default", "SyncStock", "GuzzleHttp\\Exception\\ConnectException: cURL error 28: Operation timed out"},
		[]string{"11:15:03", "reports", "BuildMonthlyReport", "Illuminate\\Queue\\MaxAttemptsExceededException: App\\Jobs\\BuildMonthlyReport has been attempted too many times."}),
		3, func(string) module.Severity { return module.SevError }))
	g.emit("laravel.requests", sev(tbl([]string{"TIME", "METHOD", "URI", ">STATUS", ">MS"},
		[]string{"14:05:52", "GET", "/api/products?page=3", "200", "41"}, []string{"14:05:51", "POST", "/api/cart/items", "201", "88"},
		[]string{"14:05:49", "GET", "/api/orders/8123", "200", "212"}, []string{"14:05:44", "POST", "/api/checkout", "500", "1840"},
		[]string{"14:05:40", "GET", "/api/products/9999", "404", "17"}, []string{"14:05:38", "GET", "/", "200", "63"}),
		3, func(s string) module.Severity {
			switch {
			case strings.HasPrefix(s, "5"):
				return module.SevError
			case strings.HasPrefix(s, "4"):
				return module.SevWarn
			}
			return module.SevNone
		}))
	g.emit("laravel.queries", tbl([]string{">TOTAL ms", ">COUNT", ">MAX ms", "SQL"},
		[]string{"8420", "212", "310", "select * from `orders` where `user_id` = ? order by `created_at` desc"},
		[]string{"3150", "64", "1210", "select `products`.*, count(`reviews`.`id`) as `reviews_count` from `products` left join `reviews` on ..."},
		[]string{"980", "400", "12", "select * from `settings` where `key` = ? limit 1"}))
	g.emit("laravel.jobs", sev(tbl([]string{"TIME", "STATUS", "QUEUE", "JOB"},
		[]string{"14:05:50", "processed", "emails", "SendInvoice"}, []string{"14:05:47", "processed", "default", "SyncStock"},
		[]string{"14:05:31", "failed", "reports", "BuildMonthlyReport"}, []string{"14:05:20", "pending", "emails", "SendWelcomeMail"}),
		1, func(s string) module.Severity {
			if s == "failed" {
				return module.SevError
			}
			return module.SevNone
		}))
	g.emit("laravel.schedule", tbl([]string{"COMMAND", "WHEN", "FLAGS", "LAST RAN"},
		[]string{"queue:prune-batches", "daily", "", "00:00:01"}, []string{"reports:hourly", "hourly", "no overlap", "14:00:02"},
		[]string{"SyncStock", "every five minutes", "", "14:05:00"}, []string{"backup:run", "daily at 03:00", "one server", "03:00:04"}))
	g.emit("laravel.migrations", sev(tbl([]string{"MIGRATION", "STATE", ">BATCH", "WRITTEN"},
		[]string{"2026_12_09_101500_add_status_to_orders_table", "pending", "", "2026-12-09"},
		[]string{"2026_12_10_081200_create_refunds_table", "pending", "", "2026-12-10"},
		[]string{"2026_11_20_090000_add_index_to_bets_table", "ran", "14", "2026-11-20"},
		[]string{"2026_11_02_143000_create_job_batches_table", "ran", "13", "2026-11-02"},
		[]string{"2026_10_15_120000_create_jackpots_table", "ran", "13", "2026-10-15"}),
		1, func(s string) module.Severity {
			switch s {
			case "pending":
				return module.SevWarn
			case "ran":
				return module.SevOK
			}
			return module.SevNone
		}))
	g.emit("laravel.sessions", stat("active (5m0s)", fmt.Sprintf("%.0f", g.wave(48, 20, 90, 0.2)), "logged in", "31", "guests", "17", "stored", "2840"))
	g.emit("laravel.batches", tbl([]string{"BATCH", ">DONE", ">FAILED", "STATE", ">STARTED"},
		[]string{"Import products", "6200/10000 62%", "0", "running", "4m"}, []string{"Send newsletter", "12000/12000 100%", "3", "finished with failures", "2h"},
		[]string{"Rebuild search index", "800/5000 16%", "0", "cancelled", "1d"}))
	g.emit("laravel.mail", tbl([]string{"TIME", "TO", "SUBJECT", "MAILABLE"},
		[]string{"14:04:12", "anna@example.com", "Your invoice #8123", "InvoiceMail"}, []string{"13:51:40", "tom@example.com", "Welcome to Shop", "WelcomeMail"}))

	g.emit("mongodb.stats", stat("server", "MongoDB 7.0.14 (primary of rs0)", "uptime", "31d 2h 5m",
		"operations", fmt.Sprintf("%.0f/s  (query 820, insert 210, update 190, delete 12, getmore 40, command 120)", g.wave(1400, 600, 38, 0.5)),
		"connections", "140 open, 51060 available", "cache", "9.8 GB of 14.0 GB (70%), 410.2 MB dirty", "memory", "11.2 GB resident",
		"network", "in 1.2 MB/s, out 6.8 MB/s", "cursors", "12 open, 0 timed out"))
	g.emit("mongodb.operations", tbl([]string{">OPID", "USER", "CLIENT", "OP", "NAMESPACE", ">TIME", "PLAN", "COMMAND"},
		[]string{"88121", "shop", "10.0.0.5:51822", "command", "shop.orders", "7.4s", "COLLSCAN", "{aggregate: orders, pipeline: [{$match: {created: {$gt: ?}}}, {$group: {_id: ?, total: {$sum: ?}}}]}"},
		[]string{"88140", "shop", "10.0.0.9:40112", "update", "shop.stock", "0.9s", "IXSCAN { sku: 1 }", "{update: stock, updates: [{q: {sku: ?}, u: {$inc: {qty: ?}}}]}"},
		[]string{"88155", "shop", "10.0.0.5:51830", "query", "shop.customers", "0.1s", "IXSCAN { _id: 1 }", "{find: customers, filter: {_id: ?}}"}))
	g.emit("mongodb.slow", tbl([]string{"TIME", ">MS", "OP", "NAMESPACE", "PLAN", ">EXAMINED/RETURNED", "USER", "COMMAND"},
		[]string{"14:04:12", "7412", "command", "shop.orders", "COLLSCAN", "12000000/48", "shop@admin", "{aggregate: orders, pipeline: [{$match: {created: {$gt: ?}}}, {$group: {_id: ?, total: {$sum: ?}}}]}"},
		[]string{"14:03:51", "1820", "query", "shop.orders", "COLLSCAN", "12000000/1", "shop@admin", "{find: orders, filter: {email: ?}}"},
		[]string{"14:03:20", "240", "update", "shop.stock", "IXSCAN { sku: 1 }", "1/1", "shop@admin", "{update: stock, updates: [{q: {sku: ?}, u: {$inc: {qty: ?}}}]}"}))
	g.emit("mongodb.databases", tbl([]string{"DATABASE", ">SIZE ON DISK"},
		[]string{"shop", "148.2 GB"}, []string{"analytics", "12.4 GB"}, []string{"admin", "100.0 KB"}, []string{"local", "9.1 GB"}))
	g.emit("mongodb.collections", tbl([]string{"COLLECTION", ">DOCUMENTS", ">DATA", ">STORAGE", ">INDEXES", ">AVG DOC"},
		[]string{"shop.order_items", "48200000", "31.0 GB", "18.2 GB", "6.1 GB (3)", "672 B"},
		[]string{"shop.orders", "12000000", "9.4 GB", "5.1 GB", "2.2 GB (4)", "820 B"},
		[]string{"shop.customers", "810000", "300.0 MB", "180.0 MB", "96.0 MB (2)", "388 B"}))
	g.emit("mongodb.replication", stat("set", "rs0", "mongo-1:27017 (this node)", "primary", "mongo-2:27017", "secondary, 0ms behind",
		"mongo-3:27017", "secondary, 1.0s behind", "oplog window", "31h 12m (how long a member may be away and still catch up)"))
	g.emit("postgres.stats", stat("server", "PostgreSQL 16.3", "uptime", "12d 4h 10m", "transactions", fmt.Sprintf("%.0f/s  (rollbacks 0.4/s)", g.wave(920, 400, 42, 0.5)),
		"cache hit rate", "99.2%", "deadlocks", "0", "temp files", "14  (310.0 MB written)", "connections", "64 of 200  (6 active, 1 idle in transaction, 57 idle)",
		"idle in transaction", "1 (can hold locks and block vacuum)"))
	g.emit("postgres.queries", tbl([]string{">PID", "USER", "DB", ">TIME", "STATE", "WAIT", "QUERY"},
		[]string{"20311", "shop", "shop", "7.4s", "active", "IO:DataFileRead", "SELECT o.id, SUM(i.qty * i.price) FROM orders o JOIN order_items i ON i.order_id = o.id WHERE o.created_at > '?' GROUP BY o.id"},
		[]string{"20347", "shop", "shop", "41.0s", "idle in tx", "", "UPDATE stock SET qty = qty - 1 WHERE sku = '?'"},
		[]string{"20390", "shop", "shop", "0.1s", "active", "", "SELECT * FROM customers WHERE email = '?'"}))
	g.emit("postgres.locks", tbl([]string{">WAIT", ">WAITING PID", "WAITING QUERY", ">BLOCKED BY", "HOLDER STATE", "HOLDER QUERY"},
		[]string{"12.0s", "20402", "UPDATE stock SET qty = qty + 5 WHERE sku = '?'", "20347", "idle in transaction", "UPDATE stock SET qty = qty - 1 WHERE sku = '?'"}))
	g.emit("postgres.statements", tbl([]string{"STATEMENT", ">CALLS", ">MEAN", ">TOTAL", ">ROWS", ">CACHE"},
		[]string{"SELECT * FROM order_items WHERE order_id = $1", "9812004", "1.1ms", "3h00m", "29400000", "99%"},
		[]string{"SELECT o.id, SUM(i.qty * i.price) FROM orders o JOIN order_items i ON …", "4210", "3.2s", "3h44m", "612000", "81%"},
		[]string{"UPDATE stock SET qty = qty - $1 WHERE sku = $2", "880122", "0.4ms", "5m52s", "880122", "100%"}))
	g.emit("postgres.databases", tbl([]string{"DATABASE", ">SIZE", ">CONN", ">CACHE", ">ROLLBACK", ">DEADLOCKS", ">TEMP"},
		[]string{"shop", "38.4 GB", "61", "99.2%", "0.4%", "0", "310.0 MB"}, []string{"postgres", "7.8 MB", "1", "99.9%", "0.0%", "0", "0 B"}))
	g.emit("postgres.tables", tbl([]string{"TABLE", ">SIZE", ">ROWS", ">DEAD", ">SEQ SCANS", ">IDX SCANS", "VACUUMED"},
		[]string{"order_items", "9.5 GB", "48200000", "310000 (1%)", "12", "9812004", "2h00m ago"},
		[]string{"orders", "3.3 GB", "12000000", "2400000 (17%)", "4210", "880122", "1h12m ago"},
		[]string{"sessions", "420.0 MB", "810000", "310000 (28%)", "52000", "400", "never"}))
	g.emit("postgres.replication", stat("role", "primary", "10.0.0.8", "streaming, async, 112.0 KB behind"))
	g.emit("mysql.stats", stat("queries/s", fmt.Sprintf("%.0f", g.wave(1850, 900, 45, 0.5)), "threads", "9 (4 running)",
		"connections", "47 / 500", "slow queries", "312", "table cache", "98% hit"))
	g.emit("mysql.queries", tbl([]string{">ID", "USER", "DB", ">TIME", "STATE", "QUERY"},
		[]string{"88121", "shop", "shop", "4.8s", "Sending data", "SELECT o.id, SUM(i.qty * i.price) FROM orders o JOIN order_items i ON i.order_id = o.id WHERE o.created_at > ? GROUP BY o.id"},
		[]string{"88140", "shop", "shop", "0.9s", "updating", "UPDATE stock SET qty = qty - ? WHERE sku = ?"},
		[]string{"88155", "shop", "shop", "0.1s", "executing", "SELECT * FROM customers WHERE email = ?"}))
	g.emit("mysql.innodb", stat("buffer pool", "8.0G", "filled", "94%", "dirty", "1.8%", "hit rate", "99.7%", "row reads/s", "48k", "row locks", "2 waiting"))
	g.emit("mysql.commands", stat("select/s", "1420", "insert/s", "180", "update/s", "96", "delete/s", "12", "commit/s", "140", "full scans/s", "3", "tmp tables/s", "11"))
	g.emit("mysql.locks", tbl([]string{">WAIT", ">WAITING", ">BLOCKED BY", "WAITING QUERY", "BLOCKING QUERY"},
		[]string{"3s", "88140", "88102", "UPDATE stock SET qty = qty - ? WHERE sku = ?", "UPDATE stock SET qty = ? WHERE sku = ?"}))
	g.emit("mysql.replication", stat("role", "primary", "replicas", "1 connected", "lag", "0 s"))
	g.emit("mysql.sizes", tbl([]string{"TABLE", ">ROWS", ">DATA", ">INDEX", ">TOTAL"},
		[]string{"shop.order_items", "48.2M", "6.1G", "3.4G", "9.5G"},
		[]string{"shop.orders", "12.0M", "2.2G", "1.1G", "3.3G"},
		[]string{"shop.customers", "810K", "180M", "96M", "276M"}))
	g.emit("mysql.digest", tbl([]string{"STATEMENT", ">COUNT", ">AVG", ">TOTAL", ">EXAM/SENT"},
		[]string{"SELECT * FROM order_items WHERE order_id = ?", "9.8M", "1.1ms", "3h 0m", "1/1"},
		[]string{"SELECT o.id , SUM ( i.qty * i.price ) FROM orders o JOIN …", "4210", "3.2s", "3h 44m", "612k/140"},
		[]string{"UPDATE stock SET qty = qty - ? WHERE sku = ?", "1.2M", "4.0ms", "1h 20m", "1/0"}))

	g.emit("phpfpm.pool", stat("pool", "www", "workers", fmt.Sprintf("%.0f busy / 20", g.wave(6, 4, 33, 0)), "idle", "14",
		"listen queue", "0", "slow requests", "17", "max children reached", "0"))
	g.emit("phpfpm.workers", tbl([]string{">PID", "STATE", ">TIME", ">CPU%", ">MEM", "REQUEST"},
		[]string{"3341", "Running", "0.8s", "41", "128M", "POST /api/orders"},
		[]string{"3342", "Running", "0.2s", "22", "131M", "GET /products/42"},
		[]string{"3347", "Idle", "", "0", "124M", "GET /"},
		[]string{"3350", "Idle", "", "0", "126M", "GET /api/cart"}))
	g.emit("phpfpm.top", tbl([]string{"PATH", ">COUNT", ">AVG ms", ">5xx"},
		[]string{"/api/orders/{id}", "812", "96", "3"},
		[]string{"/products/{id}", "640", "41", "0"},
		[]string{"/api/cart", "412", "22", "0"},
		[]string{"/reports/monthly", "12", "1240", "1"}))
	g.emit("phpfpm.pools", tbl([]string{"POOL", ">BUSY", ">QUEUE", ">REQ/s", ">SLOW", ">MEM"},
		[]string{"www", "6/20", "0", "38", "17", "1.9G"}, []string{"admin", "1/5", "0", "2", "0", "210M"}))

	g.emit("redis.stats", stat("server", "redis 7.2.4 (standalone)", "role", "master", "uptime", "21d 4h", "clients", "38 (0 blocked)",
		"ops/s", fmt.Sprintf("%.1fk", g.wave(5200, 2500, 38, 0)/1000), "hit rate", "96%", "memory", "412M / 1.0G", "keys", "1.2M", "pub/sub", "4 channels, 0 patterns", "evicted", "0", "expired", "88k", "rejected", "0"))
	g.emit("redis.keys", tbl([]string{"DB", ">KEYS", ">EXPIRES", ">AVG TTL"},
		[]string{"db0", "1.1M", "860k", "2h 14m"}, []string{"db1", "82k", "0", "-"}, []string{"db2", "3.1k", "3.1k", "9m 40s"}))
	g.emit("redis.commands", tbl([]string{"COMMAND", ">CALLS", ">PER CALL", ">TOTAL", ">SHARE", ">FAILED"},
		[]string{"GET", "412M", "2µs", "14m", "38.2%", "0"}, []string{"ZADD", "8.1M", "41µs", "5.5m", "15.1%", "0"},
		[]string{"HGETALL", "22M", "12µs", "4.4m", "12.0%", "0"}, []string{"SET", "61M", "3µs", "3.0m", "8.3%", "2"},
		[]string{"EVALSHA", "1.9M", "92µs", "2.9m", "7.9%", "17"}))
	g.emit("redis.clientlist", tbl([]string{">ID", "ADDRESS", "NAME", ">AGE", ">IDLE", ">DB", "LAST COMMAND", ">MEMORY"},
		[]string{"4412", "10.0.0.5:51120", "worker-1", "3d 2h", "0s", "0", "get", "22K"},
		[]string{"4413", "10.0.0.5:51122", "worker-2", "3d 2h", "0s", "0", "zadd", "22K"},
		[]string{"4510", "10.0.0.9:40318", "horizon", "1d 1h", "1s", "1", "blpop", "36K"},
		[]string{"9001", "127.0.0.1:55012", "stacktop", "9m 2s", "0s", "0", "client|list", "23K"}))
	g.emit("redis.memory.info", stat("used", "412M", "resident (rss)", "468M", "peak", "611M", "dataset", "380M", "fragmentation", "1.14", "maxmemory", "1.0G", "policy", "allkeys-lru", "lazyfree pending", "0"))
	g.emit("redis.persistence", stat("last save", "4m 12s ago", "changes since", "1.2k", "background save", "ok", "saving now", "no", "append-only file", "yes", "aof write", "ok"))
	g.emit("redis.replication", stat("role", "master", "replicas", "1", "replica", "10.0.0.9:6379 online lag 0s"))
	g.emit("redis.channels", tbl([]string{"CHANNEL", ">SUBSCRIBERS"},
		[]string{"notifications", "38"}, []string{"orders.new", "6"}, []string{"orders.paid", "6"}, []string{"cache.invalidate", "4"}))
	g.emit("redis.streams", tbl([]string{"STREAM", ">LENGTH", ">GROUPS", "FIRST ID", "LAST ID", ">LAST ENTRY"},
		[]string{"jobs", "1.2k", "2", "1796843006036-0", "1796843045140-0", "0s ago"},
		[]string{"audit", "88k", "1", "1796000000000-0", "1796843044000-0", "1s ago"}))
	g.emit("redis.consumers", tbl([]string{"STREAM", "GROUP", ">CONSUMERS", ">PENDING", ">LAG", "LAST DELIVERED"},
		[]string{"jobs", "workers", "4", "12", "3", "1796843045100-0"},
		[]string{"jobs", "mailer", "2", "2.4k", "1.1k", "1796843001000-0"},
		[]string{"audit", "archiver", "1", "0", "0", "1796843044000-0"}))
	g.emit("redis.errors", tbl([]string{"ERROR", ">COUNT"}, []string{"ERR", "17"}, []string{"WRONGTYPE", "3"}))
	g.emit("docker.containers", tbl([]string{"NAME", "IMAGE", "STATUS", ">CPU%", ">MEM", ">MEM%"},
		[]string{"shop-php", "shop/php:8.3-fpm", "Up 3 days", fmt.Sprintf("%.1f", g.wave(40, 15, 30, 0)), "412M", "5.1"},
		[]string{"shop-nginx", "nginx:1.28", "Up 3 days", "2.1", "38M", "0.5"},
		[]string{"shop-redis", "redis:7", "Up 3 days", "0.6", "64M", "0.8"},
		[]string{"shop-mysql", "percona:8.0", "Up 3 days", fmt.Sprintf("%.1f", g.wave(35, 15, 40, 1)), "3.1G", "19.4"}))
	g.emit("systemd.services", sev(tbl([]string{"UNIT", "STATE", "DESCRIPTION"},
		[]string{"backup.service", "failed", "Nightly backup"},
		[]string{"nginx.service", "active", "A high performance web server"},
		[]string{"mysql.service", "active", "MySQL Community Server"},
		[]string{"php8.3-fpm.service", "active", "The PHP 8.3 FastCGI Process Manager"},
		[]string{"redis-server.service", "active", "Advanced key-value store"}), 1, func(s string) module.Severity {
		if s == "failed" {
			return module.SevError
		}
		return module.SevOK
	}))
	g.emit("systemd.unit", stat("unit", "php8.3-fpm.service", "state", "active (running)", "since", "3 days ago", "memory", "1.9G", "tasks", "22"))
}

func (g *gen) requestRows(now time.Time, n int) module.TableData {
	paths := []string{"/", "/products/42", "/api/cart", "/api/orders", "/login", "/search?q=lamp", "/missing", "/api/orders/812"}
	td := module.TableData{Columns: tbl([]string{"time", ">status", "method", "path", ">ms"}).Columns}
	for i := 0; i < n; i++ {
		p := paths[(g.n*3+i*5)%len(paths)]
		status, ms := "200", 8+g.r.IntN(90)
		switch p {
		case "/missing":
			status = "404"
		case "/api/orders/812":
			status, ms = "502", 30
		case "/login":
			status = "302"
		}
		method := "GET"
		if p == "/api/orders" || p == "/login" {
			method = "POST"
		}
		td.Rows = append(td.Rows, []module.Cell{{Text: now.Add(-time.Duration(i) * 700 * time.Millisecond).Format("15:04:05")},
			{Text: status}, {Text: method}, {Text: p}, {Text: fmt.Sprint(ms)}})
	}
	return td
}

// logs emits one new line to every log widget that is on screen.
func (g *gen) logs(t time.Time) {
	line := func(id, src string, lvl module.Level, text string) {
		if g.want(id) {
			g.rt.Emit.Emit(id, module.LogLine{Time: t, Level: lvl, Source: src, Text: text})
		}
	}
	line("mysql.history", g.pick([]string{"shop@10.0.0.5", "shop@10.0.0.9", "admin@127.0.0.1"}), module.LevelInfo,
		g.pick([]string{"   1.1ms  rows 1/1  SELECT * FROM order_items WHERE order_id = ?",
			"   0.4ms  rows 1/1  SELECT * FROM customers WHERE email = ?",
			"   4.0ms  rows 1/0  UPDATE stock SET qty = qty - ? WHERE sku = ?",
			"   2.2ms  rows 12/12  SELECT id, name, price FROM products WHERE category_id = ? ORDER BY name"}))
	if g.r.IntN(12) == 0 {
		g.rare(t)
	}
	line("apache.access", "apache.access", module.LevelInfo, g.pick([]string{
		`10.0.0.5 - - [09/Dec/2026:10:14:02 +0000] "GET /products/42 HTTP/1.1" 200 5120`,
		`10.0.0.9 - - [09/Dec/2026:10:14:03 +0000] "POST /api/orders HTTP/1.1" 201 312`,
		`203.0.113.7 - - [09/Dec/2026:10:14:03 +0000] "GET /api/cart HTTP/1.1" 200 884`}))
	line("litespeed.access", "litespeed.access", module.LevelInfo, g.pick([]string{
		`10.0.0.5 - - [09/Dec/2026:10:14:02 +0000] "GET /shop/products HTTP/1.1" 200 6144`,
		`203.0.113.7 - - [09/Dec/2026:10:14:03 +0000] "GET /wp-login.php HTTP/1.1" 200 1820`}))
	line("caddy.access", "caddy.access", module.LevelInfo, g.pick([]string{
		"10.0.0.5 GET shop.example.com/products/42 200 5.0 KiB 12ms",
		"10.0.0.9 POST api.example.com/api/orders 201 312 B 96ms",
		"203.0.113.7 GET shop.example.com/missing 404 1.1 KiB 3ms"}))
	line("supervisor.logs", g.pick([]string{"horizon.out", "queue-worker.out", "scheduler.out"}), module.LevelInfo, g.pick([]string{
		"[2026-12-09 10:14:02][4812] Processing: App\\Jobs\\SendInvoice", "[2026-12-09 10:14:02][4812] Processed:  App\\Jobs\\SendInvoice", "Running scheduled command: inspire"}))
	line("supervisor.events", "supervisord", module.LevelInfo, g.pick([]string{"success: horizon entered RUNNING state, process has stayed up for > than 1 seconds (startsecs)", "exited: queue-worker_00 (exit status 0; expected)", "spawned: 'queue-worker_00' with pid 2231"}))
	line("rabbitmq.log", "rabbitmq", module.LevelInfo, g.pick([]string{"accepting AMQP connection 10.0.0.5:51120 -> 10.0.0.2:5672", "connection 10.0.0.9:44018 -> 10.0.0.2:5672 (app-web-1): user 'shop' authenticated and granted access to vhost '/'", "closing AMQP connection 10.0.0.9:44018 -> 10.0.0.2:5672 (app-web-1)"}))
	line("laravel.log", "laravel.production", module.LevelInfo, g.pick([]string{"Order 8123 paid", "Queued App\\Jobs\\SendInvoice", "Cache cleared for products:42", "User 412 logged in"}))
	line("phpfpm.access", "www", module.LevelInfo, g.pick([]string{"GET /products/42 200 41ms 6M", "POST /api/orders 201 96ms 8M", "GET /api/cart 200 22ms 4M"}))
	line("logs.stream", g.pick([]string{"laravel.log", "syslog", "nginx.error"}), module.LevelInfo,
		g.pick([]string{"local.INFO: order 8123 paid", "Started Session 412 of User deploy.", "queue: processed App\\Jobs\\SendInvoice in 212ms", "cron: (www-data) CMD (php artisan schedule:run)"}))
	line("redis.messages", g.pick([]string{"orders.new", "orders.paid", "notifications"}), module.LevelInfo,
		g.pick([]string{`{"order": 8123, "total": 49.90}`, `{"order": 8124, "status": "paid"}`, `{"user": 42, "text": "your order shipped"}`}))
	line("redis.slowlog", g.pick([]string{"worker-1", "horizon"}), module.LevelWarn, g.pick([]string{"  12.4ms  HGETALL user:session:8123", "  31.0ms  ZRANGE leaderboard … (3 more)", " 104.2ms  EVALSHA … (4 more)"}))
	line("docker.logs", "shop-php", module.LevelInfo, g.pick([]string{"[INFO] request handled in 41ms", "[INFO] cache hit products:42", "[INFO] queue: job done"}))
	line("system.network.conns", "tcp", module.LevelInfo, g.pick([]string{"open  10.0.0.5:51120 → :443 eth0", "close 10.0.0.9:44018 → :3306 eth0", "open  203.0.113.7:60400 → :443 eth0"}))
}

// rare emits the slow queries and errors that make the screen interesting.
func (g *gen) rare(t time.Time) {
	line := func(id, src string, lvl module.Level, text string) {
		if g.want(id) {
			g.rt.Emit.Emit(id, module.LogLine{Time: t, Level: lvl, Source: src, Text: text})
		}
	}
	line("mysql.slow", "shop", module.LevelWarn, "  4.8s  rows 612000/140  SELECT o.id, SUM(i.qty * i.price) FROM orders o JOIN order_items i ON i.order_id = o.id WHERE o.created_at > ? GROUP BY o.id")
	line("nginx.errors", "nginx.error", module.LevelError, "connect() failed (111: Connection refused) while connecting to upstream, client: 203.0.113.7, request: \"GET /api/orders/812 HTTP/1.1\"")
	line("apache.errors", "apache.error", module.LevelError, "[proxy_fcgi:error] [pid 2210] [client 203.0.113.7:51214] AH01071: Got error 'Primary script unknown'")
	line("litespeed.errors", "litespeed", module.LevelWarn, "2026-12-09 10:14:02.118 [WARN] [203.0.113.7:51214] [shop] lsphp process was killed: out of memory")
	line("caddy.errors", "caddy.error", module.LevelError, `http.log.error.log0: dial tcp 127.0.0.1:9000: connect: connection refused host="api.example.com" status=502`)
	line("laravel.log", "laravel.production", module.LevelError, "UniqueConstraintViolationException: SQLSTATE[23000]: Duplicate entry 'a@b.c' for key 'users_email_unique' at app/Models/User.php:88  (+23 trace lines)")
	line("phpfpm.slow", "www", module.LevelWarn, "[pool www] pid 3341 script_filename = /var/www/shop/public/index.php  app.php:88 App\\Report->build()")
	line("mysql.errors", "mysql", module.LevelWarn, "[Warning] Aborted connection 88102 to db: 'shop' user: 'shop' host: '10.0.0.9' (Got timeout reading communication packets)")
	line("phpfpm.errors", "php-fpm", module.LevelError, "PHP Fatal error:  Allowed memory size of 134217728 bytes exhausted in /var/www/shop/app/Report.php on line 212")
}

// webPoints emits the sparklines every access-log based web module has.
func (g *gen) webPoints(prefix string, base, amp float64) {
	r := g.wave(base, amp, 50, 0.7)
	g.spark(prefix+".traffic", fmt.Sprintf("%.1f req/s", r), r, "req/s")
	b := g.wave(2.4e6, 9e5, 38, 0.2)
	g.spark(prefix+".bandwidth", module.FormatBytes(b)+"/s", b, "B/s")
}

// webSnapshots emits the tables every access-log based web module has.
func (g *gen) webSnapshots(prefix string, now time.Time) {
	g.emit(prefix+".status", stat("requests", "2514", "2xx", "2398", "3xx", "41", "4xx", "58", "5xx", "17", "avg", "38 ms", "max", "1240 ms"))
	g.emit(prefix+".requests", sev(g.requestRows(now, 14), 1, statusSev))
	g.emit(prefix+".slowest", tbl([]string{"time", ">status", "method", "path", ">ms"},
		[]string{now.Add(-40 * time.Second).Format("15:04:05"), "200", "GET", "/reports/monthly", "1240"},
		[]string{now.Add(-95 * time.Second).Format("15:04:05"), "200", "POST", "/api/orders", "860"},
		[]string{now.Add(-3 * time.Minute).Format("15:04:05"), "200", "GET", "/search", "512"}))
	g.emit(prefix+".codes", sev(tbl([]string{">STATUS", ">COUNT"},
		[]string{"200", "11820"}, []string{"304", "2140"}, []string{"302", "310"}, []string{"404", "202"}, []string{"502", "17"}), 0, statusSev))
	g.emit(prefix+".top", tbl([]string{"REQUEST", ">COUNT", ">AVG ms", ">TOTAL", ">5xx"},
		[]string{"GET /api/cart", "4120", "22", "1m30s", "0"},
		[]string{"GET /products/:id", "3260", "41", "2m13s", "0"},
		[]string{"POST /api/orders", "412", "96", "39s", "9"},
		[]string{"GET /", "388", "12", "4s", "0"}))
	g.emit(prefix+".clients", tbl([]string{"CLIENT", ">REQUESTS", ">SENT", ">4xx/5xx"},
		[]string{"10.0.0.5", "5120", "88M", "12"},
		[]string{"203.0.113.7", "910", "21M", "44"},
		[]string{"198.51.100.20", "402", "9M", "0"}))
}

func supervisorSev(s string) module.Severity {
	switch s {
	case "RUNNING":
		return module.SevOK
	case "BACKOFF":
		return module.SevWarn
	case "FATAL":
		return module.SevError
	}
	return module.SevNone
}
