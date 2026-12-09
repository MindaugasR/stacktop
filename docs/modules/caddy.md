# caddy

Detected when a process named `caddy` runs or a `Caddyfile` exists (`/etc/caddy/Caddyfile`,
`/usr/local/etc/caddy/Caddyfile`). stacktop only reads: it calls the admin API with `GET` and
tails log files, it never loads or changes a config. `admin <addr>` and `output file <path>` are
taken from the Caddyfile when present.

Two independent halves; either works without the other.

## Admin API widgets

Default admin address is `http://127.0.0.1:2019`. With `admin off` these widgets stay empty.

| Widget | Type | Data |
|---|---|---|
| `caddy.stats` | stat | servers, sites, upstreams (and failing ones), requests/s, in flight, memory, goroutines |
| `caddy.sites` | table | every host of the running config, its server, listen address and handlers |
| `caddy.upstreams` | table | reverse proxy upstreams: in-flight requests and failures |
| `caddy.rate` | sparkline | requests per second (needs `metrics`) |
| `caddy.inflight` | sparkline | requests being handled now (needs `metrics`) |
| `caddy.latency` | sparkline | average request duration (needs `metrics`) |
| `caddy.memory` | sparkline | resident memory of Caddy |
| `caddy.cpu` | sparkline | CPU used by Caddy (100% = one core) |
| `caddy.goroutines` | sparkline | Go goroutines |

Request metrics are off by default. Turn them on in the Caddyfile:

```caddyfile
{
	servers {
		metrics
	}
}
```

## Log widgets

Caddy logs to stderr unless told otherwise, so give it a file. JSON is the format stacktop reads:

```caddyfile
example.com {
	log {
		output file /var/log/caddy/access.log
		format json
	}
}
```

| Widget | Type | Data |
|---|---|---|
| `caddy.requests` | table | latest requests, newest first |
| `caddy.traffic` | sparkline | requests per second (from the log) |
| `caddy.bandwidth` | sparkline | bytes sent per second (from the log) |
| `caddy.status` | stat | 2xx/3xx/4xx/5xx and avg/max time over the last minute |
| `caddy.codes` | table | exact status codes of the last 5 minutes |
| `caddy.slowest` | table | slowest requests of the last 5 minutes |
| `caddy.top` | table | busiest paths of the last 5 minutes (ids like `/products/42` are grouped) |
| `caddy.clients` | table | busiest client addresses of the last 5 minutes |
| `caddy.access` | logstream | the access log as one readable line per request |
| `caddy.errors` | logstream | Caddy's runtime log: every record that is not an access record |

Durations are always there (Caddy logs `duration`), so `caddy.slowest` needs no extra setup.

## Config (`modules.caddy`)

```yaml
modules:
  caddy:
    admin: http://127.0.0.1:2019     # the admin endpoint
    interval: 2s                     # how often the admin API is read
    access_log: /var/log/caddy/access.log   # JSON; also used for errors unless error_log is set
    error_log: auto
    ignore_paths: ["/health", "/static/*"]  # exact, glob, or prefix with trailing *
    slow_threshold: 1s
```

## Permissions

The admin API listens on localhost only by default. Log files written by the `caddy` user are
readable by it or by `root`; add yourself to the log group, or `chmod` the directory. Without
access the module shows `Warn` with a hint.
