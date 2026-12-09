# nginx

Detected when a process named `nginx` runs or `/etc/nginx/nginx.conf` exists
(also `/usr/local/{nginx/conf,etc/nginx}/nginx.conf`). nginx is never executed: `access_log`,
`error_log` and `log_format` are read from the config, following `include`s.

If several `access_log` directives exist, the least nested one wins (usually the `http` level),
otherwise the first `server`. No directive means `/var/log/nginx/access.log` with `combined`.

| Widget | Type | Data |
|---|---|---|
| `nginx.requests` | table | latest requests, newest first |
| `nginx.traffic` | sparkline | requests per second |
| `nginx.status` | stat | 2xx/3xx/4xx/5xx and avg/max time over the last minute |
| `nginx.slowest` | table | slowest requests of the last 5 minutes (needs `$request_time`) |
| `nginx.errors` | logstream | the error log |

## Durations

The default `combined` format has no timing. stacktop still works and shows the hint
`add $request_time to log_format for durations`. Example:

```nginx
log_format timed '$remote_addr - $remote_user [$time_local] "$request" '
                 '$status $body_bytes_sent "$http_referer" "$http_user_agent" $request_time';
access_log /var/log/nginx/access.log timed;
```

`escape=json` formats are not supported yet.

## Config (`modules.nginx`)

```yaml
modules:
  nginx:
    access_log: auto          # or a path
    error_log: auto
    log_format: ""            # override the template if detection gets it wrong
    ignore_paths: ["/health", "/static/*"]   # exact, glob, or prefix with trailing *
    slow_threshold: 1s        # durations above this are highlighted
```

## Permissions

Logs are usually readable by group `adm`. Without access the module shows `Warn` with a hint.
