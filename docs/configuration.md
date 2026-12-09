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

## Filtering a panel

`/` opens an input line at the bottom for the focused panel (inside a zoom, for
the focused panel of that zoom). It filters as you type:

- plain text: case-insensitive substring;
- `re:` prefix: a regular expression, e.g. `re:5\d\d|timeout` (an invalid one shows
  everything and says so).

Tables are searched row by row (all cells together), logs by source and text,
key/value panels by key and value. `enter` keeps the filter (the panel title
shows `/text`), `esc` removes it; typing `/` again edits it. The filter is
remembered per widget, also when you switch pages or open a zoom. Logs are
searched through everything stacktop still keeps (the last 500 lines), not just
what fits on screen.
