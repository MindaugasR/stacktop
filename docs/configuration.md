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
