# redis

Watches a Redis, Valkey or KeyDB server: how busy it is, how much memory it holds, who is
connected, what is slow and what the keyspace looks like. It only sends read-only commands
(`INFO`, `SLOWLOG GET`, `CLIENT LIST`) and names its own connection `stacktop`.

Detected when a `redis-server`, `valkey-server`, `redis-stack-server` or `keydb-server` process runs,
or a socket exists at one of the usual paths (`/var/run/redis/redis-server.sock`, `/run/redis/redis.sock`,
`/tmp/redis.sock`). A server in a container is not seen from the host: set `addr` (below); widgets you
list in your own `pages` show even when detection says "not found".

## Widgets

Pick what you want; only the widgets on screen are fetched (the slow log and the client list cost a
command each, so they are asked for only when shown).

| Widget | Type | Shows |
|---|---|---|
| `redis.stats` | stat | version, role, uptime, clients, ops/s, hit rate, memory, keys, evicted, expired, rejected |
| `redis.ops` | sparkline | commands per second |
| `redis.memory` | sparkline | memory used (against `maxmemory` when set) |
| `redis.clients` | sparkline | connected clients |
| `redis.hitrate` | sparkline | share of key lookups that found the key (recent, not since start) |
| `redis.network` | sparkline | bytes in plus out per second |
| `redis.cpu` | sparkline | CPU used by the server (100% = one core) |
| `redis.keys` | table | databases with keys, keys with expiry, average time to live |
| `redis.commands` | table | commands by total time: calls, time per call, share, failures |
| `redis.slowlog` | logstream | commands over `slowlog-log-slower-than`, with the client |
| `redis.clientlist` | table | clients by recent activity: address, name, age, idle, last command, memory |
| `redis.memory.info` | stat | used, resident, peak, dataset, fragmentation, maxmemory, eviction policy |
| `redis.persistence` | stat | last save, changes since, background save status, append-only file |
| `redis.replication` | stat | role, replicas and their lag, or the link to the primary |
| `redis.errors` | table | error replies by kind |
| `redis.channels` | table | active pub/sub channels with their subscribers (most subscribed first) |
| `redis.publish` | sparkline | `PUBLISH` calls per second |
| `redis.messages` | logstream | the live messages on the patterns you choose (below); zoom to pick one channel |
| `redis.streams` | table | streams: length, consumer groups, first and last id, age of the last entry |
| `redis.consumers` | table | consumer groups: consumers, pending, lag, last delivered id |

The `dev` and `prod` presets have a `cache` page with the first group.

Colours: memory above 90% of `maxmemory`, blocked clients and evictions are yellow; rejected connections,
a failed background save, a replica link that is down are red.

## Config (`modules.redis`)

```yaml
modules:
  redis:
    addr: 127.0.0.1:6379          # host:port, or a socket path like /run/redis/redis.sock
    username: ""                  # ACL user (Redis 6+), optional
    password: ""                  # or password_file, or the REDISCLI_AUTH environment variable
    password_file: /home/you/.config/stacktop/redis.pass   # one line, chmod 600
    tls: false                    # connect with TLS
    interval: 2s                  # minimum 500ms
    redact_values: true           # slow log shows the command and its key, not the values
    slowlog_entries: 25           # how many slow log entries are asked for
    clients_limit: 30             # rows in the client list
    commands_limit: 15            # rows in the busiest-commands table
```

    pubsub_patterns: []           # what redis.messages shows, see below
    pubsub_redact: false          # messages: show only the size, not the content
    streams: []                   # stream keys to show; empty = find them with SCAN

`addr` defaults to the socket detection found, else `127.0.0.1:6379`.

## Pub/sub messages

`redis.channels` and `redis.publish` only read counters: who listens where and how many messages are
published. To see the messages themselves stacktop has to subscribe, and that is **your decision**: it
does nothing until you list what to watch.

```yaml
modules:
  redis:
    pubsub_patterns: ["orders.*", "notifications"]   # glob patterns, as in PSUBSCRIBE
    # pubsub_patterns: ["*"]                          # everything
```

- It opens one extra connection (named `stacktop-subscriber`) and uses `PSUBSCRIBE`. Nothing is published
  and no data is changed, but the server sends us every matching message, so on a very busy channel
  `*` costs bandwidth and CPU on both sides.
- At most 200 messages a second are shown; the rest are counted (`… N messages not shown`).
- Message content goes through stacktop's secret masking and is cut at 300 characters. `pubsub_redact:
  true` shows only the channel and the size.
- Without `pubsub_patterns` the widget says how to choose and subscribes to nothing.

### Pick one channel

Subscribe to everything, then narrow it down while you look: focus `pub/sub messages`, press `enter` to
zoom, and `[` / `]` step through `all` and the channels seen so far (by name, new ones appear within a
second). The module then drops the other channels before they reach the screen, so the widget's
history holds only that channel instead of being pushed out by a busier one. `/` still filters what
is shown by channel or text (`/orders.new`, `re:^orders\.`).

## Streams

`redis.streams` and `redis.consumers` list streams (Redis 5+) with the consumer groups of each:
pending entries (yellow above 1000) and, on Redis 7, the lag. Streams are found with `SCAN … TYPE stream`
(Redis 6+), bounded to a few thousand keys and repeated every 10 s. On a large keyspace or an older server
name them: `streams: ["jobs", "audit"]`.

## Access

Plain Redis needs nothing. With a password stacktop logs in with `AUTH`; the account only needs
permission for `INFO`, `SLOWLOG`, `CLIENT`, `PUBSUB`, `SCAN` and `XINFO` (Redis ACL: `+info +slowlog +client|list +client|setname +pubsub +scan +xinfo +psubscribe`).
Without them the widget says what was refused instead of staying empty.

## Privacy

`SLOWLOG` shows the arguments of slow commands, which can be values you would not want on a screen. By
default stacktop shows only the command and its key (`SET session:42 … (2 more)`), and never the
arguments of `AUTH`, `HELLO`, `MIGRATE`, `ACL` or `CONFIG`. `redact_values: false` shows them, still
passed through stacktop's secret masking.

## Redis in Docker

Publish the port (`-p 127.0.0.1:6379:6379`) and set `addr`: see
[`examples/redis-in-docker.yaml`](../../examples/redis-in-docker.yaml).

## Check it against your server: `stacktop diag`

```sh
stacktop diag
```

sends every command the widgets use and prints one line per probe: the version,
memory settings and, for each widget, whether the server (or your ACL user)
allows it. The report contains no keys, values or client addresses, so it is
safe to paste into an issue. A restricted ACL user needs `+info +client|list
+slowlog +pubsub +scan +xinfo`.

## How this module is tested

Besides unit tests, `go test -tags integration ./modules/redis` starts real
servers (Redis 5, 7 and 8) in throwaway containers, loads keys, a stream with a
consumer group, a subscriber and slow commands, and checks every widget with
full access, as an ACL user and as one that is allowed almost nothing, and with
a wrong password. `examples/redis-demo/demo.sh up` starts one such server with
traffic so you can look at the dashboard yourself.
