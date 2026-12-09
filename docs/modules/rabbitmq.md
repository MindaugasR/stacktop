# rabbitmq

Detected when a process named `rabbitmq-server` runs or `/etc/rabbitmq/{rabbitmq.conf,
rabbitmq-env.conf,enabled_plugins}` exists. stacktop reads the **management HTTP API** with
`GET` requests only; it never declares, purges or deletes anything. The port is taken from
`management.tcp.port` in `rabbitmq.conf` (default 15672).

Needs the management plugin and a user with the `monitoring` tag (`guest` works from localhost
only):

```sh
rabbitmq-plugins enable rabbitmq_management
rabbitmqctl add_user stacktop 'a-password'
rabbitmqctl set_user_tags stacktop monitoring
rabbitmqctl set_permissions -p / stacktop '' '' '.*'
```

| Widget | Type | Data |
|---|---|---|
| `rabbitmq.stats` | stat | version, queues, connections, channels, consumers, ready/unacked, alarms and partitions |
| `rabbitmq.messages` | sparkline | messages in all queues (ready + unacked) |
| `rabbitmq.ready` | sparkline | messages ready for delivery |
| `rabbitmq.unacked` | sparkline | delivered, not yet acknowledged |
| `rabbitmq.publish` | sparkline | messages published per second |
| `rabbitmq.deliver` | sparkline | messages delivered per second |
| `rabbitmq.ack` | sparkline | messages acknowledged per second |
| `rabbitmq.memory` | gauge | memory against the high watermark (red on alarm) |
| `rabbitmq.fds` | gauge | file descriptors used |
| `rabbitmq.queues` | table | deepest queues first: state, ready, unacked, in/out rates, consumers, memory |
| `rabbitmq.queue` | stat | one queue in detail; zoom and pick it with `[` `]` |
| `rabbitmq.depth` | sparkline | depth of the queue chosen in `rabbitmq.queue` |
| `rabbitmq.connections` | table | clients: user, state (blocked = flow control), channels, traffic |
| `rabbitmq.consumers` | table | consumers: queue, tag, prefetch, ack, active |
| `rabbitmq.exchanges` | table | exchanges with rates in and out (idle built-ins hidden) |
| `rabbitmq.nodes` | table | nodes: uptime, memory, disk, descriptors, sockets, alarms |
| `rabbitmq.log` | logstream | the broker's log file |

A queue with messages ready but **no consumers** is highlighted: that is how a stuck worker shows
up.

## Config (`modules.rabbitmq`)

```yaml
modules:
  rabbitmq:
    url: http://127.0.0.1:15672
    username: stacktop            # default guest
    password: ""                  # or password_file
    password_file: ""
    insecure_skip_verify: false   # https with a self-signed certificate
    vhost: ""                     # only this vhost's queues; empty = all
    queue_limit: 30               # rows in the tables
    hide_queues: ["amq.*"]        # exact names or a prefix with a trailing *
    interval: 3s
    log_file: auto                # /var/log/rabbitmq/rabbit@<host>.log
```

## Permissions

The log file is usually readable by the `rabbitmq` group only. Without access the module shows
`Warn` with a hint, and the API widgets still work.
