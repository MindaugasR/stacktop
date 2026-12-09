# apache

Detected when a process named `apache2` or `httpd` runs or a config exists
(`/etc/apache2/apache2.conf`, `/etc/httpd/conf/httpd.conf`, and the usual source-build paths).
Apache is never executed: `CustomLog`, `ErrorLog`, `LogFormat` and `Listen` are read from the
config, following `Include` / `IncludeOptional`. `${APACHE_LOG_DIR}` is resolved from the
environment (Debian default `/var/log/apache2`). Piped (`|rotatelogs`) and `syslog` logs cannot be
followed.

The module has two independent halves; either works without the other.

## mod_status widgets

Need `mod_status` with `SetHandler server-status` (Debian: `a2enmod status`, enabled by default
for `127.0.0.1`). stacktop reads `http://127.0.0.1/server-status?auto`, or the `Location` it finds
in the config, on the first `Listen` port.

| Widget | Type | Data |
|---|---|---|
| `apache.stats` | stat | version, MPM, uptime, workers, requests/s, traffic, totals, CPU, load |
| `apache.workers` | gauge | busy workers out of all worker slots |
| `apache.busy` | sparkline | busy workers over time |
| `apache.rate` | sparkline | requests per second |
| `apache.throughput` | sparkline | bytes sent per second |
| `apache.cpu` | sparkline | CPU used by Apache (`CPULoad`) |
| `apache.scoreboard` | table | workers per state: waiting, sending, reading, keepalive, ... |

## Access log widgets

| Widget | Type | Data |
|---|---|---|
| `apache.requests` | table | latest requests, newest first |
| `apache.traffic` | sparkline | requests per second (from the log) |
| `apache.bandwidth` | sparkline | bytes sent per second (from the log) |
| `apache.status` | stat | 2xx/3xx/4xx/5xx and avg/max time over the last minute |
| `apache.codes` | table | exact status codes of the last 5 minutes |
| `apache.slowest` | table | slowest requests of the last 5 minutes (needs `%D`) |
| `apache.top` | table | busiest paths of the last 5 minutes (ids like `/products/42` are grouped) |
| `apache.clients` | table | busiest client addresses of the last 5 minutes |
| `apache.access` | logstream | the access log, line by line |
| `apache.errors` | logstream | the error log (2.4 and 2.2 formats) |

## Durations

The stock `combined` format has no timing. stacktop still works and shows the hint
`add %D to LogFormat for request durations`. Example:

```apache
LogFormat "%h %l %u %t \"%r\" %>s %O \"%{Referer}i\" \"%{User-Agent}i\" %D" timed
CustomLog ${APACHE_LOG_DIR}/access.log timed
```

`%D` (microseconds), `%T` (seconds) and `%{ms}T` / `%{us}T` are understood.

## Config (`modules.apache`)

```yaml
modules:
  apache:
    status_url: http://127.0.0.1/server-status?auto   # include ?auto
    username: ""                                      # basic auth, if the page needs it
    password: ""
    password_file: ""                                 # or read the password from a file
    insecure_skip_verify: false                       # https with a self-signed certificate
    interval: 2s                                      # how often mod_status is read
    access_log: auto                                  # or a path
    error_log: auto
    log_format: ""                                    # override the LogFormat string
    ignore_paths: ["/health", "/static/*"]            # exact, glob, or prefix with trailing *
    slow_threshold: 1s                                # durations above this are highlighted
```

## Permissions

Logs are usually readable by group `adm` (Debian) or `root` (RHEL). Without access the module shows
`Warn` with a hint. A `403` from the status page means the `<Location>` does not allow
`127.0.0.1` (`Require local`).
