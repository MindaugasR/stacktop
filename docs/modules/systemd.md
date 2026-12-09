# systemd

Detected when systemd is the init system (`/run/systemd/system` exists). Reads unit state through systemd's D-Bus API (`org.freedesktop.systemd1`); no `systemctl` or `journalctl` is spawned and no root is needed (reading is allowed for every user by default; a hardened polkit policy shows up as a warning with a hint).

| Widget | Type | Data |
|---|---|---|
| `systemd.services` | table | failed units (any type) and the units you watch |
| `systemd.unit` | stat | properties of one unit (zoom only) |

A unit you watch that is not running is a warning; one systemd has never heard of is listed as `not found`, so a typo is visible instead of hidden. The module's dot in the header turns yellow while anything is failed or a watched unit is down, and says how many in `:modules`.

## Zoom

`enter` on `systemd.services` shows the chosen unit's description, state, time since active, main PID, tasks, memory, CPU time, restart count, last result and unit file. Controls:

| Key | |
|---|---|
| `[` `]` | choose the unit (default: the first row, so the worst problem) |
| `a` | list every service that is running or starting, not only failed and watched ones |

## Config (`modules.systemd`)

```yaml
modules:
  systemd:
    watch: [nginx, mysql, php8.1-fpm, redis-server]   # ".service" is added when there is no suffix
    interval: 5s                                       # minimum 1s
    show_all: false
```
