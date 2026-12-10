# Configuration reference

stacktop works without a config file. Write one when you want your own layout, a
different theme, or to tell a module where something lives (a database in a
container, a log in a custom place). Start from an example in
[`examples/`](../examples) when there is one for your setup.

A config file is YAML. A typo in a key is an error with the file name, never silently ignored.

## Where it is read from

Later wins:

1. built-in defaults
2. the preset (`--preset`, or `preset:` below)
3. `/etc/stacktop/config.yaml`
4. `~/.config/stacktop/config.yaml` (honors `XDG_CONFIG_HOME`)
5. the file given with `--config path`
6. command-line flags

How layers combine:

| Key | Merge |
|---|---|
| `preset`, `theme`, `ui.*`, `tv.*` | the last layer that sets it wins |
| `pages` | replaced as a whole by the last layer that defines it |
| `zoom` | merged key by key; the same key in a later layer replaces that entry |
| `modules.<name>` | merged key by key |

Run `stacktop doctor` to see which files were found and loaded.

## Every top-level key

```yaml
preset: prod        # default | prod | dev   (default: default)
theme: dark         # dark | light | tv      (default: dark)

ui:
  max_fps: 4        # redraw rate limit, 1..30 (default: 4)
  mouse: true       # wheel scrolling of logs (default: true); false leaves the mouse to the terminal

tv:
  enabled: false    # same as --tv: wall-screen mode, see below
  rotate: 20s       # time per page in TV mode, 2s or more (default 20s)

pages: []           # your dashboard, see below; empty = the preset's
zoom: {}            # screens behind enter, see zoom-views.md
modules: {}         # per-module settings, see below
```

| Key | Meaning |
|---|---|
| `preset` | starting layout, see [Presets](#presets). Same as `--preset` |
| `theme` | colours. `:theme dark\|light\|tv\|plain` switches it while running |
| `ui.max_fps` | how often the screen may redraw. Higher costs CPU, lower makes it feel sluggish |
| `ui.mouse` | the mouse wheel scrolls log panels. While it is on, selecting text in the terminal needs `shift` held down; set `false` to get plain terminal selection back |
| `pages` | the screens of your dashboard |
| `zoom` | what `enter` opens on a widget or module, see [zoom views](zoom-views.md) |
| `modules` | settings for each module |

## Pages

A page is a named screen made of rows; a row is a list of widgets that share its width.

```yaml
pages:
  - name: overview            # shown in the header; switch with 1-9
    rows:
      - widgets: [system.cpu, system.memory, system.disk]
      - widgets: [nginx.requests:2, nginx.status]   # :2 = twice as wide as the others
      - widgets: [logs.stream]
  - name: database
    rows:
      - widgets: [mysql.stats, mysql.queries]
      - widgets: [mysql.slow, mysql.errors]
```

- A widget is `module.widget`, optionally `:N` for relative width (default 1). All widgets are listed in [widgets.md](widgets.md).
- Your `pages` replace the preset's. Widgets of modules that were **not detected** are skipped in presets but **kept in your pages**: you asked for them, so e.g. a MySQL in a container still shows (configure it under `modules.mysql`).
- An unknown widget id or an empty row is reported under *Layout warnings* in `?` help and in `stacktop doctor`.

## Presets

`--preset default|prod|dev|laravel` or `preset:` picks the starting layout. Widgets of modules not
detected on the server are left out, so one preset fits every server.

| Preset | For | Shows |
|---|---|---|
| `default` | a quick look | health, nginx, logs |
| `prod` | a server people depend on | health, saturation, slow queries/requests and errors; no per-request tables, slower polling (cheap) |
| `laravel` | one Laravel app (server or pod) | app, exceptions, log, queues, failed jobs, schedule, database widgets and Telescope, web and system pages |
| `dev` | your own machine | every request and every finished query, access logs, workers, top URLs; faster polling |

`prod` and `dev` come with `zoom:` screens: `enter` on `running queries` opens a database screen
with locks, errors, slow queries and top statements. Anything you write in your config replaces the
preset's `pages` (and any `zoom` entry with the same key).

`:preset <name>` switches while running (the preset's layout alone; your files' `pages` are not reapplied).

## Modules

Every module has its own section under `modules:`. All keys are optional: modules detect what they
can. Only set what detection gets wrong or cannot know (credentials, a database in a container).

```yaml
modules:
  nginx:
    access_log: /var/log/nginx/access.log
    slow_threshold: 500ms
  mysql:
    host: 127.0.0.1:3306
    user: stacktop
    password: "…"
  system:
    intervals: { cpu: 1s, memory: 2s }
```

| Module | Keys | Details |
|---|---|---|
| `system` | `disk_path`, `intervals.{cpu,memory,disk,network,processes}` | [system](modules/system.md) |
| `nginx` | `access_log`, `error_log`, `log_format`, `ignore_paths`, `slow_threshold` | [nginx](modules/nginx.md) |
| `litespeed` | `access_log`, `error_log`, `log_format`, `ignore_paths`, `slow_threshold` | [litespeed](modules/litespeed.md) |
| `apache` | `status_url`, `username`, `password`, `access_log`, `error_log`, `log_format`, `ignore_paths`, `slow_threshold`, `interval` | [apache](modules/apache.md) |
| `caddy` | `admin`, `interval`, `access_log`, `error_log`, `ignore_paths`, `slow_threshold` | [caddy](modules/caddy.md) |
| `laravel` | `path`, `paths`, `env_file`, `log_file`, `timezone`, `window`, `exceptions_limit`, `exceptions_level`, `interval`, `queue_connection`, `queues`, `queue_limit`, `redis_addr`, `redis_password`, `redis_prefix`, `redis_db`, `db_interval`, `db_username`, `db_password`, `db_host`, `db_port`, `db_socket`, `db_database`, `jobs_table`, `failed_table`, `failed_limit`, `telescope_table`, `telescope_limit`, `migrations_table`, `migrations_limit`, `session_table`, `session_active`, `batches_table`, `batches_limit` | [laravel](modules/laravel.md) |
| `phpfpm` | `listen`, `status_path`, `slowlog`, `access_log`, `error_log`, `max_children`, `pool`, `interval` | [phpfpm](modules/phpfpm.md) |
| `mysql` | `dsn`, `cnf`, `user`, `password`, `socket`, `host`, `redact_literals`, `interval`, `history_interval`, `history_min` | [mysql](modules/mysql.md) |
| `postgres` | `dsn`, `host`, `port`, `user`, `password`, `password_file`, `dbname`, `sslmode`, `redact_literals`, `show_idle`, `statements`, `interval` | [postgres](modules/postgres.md) |
| `mongodb` | `uri`, `host`, `port`, `user`, `password`, `password_file`, `auth_source`, `tls`, `direct`, `dbname`, `redact_literals`, `interval` | [mongodb](modules/mongodb.md) |
| `redis` | `addr`, `username`, `password`, `password_file`, `tls`, `interval`, `redact_values`, `slowlog_entries`, `clients_limit`, `commands_limit`, `pubsub_patterns`, `pubsub_redact`, `streams` | [redis](modules/redis.md) |
| `rabbitmq` | `url`, `username`, `password`, `password_file`, `vhost`, `queue_limit`, `hide_queues`, `interval`, `log_file` | [rabbitmq](modules/rabbitmq.md) |
| `kafka` | `brokers`, `tls`, `insecure_skip_verify`, `sasl_mechanism`, `sasl_username`, `sasl_password`, `sasl_password_file`, `interval`, `topics`, `show_internal`, `limit`, `group_limit` | [kafka](modules/kafka.md) |
| `supervisor` | `url`, `username`, `password`, `password_file`, `interval`, `supervisord_log`, `log_programs` | [supervisor](modules/supervisor.md) |
| `docker` | `socket`, `interval`, `show_stopped` | [docker](modules/docker.md) |
| `systemd` | `watch`, `interval`, `show_all` | [systemd](modules/systemd.md) |
| `logs` | `sources` | [logs](modules/logs.md) |

Durations are written `500ms`, `2s`, `1m`. Each module states its minimum; a smaller value is refused.
`:interval <module> <duration>` changes a module's `interval` for the current session only.

Passwords: prefer `cnf:` (a `~/.my.cnf` kept `chmod 600`) or the module's own file over writing a
password into a config that other people can read. `stacktop doctor` never prints credentials.

## Filtering a panel

`/` opens an input line at the bottom for the focused panel (inside a zoom, for the focused panel
of that zoom). It filters as you type:

- plain text: case-insensitive substring;
- `re:` prefix: a regular expression, e.g. `re:5\d\d|timeout` (an invalid one shows everything and says so).

Tables are searched row by row (all cells together), logs by source and text, key/value panels by
key and value. `enter` keeps the filter (the panel title shows `/text`), `esc` removes it; typing
`/` again edits it. The filter is remembered per widget, also when you switch pages or open a zoom.
Logs are searched through everything stacktop still keeps (the last 500 lines), not just what fits
on screen.

## TV mode

For a screen nobody touches: `stacktop --tv` (or `tv.enabled: true`).

- pages rotate by themselves every `tv.rotate` (default 20 s); a key press, `p` (pause), a zoom or the command line holds the current page, and the clock restarts after the last key
- no footer, no focus mark and no `»` markers: only the dashboard and the header with the host, the module dots and the clock
- the `tv` theme (higher contrast) unless your config chooses a theme
- keys and `:` commands still work, so you can still take over

```yaml
tv:
  enabled: true
  rotate: 30s
pages:
  - name: status
    rows:
      - widgets: [system.cpu, system.memory]
      - widgets: [nginx.status, nginx.traffic:2]
  - name: errors
    rows:
      - widgets: [nginx.errors, phpfpm.errors, mysql.errors]
```

## Keys and commands

| Key | Action |
|---|---|
| `tab` / `shift+tab` | next / previous panel (inside a zoom: its panels) |
| `enter` / `esc` | open the focused panel / back one level; `»` in a title = more behind it |
| `1`-`9` | switch page |
| `/` | filter the focused panel |
| `p` | pause / resume updates |
| `:` | command line |
| `?` | help |
| `q`, `ctrl+c` | quit |

Commands (`:help` lists them):

| Command | Does |
|---|---|
| `:<module>` | opens all widgets of a module (`:mysql`, `:docker`, …), or your `zoom:` screens for it |
| `:logs [text\|re:regex]` | the merged logs on a screen of their own, narrowed to a source or text, e.g. `:logs nginx` |
| `:modules` | lists modules and their state |
| `:preset <name>` | switches layout |
| `:theme dark\|light\|tv\|plain` | switches colours |
| `:interval <module\|cpu\|memory\|disk\|network\|processes> <duration>` | collects more or less often until you quit |
| `:q` | quit |

## Command line

```
stacktop [command] [--option value]

  (none)    start the dashboard
  doctor    print what was detected, which config loaded and which files are readable
  version   print the version
  help      this text

  --config <file>    config file (highest-precedence file)
  --preset <name>    layout preset
  --tv               wall-screen mode: pages rotate, no footer, high contrast
```
