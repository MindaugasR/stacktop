# stacktop

A live terminal dashboard for a Linux server. One command shows CPU, memory, disk, network, logs,
nginx requests, php-fpm workers, running MySQL queries, Docker containers and systemd services,
and finds most of it by itself. Read-only, no root, small footprint.

![stacktop overview](docs/img/overview.svg)

Try it without a server: `stacktop demo` runs the same dashboard on made-up data.

## Install

From source (needs Go 1.27+):

    go install github.com/MindaugasR/stacktop/cmd/stacktop@latest

or clone and `make build` (binary in `bin/stacktop`). Packages (`.deb`, `.rpm`) and tarballs are
attached to each tagged release under *Releases*.

## First run

    stacktop              # detects what runs here and shows it
    stacktop doctor       # what it found, what it could not read, and why
    stacktop demo         # made-up data, to look around

Nothing is shown for something that was not found. If a module you expect is missing,
`stacktop doctor` says what to fix (a log you cannot read, a status page that is not enabled).
Then pick up from [Quick start](docs/quick-start.md).

## Make it yours

Copy an example, change what you like:

| Example | For |
|---|---|
| [`minimal.yaml`](examples/minimal.yaml) | the machine and its logs |
| [`lemp-server.yaml`](examples/lemp-server.yaml) | nginx + php-fpm + MySQL on one server, in production |
| [`laravel-dev.yaml`](examples/laravel-dev.yaml) | your own machine while developing |
| [`mysql-in-docker.yaml`](examples/mysql-in-docker.yaml) | MySQL in a container |
| [`nginx-in-docker.yaml`](examples/nginx-in-docker.yaml) | nginx in a container |
| [`laravel.yaml`](examples/laravel.yaml) | a Laravel project: log, exceptions, queues, workers, schedule, failed jobs, migrations, sessions, Telescope |
| [`redis-in-docker.yaml`](examples/redis-in-docker.yaml) | Redis in a container or elsewhere |
| [`apache-in-docker.yaml`](examples/apache-in-docker.yaml) | Apache httpd in a container |
| [`caddy.yaml`](examples/caddy.yaml) | Caddy: admin API, metrics and JSON logs |
| [`supervisor.yaml`](examples/supervisor.yaml) | supervisor-managed workers: states, problems, logs |
| [`rabbitmq.yaml`](examples/rabbitmq.yaml) | RabbitMQ queues, rates, consumers, nodes |
| [`kafka.yaml`](examples/kafka.yaml) | Kafka topics, consumer groups and lag |
| [`docker-host.yaml`](examples/docker-host.yaml) | a machine that runs containers |
| [`database-focus.yaml`](examples/database-focus.yaml) | a database workbench behind `enter` |
| [`tv.yaml`](examples/tv.yaml) | a wall screen |

    stacktop --config examples/lemp-server.yaml

## Documentation

- [Quick start](docs/quick-start.md): install, first run, keys, your first config
- [Cookbook](docs/cookbook.md): "I want X" with copy-paste answers
- [Configuration reference](docs/configuration.md): every key, presets, commands
- [Widgets](docs/widgets.md): every widget id you can place
- [Zoom views](docs/zoom-views.md): a screen of your own behind `enter`
- [Troubleshooting](docs/troubleshooting.md)
- Modules: [system](docs/modules/system.md), [logs](docs/modules/logs.md),
  [nginx](docs/modules/nginx.md), [laravel](docs/modules/laravel.md), [apache](docs/modules/apache.md), [caddy](docs/modules/caddy.md), [litespeed](docs/modules/litespeed.md),
  [phpfpm](docs/modules/phpfpm.md), [mysql](docs/modules/mysql.md), [postgres](docs/modules/postgres.md), [mongodb](docs/modules/mongodb.md), [redis](docs/modules/redis.md),
  [rabbitmq](docs/modules/rabbitmq.md), [kafka](docs/modules/kafka.md),
  [supervisor](docs/modules/supervisor.md), [docker](docs/modules/docker.md), [systemd](docs/modules/systemd.md),
  [flow](docs/modules/flow.md) (a map of where traffic goes)
- [SPEC.md](SPEC.md): design and roadmap

## Keys

| Key | Action |
|---|---|
| `tab` / `shift+tab` | next / previous panel |
| `enter` / `esc` | open the panel (`»` in a title = more behind it) / back |
| `/` | filter the panel: text, or `re:regex` |
| `:` | command line: `:mysql`, `:modules`, `:preset prod`, `:theme light`, `:interval mysql 5s` |
| `p` | pause / resume |
| `1`-`9` | switch page |
| `?` | help and module status |
| `q` / `ctrl+c` | quit |

## Development

    make test   make vet   make lint   make bench
    go run ./internal/docshots      # regenerate the screenshots in docs/img

Everything stays read-only: no writes, no root.
