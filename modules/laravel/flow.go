package laravel

import (
	"fmt"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// storeNode names the map node of a Laravel driver ("pgsql" is "postgres",
// "database" is whatever DB_CONNECTION is). Drivers that are not a service of
// their own (file, array, sync, sqlite) have no node.
func storeNode(driver, dbNode string) string {
	switch driver {
	case "mysql", "mariadb":
		return "mysql"
	case "pgsql":
		return "postgres"
	case "mongodb":
		return "mongodb"
	case "redis", "memcached", "rabbitmq", "sqs", "kafka":
		return driver
	case "database":
		return dbNode
	}
	return ""
}

// flowOf is the application's part of the traffic map. Everything here comes
// from the configuration (.env), so the links are known to exist but their
// traffic is not measured: Rate -1. The web server and the database modules
// report the numbers on either end.
func flowOf(env map[string]string, comp composerInfo, workers int, errsPerMin int) module.FlowData {
	var out module.FlowData
	db := storeNode(get(env, "", "DB_CONNECTION"), "")
	queue := get(env, "sync", "QUEUE_CONNECTION")
	queueNode := storeNode(queue, db)

	app := module.FlowNode{ID: "laravel", Label: "laravel", Rate: -1}
	app.Note = fmt.Sprintf("%d errors/min", errsPerMin)
	switch {
	case errsPerMin >= 10:
		app.Severity = module.SevError
	case errsPerMin > 0:
		app.Severity = module.SevWarn
	}
	out.Nodes = append(out.Nodes, app)

	octane := false
	for _, p := range comp.Packages {
		octane = octane || p == "octane"
	}
	if !octane { // Octane serves requests itself, without php-fpm
		out.Links = append(out.Links, module.FlowLink{From: "phpfpm", To: "laravel", Rate: -1})
	}
	seen := map[string]bool{}
	use := func(from, to string) {
		if to != "" && !seen[from+">"+to] {
			seen[from+">"+to] = true
			out.Links = append(out.Links, module.FlowLink{From: from, To: to, Rate: -1})
		}
	}
	use("laravel", db)
	use("laravel", storeNode(get(env, "file", "CACHE_STORE", "CACHE_DRIVER"), db))
	use("laravel", storeNode(get(env, "", "SESSION_DRIVER"), db))
	if queueNode != "" && queue != "sync" {
		use("laravel", queueNode)
		w := module.FlowNode{ID: "workers", Label: "queue workers", Rate: -1, Note: fmt.Sprintf("%d running", workers)}
		if workers == 0 {
			w.Note, w.Severity = "none running here", module.SevWarn
		}
		out.Nodes = append(out.Nodes, w)
		use(queueNode, "workers")
		use("workers", db)
	}
	return out
}
