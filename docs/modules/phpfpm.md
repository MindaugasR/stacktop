# phpfpm

Pool health for PHP-FPM via the FastCGI status page, plus the pool's slow log.

## Detection

A running `php-fpm*` process and pool configs under `/etc/php/*/fpm/pool.d/*.conf`
(or `/etc/php-fpm.d/*.conf`). Each pool's `listen`, `pm.status_path`,
`slowlog` and `pm.max_children` are read from the config. Without
`pm.status_path` the module is found but shows a hint to enable it.

## Widgets

| ID | Type | Description | Presets |
|----|------|-------------|---------|
| `phpfpm.pool` | stat | Pool state, requests/s, workers, listen queue, slow count | prod, dev |
| `phpfpm.workers` | table | Requests: every worker with its current or last request | prod, dev, zoom |
| `phpfpm.slow` | logstream | Slow log records (script + top frames) | prod, dev |
| `phpfpm.top` | table | Top requests of the last 5 min from the access log: count, avg/max time, 5xx; ids folded to `{id}`; sorted by total time | zoom |
| `phpfpm.pools` | table | All pools at once: workers, queue, req/s, slow, RSS | - |
| `phpfpm.active`, `phpfpm.rate`, `phpfpm.queue` | sparkline | Busy workers, requests/s, listen queue over time | active, rate in prod, dev |
| `phpfpm.memory`, `phpfpm.cpu` | sparkline | RSS and CPU used by the pool's workers over time (100% = one core) | - |
| `phpfpm.access` | logstream | Pool `access.log`, coloured by HTTP status; own status polls hidden | zoom |
| `phpfpm.errors` | logstream | php-fpm and PHP errors (`error_log`) | prod, dev, zoom |

Memory is the real RSS of each worker from `/proc` (the status page only knows the last request). Shared pages such as opcache are counted once per worker, so the total overstates.

To get timings in `top`, add ` %{mili}d ms` to `access.format`.

Zoom control: `[` `]` select the pool.

## Configuration

```yaml
modules:
  phpfpm:
    listen: /run/php/php8.1-fpm.sock   # or host:port
    status_path: /status
    slowlog: /var/log/php8.1-fpm.slow.log
    access_log: /var/log/php8.1-fpm.access.log
    error_log: /var/log/php8.1-fpm.log
    max_children: 20
    pool: www
    interval: 2s
```

## Permissions

The socket is usually owned by `www-data`; add your user to that group or set
`listen.acl_users`. Reading the slow log needs read access to the file.
Severity: warn on high saturation, listen queue, max_children reached, new slow requests.

## Logs

- **access log** needs `access.log = /var/log/php-fpm-$pool.access.log` in the pool
  file (absolute path). Add `%{mili}d` to `access.format` to see request time.
- **error log**: the pool's `php_admin_value[error_log]`, otherwise `error_log`
  from `php-fpm.conf`. If php-fpm logs to syslog there is no file to follow;
  set `error_log` under `modules.phpfpm` instead.
