# flow

A map of where traffic goes on this server: from the outside to the web server,
on to the application, and from there to databases, caches and queues. Each box
shows what the service handles per second, the lines show how much goes where
(a busier line is drawn heavier), and a service that answers with errors shows
how its answers are split, so "92% 2xx, 6% 4xx, 2% 5xx" is one glance away.

A simplified picture (the real one has more boxes and colors):

```
                                                  ╭─php-fpm──────────────╮
                       ╭─nginx───────────╮     ┌─▶│ 147 req/s            │─┐  ╭─laravel────────╮
  ╭─clients───╮        │ 184 req/s       │     │  ╰──────────────────────╯ └─▶│ 147 req/s      │━┳┳▶ …
  │ 184 req/s │───────▶│ ███████████████ │─┬───┘                              ╰────────────────╯ ┃┗━▶ redis
  ╰───────────╯        │ 2xx 88%  3xx 6% │ │      ╭─static files───╮                              ┗━━▶ mysql
                       │ 4xx 5%  5xx 1%  │ └─────▶│ 37 req/s       │
                       ╰─────────────────╯        ╰────────────────╯
```

## It works out the picture itself

You do not describe your stack. Every module that can see part of the picture
reports its part, and the map joins them:

- the web server (nginx, Apache, Caddy, LiteSpeed…) says how many requests came
  in and how they ended, and where it passes them on;
- the application server and the application say what they receive and what they
  ask of databases, caches and queues;
- each data store and queue says what it handles.

Parts are joined by the name of the service, so the web server and the
application both calling the application server `phpfpm` end up as one box.
Whatever is installed shows up, and whatever is not does not: Apache instead of
nginx gives the same map with an Apache box. A link is only drawn when a module
actually observed it; nothing is guessed.

While the map is on screen the modules that feed it run, as long as they were
detected on this machine or you configured them. The map shrinks to fit: with
less room the labels on the lines go first, then the text in the boxes wraps,
and in a panel that is too small it becomes a list of links (zoom with `enter`
for the full picture).

## Using it

The map is not in a preset yet; put it on a page of your own:

```yaml
pages:
  - name: traffic
    rows:
      - widgets: [flow.map]
```

## Status

This is the first step. The map, the joining and the drawing are in place and the
demo (`stacktop demo`, last page of the dev preset) shows it with every part
reported. The real modules start reporting their parts one by one; until a module
does, it is simply not on the map. Nothing is shown for a server where no module
reports yet.

## For module authors

A module takes part by declaring a widget of type `Flow` (for example
`nginx.flow`) and emitting `module.FlowData`. Name services with the shared
vocabulary documented in [pkg/module/flow.go](../../pkg/module/flow.go)
(`clients`, `nginx`, `phpfpm`, `laravel`, `mysql`, `redis`, `rabbitmq`…) so that
parts join. Report only what you observe: rates per second, the split of
outcomes, links you have seen traffic on.
