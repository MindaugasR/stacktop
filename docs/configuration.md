# Configuration

Precedence, later wins: built-in defaults → preset → `/etc/stacktop/config.yaml` →
`~/.config/stacktop/config.yaml` (honors `XDG_CONFIG_HOME`) → `--config path` → CLI flags.

- Scalars (`theme`, `ui.max_fps`, …): the last layer that sets them wins.
- `pages`: replaced as a whole by the last layer that defines them.
- `modules.<name>`: merged key by key.
- Unknown keys are errors, so typos are reported with the file name.

Widgets are written `module.widget` or `module.widget:N` (relative width). Widgets of modules that
were not detected are skipped in presets, but kept in user-defined pages.

See [SPEC.md](../SPEC.md) §7 and `presets/default.yaml`.

## Presets

`--preset default|prod|dev` (or `preset:` in a config file) picks the starting layout.
Widgets of modules that were not detected on the server are left out, so one
preset fits every server.

| Preset | For | Shows |
|---|---|---|
| `default` | a quick look | health, nginx, logs |
| `prod` | a server people depend on | health, saturation, slow queries/requests and errors; no per-request tables, slower polling (cheap) |
| `dev` | your own machine | every request and every finished query, access logs, workers, top URLs; faster polling |

`prod` and `dev` come with `zoom:` screens, e.g. `enter` on `running queries`
opens a database screen with locks, errors, slow queries and top statements
([zoom views](zoom-views.md)). Anything you write in your own config replaces
the preset's `pages` (and `zoom` entries with the same key).
