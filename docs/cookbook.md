# Cookbook

Short answers. Each recipe is a config you can paste into `~/.config/stacktop/config.yaml` (or pass
with `--config`). A complete file for each setup is in [`examples/`](../examples).

## Watch my nginx, php-fpm and MySQL on one server

Use the production example and adjust the service names:
[`examples/lemp-server.yaml`](../examples/lemp-server.yaml). Before it shows everything:

- php-fpm needs `pm.status_path = /status` ([php-fpm](modules/phpfpm.md))
- MySQL needs a read-only user ([mysql](modules/mysql.md))
- your user needs to read the logs: `sudo usermod -aG adm $USER`

`stacktop doctor` shows what is still missing.

## See every request and every query while I develop

    stacktop --preset dev

![dev overview](img/overview.svg)

For your own pages, see [`examples/laravel-dev.yaml`](../examples/laravel-dev.yaml). The database
page lists running queries and, scrolling below them, every statement as it finishes with how long
it took:

![database](img/database.svg)

## Monitor MySQL that runs in Docker

stacktop runs on the host and is told where to connect:

```yaml
pages:
  - name: database
    rows:
      - widgets: [mysql.stats, mysql.queries:2]
      - widgets: [mysql.history]
modules:
  mysql:
    host: 127.0.0.1:3306        # the port the container publishes
    cnf: /home/you/.config/stacktop/mysql.cnf   # [client] user= / password=, chmod 600
```

Details and the user to create: [`examples/mysql-in-docker.yaml`](../examples/mysql-in-docker.yaml).

## Monitor nginx that runs in Docker

Make the container write its logs to a folder the host can read, then point stacktop at them:

```yaml
modules:
  nginx:
    access_log: /home/you/stack/logs/nginx/access.log
    error_log: /home/you/stack/logs/nginx/error.log
```

Full recipe, including `$request_time` for durations:
[`examples/nginx-in-docker.yaml`](../examples/nginx-in-docker.yaml).

## Watch Redis

On the same machine it is found by itself: add the widgets, or open the `cache` page of `dev`/`prod`.
In a container or elsewhere, tell stacktop where:

```yaml
pages:
  - name: cache
    rows:
      - widgets: [redis.stats, redis.ops:2, redis.memory]
      - widgets: [redis.slowlog, redis.clientlist]
modules:
  redis:
    addr: 127.0.0.1:6379
    password_file: /home/you/.config/stacktop/redis.pass
```

More: [redis](modules/redis.md), [`examples/redis-in-docker.yaml`](../examples/redis-in-docker.yaml).

## Show how long requests take

Add `$request_time` to nginx's `log_format` (see [nginx](modules/nginx.md)). The `ms` column and the
`nginx.slowest` panel then have numbers.

## Open a whole database screen behind one panel

Put one line about the database on the main page and everything else behind `enter`:

```yaml
pages:
  - name: overview
    rows:
      - widgets: [system.cpu, system.memory]
      - widgets: [mysql.queries:2, mysql.stats]
zoom:
  mysql.queries:
    pages:
      - name: now
        rows:
          - widgets: [mysql.queries]
          - widgets: [mysql.history, mysql.locks]
      - name: slow
        rows:
          - widgets: [mysql.slow, mysql.errors]
```

![zoom](img/zoom.svg)

More in [zoom views](zoom-views.md).

## Find one thing in a busy panel

Focus the panel with `tab`, press `/`, type. Text matches anywhere in the row; `re:` starts a regular
expression. `enter` keeps the filter, `esc` clears it.

![filter](img/filter.svg)

## Collect less often (or more often)

Per module in the config:

```yaml
modules:
  mysql:  { interval: 5s }
  system: { intervals: { cpu: 2s, network: 2s } }
```

or until you quit, from inside stacktop: `:interval mysql 5s`.

## Watch specific systemd services

```yaml
modules:
  systemd:
    watch: [nginx, mysql, php8.3-fpm, redis-server]
```

## Hide health checks from the numbers

```yaml
modules:
  nginx:
    ignore_paths: ["/health", "/static/*"]
```

## Follow an application log next to the system's

```yaml
modules:
  logs:
    sources:
      - auto
      - /var/www/app/storage/logs/laravel.log
```

## Put it on a wall screen

    stacktop --tv

Pages rotate every 20 s, no footer, high contrast. Your own pages and the rotation time are in
[`examples/tv.yaml`](../examples/tv.yaml); details under [TV mode](configuration.md#tv-mode).

## Use a light terminal

```yaml
theme: light
```

![light](img/light.svg)

## Start somewhere else than the default layout

    stacktop --preset prod

or `preset: prod` in the config. Inside stacktop, `:preset dev` switches.

## Look at everything one module offers

Inside stacktop: `:mysql`, `:docker`, `:nginx`, … opens all of that module's widgets, even ones
not on your pages.

![the :modules command](img/modules.svg)
