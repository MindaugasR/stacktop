# stacktop

A single command that turns a Linux server into a live terminal dashboard: CPU, memory, disk,
network, logs and nginx requests in one view. Zero config, auto-detection, read-only, small footprint
(about 12 MB RSS in the default preset).

Status: **v0.1** (core, `system`, `logs`, `nginx`). See [SPEC.md](SPEC.md) for the roadmap.

## Build and run

    make build            # needs Go 1.27+
    ./bin/stacktop        # or: --preset prod, --config my.yaml
    ./bin/stacktop demo   # look around with made-up data, no server needed
    ./bin/stacktop help   # commands and options
    ./bin/stacktop doctor        # what was detected, which config loaded, which files are readable (paste into bug reports)

| Key | Action |
|---|---|
| `tab` / `shift+tab` | focus next / previous panel |
| `enter` / `esc` | zoom panel (with its details: per-core CPU, mounts, interfaces, ...) / back |
| `p` | pause / resume |
| `1`–`9` | switch page |
| `?` | help and module status |
| `q` / `ctrl+c` | quit |

## Docs

[configuration](docs/configuration.md) · modules: [system](docs/modules/system.md),
[logs](docs/modules/logs.md), [nginx](docs/modules/nginx.md)

## Development

    make test   make vet   make lint   make bench

Everything stays read-only: no shell-outs for data collection, no writes, no root.
