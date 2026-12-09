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

Zoom control: `[` `]` select the pool.

## Configuration

```yaml
modules:
  phpfpm:
    listen: /run/php/php8.1-fpm.sock   # or host:port
    status_path: /status
    slowlog: /var/log/php8.1-fpm.slow.log
    max_children: 20
    pool: www
    interval: 2s
```

## Permissions

The socket is usually owned by `www-data`; add your user to that group or set
`listen.acl_users`. Reading the slow log needs read access to the file.
Severity: warn on high saturation, listen queue, max_children reached, new slow requests.
