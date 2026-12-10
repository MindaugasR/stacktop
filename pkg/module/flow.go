package module

// A Flow widget draws how traffic moves through the services of a server:
// clients, a web server, the application, databases, caches, queues. No module
// knows the whole picture. Each reports its own part, under a name for every
// service it can see, and the core joins the parts into one graph.
//
// Joining is by node ID, so two modules that name the same service the same way
// (the web server and the application both say "phpfpm") end up as one box.
// The IDs are the vocabulary of the map; use these where they apply:
//
//	clients                                      the outside world
//	nginx apache caddy litespeed                 web servers
//	phpfpm node python                           application servers
//	laravel                                      the application itself
//	mysql postgres mongodb redis memcached       data stores
//	rabbitmq kafka sqs                           queues and streams
//
// A module only says what it observes: the web server how many requests came in
// and how they ended, the application what it asked of its stores. It never
// guesses a link it cannot see.

// FlowNode is one service.
type FlowNode struct {
	ID    string // joins reports of different modules: "nginx", "mysql"
	Label string // shown in the box; the ID when empty
	// Rate is what the node handles per second (requests, queries, messages),
	// Unit names it: "req/s", "q/s", "msg/s". Rate < 0 means unknown.
	Rate float64
	Unit string
	Note string // one short line under the rate: "6 of 20 workers busy"
	// Outcomes splits what the node handled by result: 2xx, 4xx, 5xx for a web
	// server, fast and slow for a database. Shown as a bar.
	Outcomes []FlowPart
	Severity Severity // colors the box; SevNone is neutral
}

// FlowPart is one slice of a node's outcomes.
type FlowPart struct {
	Label    string
	Rate     float64
	Severity Severity
}

// FlowLink is traffic from one service to another.
type FlowLink struct {
	From, To string // node IDs
	// Rate is the traffic per second; Rate < 0 says the link exists (the
	// application is configured to use that database) but nobody measured it:
	// it is drawn thin and without a number.
	Rate     float64
	Unit     string
	Severity Severity // colors the line: a link that mostly fails is red
}

// FlowData is one module's part of the map.
type FlowData struct {
	Nodes []FlowNode
	Links []FlowLink
}

// WidgetType implements WidgetData.
func (FlowData) WidgetType() WidgetType { return Flow }
