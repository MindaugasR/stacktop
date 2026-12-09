# laravel

Detected from the directory you start stacktop in, or from `artisan` + `bootstrap/app.php` in the
usual places (`/var/www/*`, `/var/www/*/current`, `/srv/*`, `/opt/*`, `/home/*/*`). Several projects
are fine: pick one with `[` `]` on the `laravel.app` widget (zoom). stacktop watches the app **from
the outside**: it reads files, tails the log and asks Redis for queue sizes. It never runs `php` or
`artisan` and never writes anything.

| Widget | Type | Data |
|---|---|---|
| `laravel.app` | stat | name, env, **debug** (red when on in production), url, framework version and packages (horizon, pulse, ...), maintenance mode, database (no credentials), queue/cache/session/log drivers, cached config/routes/events, running workers |
| `laravel.log` | logstream | `storage/logs`: one line per entry, stack traces folded to `(+N trace lines)`, the exception class and `file:line` in front |
| `laravel.exceptions` | table | errors and warnings of the last hour grouped by message (quoted values, ids, numbers, uuids are folded), most frequent first |
| `laravel.levels` | stat | entries per level over the last hour |
| `laravel.errors` | sparkline | entries of level error or worse in the last minute |
| `laravel.queues` | table | Redis queues: ready, delayed, reserved |
| `laravel.queue` | sparkline | ready jobs in all queues over time |
| `laravel.workers` | table | running `queue:work`, `queue:listen`, `horizon`, `schedule:work`, `octane:start`, `reverb:start`, `pulse:*` of this project |

The log is read from the newest `storage/logs/*.log` (so `daily` channels roll over at midnight).
The last megabyte is read at start so the exception and level widgets are not empty.

## Queues

`QUEUE_CONNECTION=redis` is read from `.env`: host, port, password, db and the key prefix
(`REDIS_PREFIX`, else Laravel's `<app-name>_database_`) come from there too. A queue with ready jobs
and no worker on this machine is highlighted (workers may run elsewhere; then ignore it). The
`database` driver is not read yet.

## Workers

Found by scanning `/proc` for `php artisan <long-running command>` whose working directory or
command line is inside the project. Processes of other users may hide their working directory;
they are matched by command line only. Workers inside Docker are not visible.

## Config (`modules.laravel`)

```yaml
modules:
  laravel:
    path: /var/www/shop             # or paths: [...]; default: found automatically
    env_file: .env
    log_file: auto                  # or a path
    timezone: auto                  # of the log timestamps; auto = APP_TIMEZONE, else UTC (Laravel's default)
    window: 1h                      # exceptions/levels window
    exceptions_limit: 15
    exceptions_level: warning       # lowest level in the exceptions table
    interval: 3s
    queue_connection: auto          # override QUEUE_CONNECTION
    queues: []                      # only these queues
    queue_limit: 30
    redis_addr: ""                  # override REDIS_HOST:REDIS_PORT (e.g. when .env names a Docker service)
    redis_password: ""
    redis_prefix: ""
    redis_db: 0
```

## Privacy

`.env` is read for the settings above. Passwords and `APP_KEY` are never shown, never put in a
widget and never logged.
