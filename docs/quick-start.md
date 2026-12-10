# Quick start

## 1. Install

    go install github.com/MindaugasR/stacktop/cmd/stacktop@latest

or download a `.deb`, `.rpm` or tarball from *Releases* (once a version is tagged), or clone and `make build`.

## 2. Look around

    stacktop demo

The dashboard on made-up data, so you can try every key before pointing it at a real server.

![overview](img/overview.svg)

| Key | Does |
|---|---|
| `tab` / `shift+tab` | move between panels |
| `enter` | open the focused panel with more detail. A `»` in its title means there is more behind it |
| `esc` | back |
| `1`-`9` | switch page (database, php, web, …) |
| `/` | filter the focused panel: `/timeout` or `/re:5\d\d` |
| `:` | commands: `:modules`, `:mysql`, `:preset prod`, `:theme light`, `:interval mysql 5s` |
| `p` | pause the screen to read it |
| wheel, `↑` `↓`, `pgup` `pgdn`, `home` `end` | scroll a log panel back. It stops moving while you read (new lines wait); `end` or scrolling to the bottom follows again |
| `y` / `Y` | copy the focused log panel (what is on screen / the whole buffer) to the clipboard through the terminal (OSC 52; needs a terminal that allows it) |
| `m` | mouse on / off. Off lets the terminal select and copy text; on makes the wheel scroll logs |
| `?` | help, and which modules run |

## 3. Run it for real

    stacktop

stacktop looks at what runs on this machine (processes, sockets, config files) and shows those parts.
Everything it needs is read-only and works without root.

If a part you expected is missing:

    stacktop doctor

lists each module, what was found, which files are readable and what to change. The usual causes:

| You see | Do |
|---|---|
| a log is `[no permission …]` | `sudo usermod -aG adm $USER`, log in again |
| php-fpm has a hint about a status page | set `pm.status_path = /status` in the pool, reload php-fpm |
| MySQL is "not found" | it runs in a container or needs a user: see [mysql](modules/mysql.md) and [the example](../examples/mysql-in-docker.yaml) |
| nginx is in a container | its logs must be readable from the host: [the example](../examples/nginx-in-docker.yaml) |

## 4. Pick a layout

    stacktop --preset prod      # calm: what is wrong, cheap to run
    stacktop --preset dev       # everything that happens: every request, every query
    stacktop --preset laravel   # one Laravel app: exceptions, queues, schedule, database, Telescope, the machine under it

![prod](img/prod.svg)

## 5. Your own config

Start from an [example](../examples) and save it as `~/.config/stacktop/config.yaml`; stacktop reads it
on start.

```yaml
pages:
  - name: overview
    rows:
      - widgets: [system.cpu, system.memory, system.disk]
      - widgets: [nginx.requests:2, nginx.status]
      - widgets: [logs.stream]
```

A widget is `module.name`; `:2` makes it twice as wide. All of them are in [widgets](widgets.md).
Everything else you can set is in the [configuration reference](configuration.md).

## Next

- [Cookbook](cookbook.md): copy-paste answers
- [Zoom views](zoom-views.md): put a whole screen behind `enter`
- [Troubleshooting](troubleshooting.md)
