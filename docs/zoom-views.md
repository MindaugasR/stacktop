# Zoom views: your own screen behind a widget

On a dashboard you pick the widgets you want. `enter` on one normally expands it
(with the companion panels its module declares). A `zoom:` block replaces that
with a screen of your own, built from any widgets of any module.

```yaml
pages:
  - name: overview
    rows:
      - widgets: [system.cpu, system.memory, mysql.queries]   # just the running queries here

zoom:
  mysql.queries:                 # what enter opens on this widget
    pages:                       # several screens, switched with 1-9
      - name: now
        rows:
          - widgets: [mysql.queries]
          - widgets: [mysql.history, mysql.locks]
      - name: slow
        rows:
          - widgets: [mysql.slow, mysql.errors]
  docker:                        # every docker widget that has no entry of its own
    rows:
      - widgets: [docker.containers, docker.logs]
```

- **Key**: a widget id (`mysql.queries`) or a module name (`mysql`). A widget's
  own entry beats its module's.
- **Content**: `pages:` (named screens, `1`-`9`) or just `rows:` (one screen).
  Rows and `id:weight` work exactly like on the dashboard.
- **Where am I**: the header shows the path, e.g. `stacktop › mysql.queries › slow`.
  `esc` goes back one level.
- **Nesting has no limit**: inside a view, `enter` on a widget that has a view
  of its own opens that one too, and the path grows
  (`stacktop › mysql.queries › now › mysql.locks`). Make it as deep as you like.
- **The widget itself**: inside the view opened for `mysql.queries`, `enter` on
  `mysql.queries` expands that widget (as without `zoom:`); the same for the
  module key. That is how a view never opens itself forever.
- Widgets whose module was not detected stay in your views (they show
  "waiting for data"). Unknown ids or keys are listed in the help screen (`?`).
- Without a `zoom:` entry nothing changes: `enter` zooms the widget as before.

## Telling which panels have more behind them

A title that ends in `»` (for example `running queries (mysql) »`) means `enter`
shows more than the widget itself: a view you configured, or the companion
panels its module provides. Plain widgets have no mark.

Inside a zoom, `tab` / `shift+tab` move between its panels (the widget, then its
details); `enter` on a detail panel opens it on a screen of its own (or its own
view, if you configured one) and the header path grows; `esc` goes back one step.
