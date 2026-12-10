# litespeed

LiteSpeed Web Server (Enterprise) and OpenLiteSpeed, read from their logs. Detected when
a `litespeed`, `openlitespeed` or `lshttpd` process runs or `/usr/local/lsws` has a
config. LiteSpeed writes Apache-style access logs, so the same `LogFormat` language
applies; stacktop reads the **combined** format by default.

There is no status page to ask: everything comes from the access log (requests,
status classes, timing, busiest paths and clients) and the error log. It also reports
its part of the [traffic map](flow.md): requests in, how they ended, static files.

| Widget | Type | Data |
|---|---|---|
| `litespeed.requests` | table | the latest requests |
| `litespeed.traffic` | sparkline | requests per second |
| `litespeed.bandwidth` | sparkline | bytes sent per second |
| `litespeed.status` | stat | status classes and timing over the last minute |
| `litespeed.codes` | table | exact status codes of the last 5 minutes |
| `litespeed.slowest` | table | slowest requests of the last 5 minutes (needs `%D` in the log format) |
| `litespeed.top` | table | busiest paths of the last 5 minutes |
| `litespeed.clients` | table | busiest client addresses of the last 5 minutes |
| `litespeed.flow` | flow | this server's part of the traffic map |
| `litespeed.access` | log | the access log, line by line |
| `litespeed.errors` | log | the error log |

## Config (`modules.litespeed`)

```yaml
modules:
  litespeed:
    access_log: /usr/local/lsws/logs/access.log
    error_log: /usr/local/lsws/logs/error.log
    log_format: '%h %l %u %t "%r" %>s %b "%{Referer}i" "%{User-Agent}i" %D'   # add %D for durations
    ignore_paths: ["/health"]
```

Per-virtual-host logs live in each vhost's own directory (for example
`/usr/local/lsws/<vhost>/logs/access.log`); point `access_log` at the one you want.
In the LiteSpeed admin set the log format to include `%D` (microseconds) to get request
times.
