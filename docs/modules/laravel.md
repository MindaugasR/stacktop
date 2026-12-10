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
| `laravel.failed` | table | the newest rows of `failed_jobs`: job, queue, first line of the exception (the count also shows in `laravel.app`) |
| `laravel.schedule` | table | the scheduled tasks read from `app/Console/Kernel.php` and `routes/console.php` (command, when, flags); **with Telescope** also when each ran last |
| `laravel.migrations` | table | pending migrations first, then those that ran (newest first) with their batch and the date from the file name. Laravel does not record *when* a migration ran, only its batch. The pending count also shows in `laravel.app` |
| `laravel.sessions` | stat | active sessions, logged-in users, guests (`SESSION_DRIVER=database`); with `file` sessions the files of `storage/framework/sessions` are counted (no logged-in split) |
| `laravel.batches` | table | the newest job batches: progress, failures, state (`job_batches` table) |
| `laravel.requests` | table | **Telescope:** newest requests with method, URI, status and duration |
| `laravel.queries` | table | **Telescope:** newest queries folded by statement, most total time first |
| `laravel.jobs` | table | **Telescope:** newest jobs with status (failed in red) |
| `laravel.mail` | table | **Telescope:** newest mails sent |

The log is read from the newest `storage/logs/*.log` (so `daily` channels roll over at midnight).
The last megabyte is read at start so the exception and level widgets are not empty.

## Queues

`QUEUE_CONNECTION=redis` is read from `.env`: host, port, password, db and the key prefix
(`REDIS_PREFIX`, else Laravel's `<app-name>_database_`) come from there too. A queue with ready jobs
and no worker on this machine is highlighted (workers may run elsewhere; then ignore it).

`QUEUE_CONNECTION=database` is read from the `jobs` table (ready, delayed, reserved per queue).

## Schedule

Without any package: the scheduler is read from the PHP source (`$schedule->command('x')->dailyAt('03:00')`,
`Schedule::job(...)`, `->call(...)`, `->cron(...)`, `withoutOverlapping`, `onOneServer`, ...). It is a
best-effort reading, not a PHP parser: tasks created in loops or from config are missed. `laravel.app`
also says what runs the scheduler: a `schedule:work` process or a `schedule:run` cron entry
(`/etc/crontab`, `/etc/cron.d`, crontabs you can read); cron of other users or of a container is not
visible. When a database widget is on the page and Telescope is installed, the table also shows when
each task last ran.

## Database (failed jobs, database queue, Telescope)

These widgets read the application's own MySQL/MariaDB database with the login from `.env`
(`DB_HOST`, `DB_PORT`, `DB_SOCKET`, `DB_DATABASE`, `DB_USERNAME`, `DB_PASSWORD`). Only `SELECT` is
sent, every `db_interval` (5 s). If the app uses another database (PostgreSQL, SQLite) these widgets
say so; the rest of the module is not affected. The Telescope widgets need Laravel Telescope with
the database driver (the `telescope_entries` table); without it they say "not installed".
A table the app does not have (no `failed_jobs`, `job_batches` or `sessions`) is explained in its widget, it is not an error.
Prefer a read-only database user: give the module its own with `db_username` / `db_password`.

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
    db_interval: 5s                 # how often the database widgets refresh
    db_username: ""                 # override .env (also db_password, db_host, db_port, db_socket, db_database)
    jobs_table: jobs
    failed_table: failed_jobs
    failed_limit: 15
    telescope_table: telescope_entries
    telescope_limit: 15
    migrations_table: migrations
    migrations_limit: 25
    session_table: sessions
    session_active: 5m
    batches_table: job_batches
    batches_limit: 10
```

## Privacy

`.env` is read for the settings above. Passwords and `APP_KEY` are never shown, never put in a
widget and never logged.
