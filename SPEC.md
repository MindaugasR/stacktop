# stacktop — Specification (draft v0.1)

A single command that turns any Linux server into a live, beautiful terminal dashboard: resources, logs, HTTP requests and database queries in one view. It auto-detects what runs on the server, shows sensible defaults, and lets you reshape everything k9s-style. Open source, free, and close to zero overhead.

---

## 1. Goals and non-goals

### Goals
- **Zero config to first value.** `stacktop` → detects services → shows a useful dashboard in under a second.
- **Auto-detection.** Recognize the common building blocks of a server (nginx, MySQL/MariaDB, PHP-FPM, Docker, systemd, app logs) without the user pointing at anything.
- **Configurable.** Users can add, remove, move, enable and disable panels in the TUI or in YAML. Ship presets (`default`, `prod`, `dev`, `tv`).
- **Minimal footprint.** The tool must never be the thing that slows the server down (see §3).
- **Easy to contribute to.** A new integration is one self-contained Go package with a small, stable interface.
- **TV-friendly.** A non-interactive, high-contrast mode that can run on a wall screen or a screen share.

### Non-goals
- Not a monitoring platform: no long-term storage, no alerting, no multi-server aggregation (maybe later, see §14).
- Not a daemon or agent. It runs only while it is open.
- Not a replacement for Grafana, Netdata or APMs. It is the "open a terminal and see what is happening right now" tool.
- No Windows support. macOS is best-effort (system module only) after v1.

---

## 2. Tech stack

| Concern | Choice |
|---|---|
| Language | Go (latest stable), `CGO_ENABLED=0`, single static binary |
| TUI framework | Bubble Tea + Lip Gloss (charmbracelet) |
| System metrics | Direct `/proc` and `/sys` reads (own thin readers; `gopsutil` only where it saves real effort) |
| File watching | `fsnotify` (inotify) |
| Config | YAML (`gopkg.in/yaml.v3`), presets embedded via `go:embed` |
| MySQL | `go-sql-driver/mysql` |
| Docker | Docker Engine HTTP API over the unix socket (no SDK, to keep the binary small) |
| systemd | D-Bus (`godbus/dbus`) |
| PHP-FPM | Direct FastCGI request to the status path over the FPM socket |
| Release | GoReleaser: linux amd64/arm64 binaries, `.deb`/`.rpm` (nfpm), install script, Homebrew tap |

---

## 3. Resource budget and performance rules

### Budget (enforced by benchmarks in CI)
- **RAM:** < 25 MB RSS with the `default` preset on a typical server.
- **CPU:** < 1% of one core on average at default intervals; no spikes > 5% caused by collection.
- **Disk I/O:** no writes at all, except config saved by the user.
- **Startup:** < 300 ms to first frame.

### Rules (core and every module)
1. **No shell-outs** for data collection. Read `/proc`, `/sys`, sockets and files directly. `fork` + `exec` every second is the most common way monitoring tools waste CPU. (The `exec` module is the explicit, user-chosen exception.)
2. **Tail, don't re-read.** Logs are followed via inotify from the last offset. Handle rotation (inode change, truncation).
3. **Only visible widgets collect.** If no widget of a module is on the current page, the module is stopped.
4. **Per-metric intervals.** CPU 1 s, network 1 s, memory 2 s, disk usage 10 s, processes 3 s, Docker 5 s, systemd 15 s. All overridable.
5. **Render throttling.** Data updates are coalesced; the UI redraws at most 4 fps by default (`ui.max_fps`), and only when something changed.
6. **Bounded memory.** Every buffer is a fixed-size ring (e.g. last 500 log lines, last 600 points per sparkline: ten minutes at one point a second, enough for a wide terminal to draw one column per point).
7. **Back-pressure, never block.** A slow module drops updates instead of stalling the UI.

---

## 4. Architecture

```
                     ┌──────────────────────────────────────────────┐
                     │                    core                      │
 config + presets ──▶│  Registry ─▶ Detector runner ─▶ Layout engine │
                     │      │                              │        │
                     │      ▼                              ▼        │
                     │  Scheduler (start/stop, intervals)  Renderer  │──▶ terminal
                     │      │                              ▲        │
                     │      ▼                              │        │
                     │   Modules ──Emit()──▶ Data bus ─────┘        │
                     │      │                                       │
                     │      ▼                                       │
                     │  Shared services: tailer, procfs, masker,    │
                     │  clock, logger                               │
                     └──────────────────────────────────────────────┘
```

**Key principle: modules provide data, the core draws.** A module never renders anything itself. It declares which widgets it offers and of which standard type, then emits data. The core owns rendering, layout, colors, TV mode, responsiveness and (later) the web view. This keeps every module visually consistent and makes new display modes free for all modules.

### Core components
- **Registry.** All compiled-in modules register themselves via `init()`.
- **Detector runner.** Runs every module's `Detect()` in parallel at startup with a short timeout (default 500 ms total).
- **Layout engine.** Builds the active layout: user config if present, otherwise the preset filled with detected widgets.
- **Scheduler.** Starts and stops modules depending on which widgets are visible; drives collection intervals.
- **Data bus.** Receives `Emit()` calls, stores the latest state per widget, notifies the renderer.
- **Renderer.** Bubble Tea program with the standard widget renderers (§6).
- **Shared services.** Reused by modules so the same work is never done twice (§5.4).

---

## 5. Module API

Lives in a public package (`pkg/module`) so third parties can build custom binaries later.

### 5.1 Interface

```go
package module

type Module interface {
    // Unique, lowercase id: "nginx", "mysql", "system".
    Name() string

    // Cheap check whether this module applies to this server.
    // Must not require root, must finish fast, must not modify anything.
    Detect(ctx context.Context, env DetectEnv) Detection

    // Widgets this module can provide. Static description, no I/O.
    Widgets() []WidgetSpec

    // Begin collecting for the given widgets. Called by the scheduler
    // when at least one of the module's widgets becomes visible.
    Start(ctx context.Context, rt Runtime) error

    // Stop collecting and release resources. Context cancellation of
    // Start's ctx must also be honored.
    Stop() error
}

type Detection struct {
    Found      bool
    Confidence float32           // 0..1, for ambiguous cases
    Version    string            // if cheaply known
    Details    map[string]string // e.g. "access_log": "/var/log/nginx/access.log"
    Hint       string            // shown when partially usable, e.g. "add $request_time to log_format for durations"
}

type WidgetSpec struct {
    ID          string     // "nginx.requests"
    Title       string     // "requests"
    Type        WidgetType // Table, LogStream, Sparkline, Gauge, Stat
    Description string
    DefaultIn   []string   // presets that include it by default: "default", "dev"
    Detail      []string   // companion widgets shown under this one when it is zoomed (§5.5)
    Controls    []ControlSpec // selectors, toggles and actions of the zoomed widget (§5.5)
}

type Runtime struct {
    Config   Config        // module's own YAML section, merged with Detection.Details
    Widgets  []string      // which of this module's widgets are visible right now
    Emit     Emitter
    Services Services
    Log      Logger        // internal debug log, never the screen
}

type Emitter interface {
    Emit(widgetID string, data WidgetData)
    Status(s ModuleStatus) // OK, Warn, Down + short message; shown in the header
    Control(widgetID, controlID string, st ControlState) // publish a control's options / value (§5.5)
    Clear(widgetID string)                                // drop a widget's data when a control makes it stale
}

// Optional: implemented by modules that declare Controls.
type Controllable interface {
    Control(ev ControlEvent) // called one event at a time from the module's own goroutine; must return promptly
}
```

### 5.2 Lifecycle
1. Startup: core runs `Detect()` on all registered modules.
2. Layout engine places widgets from modules where `Found == true` (or from user config).
3. Scheduler calls `Start()` for modules whose widgets are on the visible page.
4. Page switch / widget removed: `Stop()` for modules with no visible widgets left.
5. Widget added: `Stop()` + `Start()` with the new widget set (modules may opt in to a cheaper `Reconfigure` later).
6. Exit: `Stop()` on all running modules, max 1 s.

### 5.3 Widget data types

```go
type GaugeData     struct { Label string; Value, Max float64; Unit string }
type SparklineData struct { Label string; Point float64; Unit string }   // core keeps the ring buffer
type StatData      struct { Items []KV }                                  // key/value lines
type TableData     struct { Columns []Column; Rows [][]Cell }             // replace whole table
type LogLine       struct { Time time.Time; Level Level; Source, Text string }  // append
```

Each `Cell` and `LogLine` carries an optional `Severity` (`None`, `OK`, `Warn`, `Error`) which the renderer maps to colors. Modules never pick colors.

### 5.4 Shared services

```go
type Services interface {
    Tail(path string, opts TailOptions) (<-chan Line, error) // shared: one inotify watch per file
    Proc() ProcFS                                            // cached /proc readers
    Mask(s string) string                                    // redacts secrets (see §11)
    Clock() Clock                                            // mockable in tests
}
```

If both `nginx` and `logs` follow `/var/log/nginx/access.log`, the file is tailed once and fanned out.

### 5.5 Zoom views and controls

Modules stay declarative: they say *what* can be shown and controlled, the core draws it and handles the keys, so every module looks and behaves alike and themes / `NO_COLOR` apply everywhere.

- **Detail widgets.** `Enter` on a widget zooms it. Widgets listed in `WidgetSpec.Detail` are drawn below it (side by side from 100 columns). They have no `DefaultIn`; the scheduler treats them as visible, and so the module collects them, only while the parent is zoomed. Inside a zoom `tab` / `shift+tab` walk the panels of that zoom (the widget, then its details), and `enter` on a detail panel opens that panel on a screen of its own, so zooms nest like user views do. The header always shows the path (`stacktop › mysql.stats › mysql.slow`), `esc` steps back one level. A panel title ends in ` »` when `enter` shows more than the widget itself (details or a user view).
- **Controls.** `WidgetSpec.Controls` declares controls of the zoomed widget, drawn in a bar under it:

  | Kind | Keys | State | Examples |
  |---|---|---|---|
  | `Select` | two: previous, next (`[ ]`) | `Options` + `Value`, published by the module because the options depend on the server | network interface, database, virtual host |
  | `Toggle` | one | `On` | errors only, hide idle |
  | `Action` | one | none | a one-shot command (see §11 for writes) |

  Keys the core uses (`q p ? / : e ctrl+c`, `1`–`9`, `tab`, `enter`, `esc`) are rejected when the registry is built, as are duplicates, unknown detail ids and wrong key counts.
- **Back channel.** A key press becomes a `ControlEvent` delivered to the module's `Control` method, serialized per module and dropped (never blocking the UI) if the module is not running or too slow. The module applies the change and re-publishes the state with `Emitter.Control`; the bar shows what the module published. If old data no longer applies (the interface changed), the module calls `Emitter.Clear` and re-emits what it keeps itself.
- **Zoom views written by the user.** `enter` normally zooms the widget and its `Detail` panels. A `zoom:` block (§7) replaces that with a screen of the user's own: rows of any widgets, optionally several pages (`1`–`9`). Its key is a widget id or a module name (the widget's own entry wins). The header shows where you are (`stacktop › mysql.queries › slow`), `esc` goes back one level, and views nest without limit: `enter` inside a view opens that widget's view if it has one. Inside the view opened for key K, `enter` on a widget that resolves to K again expands the widget instead (no endless self-nesting). Only the widgets of the screen in view are collected.
- **Not covered yet.** Free text input (`/` filter, §6.3) and per-module settings screens. A custom widget type for things the five standard types cannot express may be added later; it would still be drawn by the core.

---

## 6. UI

### 6.1 Default layout (preset `default` / `dev`)

```
┌ stacktop · web-dev-01 · up 14d · load 0.42 ──────── ● nginx ● mysql ● php-fpm ● docker  14:18 ┐
│ cpu          │ memory        │ disk          │ network                                       │
├──────────────────────────────────────────────┬────────────────────────────────────────────┤
│ requests (nginx)                             │ traffic: req/s, 2xx/4xx/5xx, slowest       │
├──────────────────────────────────────────────┼────────────────────────────────────────────┤
│ sql (mysql): active + slow                   │ logs: app + php-fpm + nginx error          │
└──────────────────────────────────────────────┴────────────────────────────────────────────┘
 tab focus  enter zoom  / filter  : command  p pause  1-3 pages  e edit layout  ? help
```

Rows by attention level: health at a glance (top), what is happening now (middle), details when something is wrong (bottom).

### 6.2 Colors
Semantic only: green = OK, yellow = warning, red = error, accent = titles, muted = metadata. Respect `NO_COLOR`. Two built-in themes: `dark`, `light`; `tv` uses high contrast.

### 6.3 Keybindings

| Key | Action |
|---|---|
| `tab` / `shift+tab` | Focus next / previous panel |
| `enter` / `esc` | Zoom focused panel to full screen / back |
| `/` | Filter focused panel (substring; `re:` prefix for regex) |
| `:` | Command mode (below) |
| `p` | Pause / resume all updates |
| `1`–`9` | Switch page |
| `e` | Edit layout mode: arrows move, `a` add, `d` remove, `+`/`-` resize, `s` save |
| `?` | Help |
| `q` / `ctrl+c` | Quit |

### 6.4 Commands
`:mysql` (module full view), `:logs nginx` (switch log source), `:preset prod`, `:theme light`, `:interval cpu 2s`, `:save`, `:modules` (list detected modules and their status/hints).

Implemented in v0.2: `:<module>` (the layout's `zoom:` screens for that module if any, else all its widgets, six to a screen), `:modules`, `:preset <name>` (the preset's layout alone; the config files' own `pages` are not reapplied), `:theme dark|light|tv|plain`, `:interval <module|cpu|memory|disk|network|processes> <duration>` (this session only; the module restarts with the new value), `:help`, `:q`. Results show in the footer for a few seconds; lists open over the page and `esc` closes them. `:logs [text|re:regex]` opens the merged log screen narrowed to a source or text. `:save` comes with v0.3 (layout editing).

### 6.5 Responsiveness
- Below 100 columns: panels stack vertically, low-priority widgets (network, traffic) collapse to one-line summaries.
- Below 60 columns: single column, header shortened.

### 6.6 TV mode (`stacktop --tv` or `tv.enabled: true`)
No footer, no focus highlight, higher contrast, larger spacing, pages auto-rotate (`tv.rotate: 20s`). Keyboard still works but nothing requires it.

---

## 7. Configuration

Precedence (later wins): built-in defaults → `/etc/stacktop/config.yaml` → `~/.config/stacktop/config.yaml` → `--config path` → CLI flags.

```yaml
preset: dev            # default | prod | dev | tv
theme: dark

ui:
  max_fps: 4

tv:
  rotate: 20s

pages:
  - name: overview
    rows:
      - widgets: [system.cpu, system.memory, system.disk, system.network]
      - widgets: [nginx.requests:2, nginx.traffic:1]   # ":N" = relative width
      - widgets: [mysql.queries, logs.stream]
  - name: containers
    rows:
      - widgets: [docker.containers]

zoom:                     # what `enter` opens; key = widget id or module name
  mysql.queries:
    pages:
      - name: now
        rows:
          - widgets: [mysql.queries]
          - widgets: [mysql.history, mysql.locks]
      - name: slow
        rows:
          - widgets: [mysql.slow, mysql.errors]
  docker:                 # all docker widgets without an entry of their own
    rows:                 # a single screen: rows instead of pages
      - widgets: [docker.containers, docker.logs]

modules:
  nginx:
    access_log: auto          # auto = from nginx.conf
    ignore_paths: ["/health", "/favicon.ico"]
  mysql:
    dsn: auto                 # auto = ~/.my.cnf, then socket with current user
    slow_threshold: 1s
    statement_history: false  # performance_schema history; dev only
  logs:
    sources:
      - /var/www/app/storage/logs/laravel.log
      - nginx.error           # reference another module's detected path
  system:
    intervals: { cpu: 1s, disk: 10s }
  exec:
    - id: queue
      title: queue length
      type: stat
      command: ["/usr/local/bin/queue-stats", "--json"]
      interval: 10s
```

Presets live in `presets/*.yaml` and use the same schema. A user layout saved with `e` → `s` writes only the `pages` section to the user config. `zoom` views merge key by key across config layers.

---

## 8. MVP modules

| Module | Detection | Data source | Widgets |
|---|---|---|---|
| `system` | always | `/proc/stat`, `/proc/meminfo`, `/proc/diskstats`, `/proc/net/dev`, `statfs`, `/proc/[pid]/stat` | `cpu`, `memory`, `disk`, `network`, `processes` |
| `nginx` | process `nginx` or `/etc/nginx/nginx.conf` | parse `access_log`/`error_log`/`log_format` from config; tail logs; optional `stub_status` | `requests` (table), `traffic` (sparkline + status split + slowest), `errors` (log) |
| `logs` | always (plus auto-found app logs: `*/storage/logs/laravel.log`, `wp-content/debug.log`, `/var/log/syslog`) | shared tailer; level detection by regex | `stream` (log) |
| `mysql` | process `mysqld`/`mariadbd`, port 3306, or socket | `SHOW GLOBAL STATUS` (qps, threads, slow count), `information_schema.PROCESSLIST`; slow log tail if enabled; `performance_schema` history only when enabled | `queries` (table), `stats` (stat) |
| `phpfpm` | process `php-fpm*` + pool config with `pm.status_path` | FastCGI request straight to the FPM socket (no web server needed); slowlog tail | `pool` (stat: active, idle, queue, max children reached), `slow` (log) |
| `docker` | `/var/run/docker.sock` readable | Engine API: `/containers/json`, one-shot `/containers/{id}/stats?stream=false` only for visible rows | `containers` (table) |
| `systemd` | `systemctl` bus available | D-Bus `ListUnits`; failed units + user watchlist | `services` (table) |
| `exec` | configured by user | runs user command on an interval, expects JSON (§9) | any type declared in config |

### Notes
- **nginx durations:** the default `combined` format has no timing. If `$request_time` is missing, the module still works and sets `Detection.Hint` suggesting a `log_format` change.
- **MySQL in production:** never enable `general_log`. The `dev` preset can turn on `statement_history`, which reads `performance_schema.events_statements_history_long` and requires those consumers to be enabled. Recommend a dedicated user with only `PROCESS` and `SELECT` on `performance_schema`.
- **Docker socket:** membership in the `docker` group is effectively root. Document this clearly; the module only reads.

---

## 9. `exec` module protocol

For anything not covered by a module, without writing Go. The command must print one JSON object per run on stdout:

```json
{ "type": "stat", "items": [ { "key": "pending", "value": "42", "severity": "warn" } ] }
{ "type": "gauge", "label": "queue", "value": 42, "max": 1000 }
{ "type": "sparkline", "label": "jobs/s", "point": 3.5 }
{ "type": "table", "columns": ["job", "age"], "rows": [["SendMail", "2m"]] }
```

Timeout = interval / 2 (max 10 s). Non-zero exit or invalid JSON sets the widget status to `Warn` with the stderr tail. Minimum interval 2 s.

---

## 10. Repository structure

```
cmd/stacktop/              main.go, flags
pkg/module/               public module API (interface, data types)
internal/core/            registry, detector runner, scheduler, data bus
internal/layout/          layout engine, presets loading
internal/ui/              Bubble Tea app, widget renderers, themes, keymap
internal/config/          loading, merging, validation, saving
internal/services/        tailer, procfs, masker, clock
modules/system/           one package per module
modules/nginx/
modules/logs/
modules/mysql/
modules/phpfpm/
modules/docker/
modules/systemd/
modules/exec/
modules/all/              blank imports of all built-in modules
presets/                  default.yaml, prod.yaml, dev.yaml, tv.yaml (go:embed)
testdata/                 fixtures: /proc snapshots, nginx configs, log samples
docs/                     modules/*.md, configuration.md, CONTRIBUTING.md
```

### Adding a module (contributor checklist)
1. Create `modules/<name>/` implementing `module.Module`.
2. Register in `init()`, add a blank import in `modules/all`.
3. `Detect()` uses only `DetectEnv` (filesystem and process abstractions) so it is testable with fixtures.
4. Use `Services.Tail` / `Services.Proc` instead of own readers.
5. Add fixtures in `testdata/<name>/`, unit tests for parsing and detection.
6. Add `docs/modules/<name>.md`: what it detects, required permissions, config keys.
7. Benchmark stays within budget (`make bench`).

---

## 11. Security and privacy

- **Read-only by default.** Data collection never writes to the system or changes service config. Enabling MySQL `performance_schema` consumers etc. is documented, never automatic. A module may later offer *actions* that change something (kill a query, restart a unit) as `Action` controls (§5.5); that is decided per module, always started by an explicit key press, never automatic, and each such module documents what it can change and which permissions it needs.
- **No root needed** for the default experience. Modules that lack permissions report `Status: Warn` with a hint (e.g. "add user to adm group to read nginx logs") instead of failing.
- **Secret masking** (core `Masker`, applied to every log line, table cell and SQL text before it reaches the screen): passwords in URLs, `Authorization`/`Cookie` headers, common token patterns (JWT, `sk_…`, AWS keys), `password=`/`token=` query params, string literals in SQL when `mysql.mask_literals: true` (default on in `tv` preset). Important because TV mode puts the screen in front of everyone.
- **No network calls** except to local sockets the user's services expose. No telemetry.

---

## 12. Testing

- **Unit:** parsers (nginx log formats, `/proc` files, MySQL status) against fixtures.
- **Detection:** fake filesystem/process tables per scenario (`testdata/scenarios/lemp`, `.../docker-only`, `.../bare`).
- **UI:** golden snapshot tests with `teatest` for layouts at 80/120/200 columns.
- **Performance:** benchmarks for each module's hot path plus an end-to-end soak test (10 min, `default` preset, replayed logs at 500 lines/s) asserting the §3 budget. Runs in CI.
- **Integration (optional, nightly):** docker-compose stack with nginx + php-fpm + MySQL.

---

## 13. Distribution

- GoReleaser on tags: `linux/amd64`, `linux/arm64` static binaries; `.deb` and `.rpm`; checksums and signatures.
- `curl -fsSL https://<domain>/install.sh | sh` (verifies checksum).
- Homebrew tap (for macOS best-effort later and Linuxbrew).
- `stacktop --version`, `stacktop doctor` (prints detection results, hints and permissions; useful for bug reports).

---

## 14. Roadmap

| Version | Scope |
|---|---|
| **v0.1** | Core (registry, scheduler, bus, renderer, config), `system`, `logs`, `nginx`, `default` preset, basic keybindings |
| **v0.2** (released) | `mysql`, `phpfpm`, `docker`, `systemd`, presets `prod`/`dev`, filter, zoom, command mode, `stacktop doctor` |
| **v0.3** | Layout edit mode + save, TV mode, `exec` module, secret masking hardening, themes |
| **v0.4** | Community modules: `postgres`, `redis`, `apache`, `caddy`, `supervisor`, `rabbitmq` |
| **v1.0** | Stable `pkg/module` API (semver guarantee), docs site, performance budget enforced in CI |
| **Later** | `--web` (same data bus served to a browser, ideal for TVs), custom builds with selected external modules (xcaddy-style), out-of-process plugins if demand appears |

---

## 15. Open questions

1. Secure the `stacktop` GitHub org and a domain (e.g. `stacktop.dev`).
2. License: MIT (simplest) or Apache-2.0 (explicit patent grant). Both fine for community.
3. Module acceptance policy: everything in the main repo vs. "core modules" in main repo + a `contrib` org.
4. Whether the `docker` module should also offer per-container log tailing in v0.2 or later.
5. Minimum supported distros (proposal: Ubuntu 20.04+, Debian 11+, RHEL/Alma 8+).
