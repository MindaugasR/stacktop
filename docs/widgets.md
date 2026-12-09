# Widgets

Every widget id you can put in `pages` or `zoom`. Types: **table**, **logstream** (scrolling
lines), **sparkline** (a graph over time), **gauge** (a bar), **stat** (key/value pairs).
*In presets* lists where it is shown by default; an empty cell means you add it yourself.

This file is generated: `go run ./internal/docshots widgets`.

## docker

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `docker.containers` | table | Containers with CPU and memory | prod, dev |
| `docker.logs` | logstream | Live output of the chosen container |  |

## logs

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `logs.stream` | logstream | Merged tail of application and system logs | default, prod, dev, tv |

## mysql

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `mysql.stats` | stat | Queries/s, threads, connections, slow queries, table cache | prod, dev |
| `mysql.queries` | table | What the server is executing right now, longest first | prod, dev |
| `mysql.history` | logstream | Statements as they finish: who, how long, rows, SQL. Scrolls; old ones drop off (performance_schema) | prod, dev |
| `mysql.qps` | sparkline | Statements per second over time | prod, dev |
| `mysql.threads` | sparkline | Threads executing a statement over time |  |
| `mysql.traffic` | sparkline | Bytes received plus sent per second |  |
| `mysql.memory` | sparkline | Resident memory of mysqld; the memory the server accounts for when it runs elsewhere |  |
| `mysql.cpu` | sparkline | CPU used by mysqld (100% = one core); only when mysqld runs on this machine |  |
| `mysql.innodb` | stat | Buffer pool size, fill, dirty pages, hit rate, row operations, row locks |  |
| `mysql.commands` | stat | Selects, inserts, updates, deletes, transactions per second; full scans and temp tables |  |
| `mysql.slow` | logstream | The slow query log, from its file or from mysql.slow_log | prod, dev |
| `mysql.errors` | logstream | The server error log, from its file or performance_schema.error_log | prod, dev |
| `mysql.locks` | table | Transactions waiting for a row lock and who blocks them (sys schema) |  |
| `mysql.replication` | stat | Replica threads and lag; says so when this is not a replica |  |
| `mysql.sizes` | table | Tables by data plus index size (refreshed every minute) |  |
| `mysql.digest` | table | Statements by total time since server start (needs performance_schema) |  |

## nginx

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `nginx.requests` | table | Latest requests | default, prod, dev, tv |
| `nginx.traffic` | sparkline | Requests per second | default, prod, dev, tv |
| `nginx.status` | stat | Status classes and timing over the last minute | default, prod, dev, tv |
| `nginx.slowest` | table | Slowest requests of the last 5 minutes (needs $request_time) | dev |
| `nginx.errors` | logstream | nginx error log | default, prod, dev, tv |

## phpfpm

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `phpfpm.pool` | stat | Pool state: workers, listen queue, slow requests | prod, dev |
| `phpfpm.workers` | table | Every worker with its current or last request, running ones first | prod, dev |
| `phpfpm.slow` | logstream | The pool's slow log | prod, dev |
| `phpfpm.access` | logstream | The pool's access.log, coloured by HTTP status |  |
| `phpfpm.top` | table | Paths from the access log: count, time, 5xx. Ids in paths are folded ({id}); time needs `%{mili}d ms` in access.format |  |
| `phpfpm.pools` | table | Every pool at once: workers, queue, requests/s, slow, memory |  |
| `phpfpm.active` | sparkline | Busy workers over time | prod, dev |
| `phpfpm.rate` | sparkline | Requests per second over time | prod, dev |
| `phpfpm.memory` | sparkline | Resident memory (RSS) of the pool's workers over time |  |
| `phpfpm.cpu` | sparkline | CPU used by the pool's workers over time (100% = one core) |  |
| `phpfpm.queue` | sparkline | Requests waiting for a worker over time |  |
| `phpfpm.errors` | logstream | php-fpm and PHP errors | prod, dev |

## rabbitmq

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `rabbitmq.stats` | stat | Version, queues, connections, channels, consumers, ready and unacked messages, alarms | default, prod, dev, tv |
| `rabbitmq.messages` | sparkline | Messages in all queues (ready + unacked) over time | default, prod, dev, tv |
| `rabbitmq.ready` | sparkline | Messages ready to be delivered over time |  |
| `rabbitmq.unacked` | sparkline | Delivered but not yet acknowledged messages over time |  |
| `rabbitmq.publish` | sparkline | Messages published per second | default, prod, dev, tv |
| `rabbitmq.deliver` | sparkline | Messages delivered to consumers per second |  |
| `rabbitmq.ack` | sparkline | Messages acknowledged per second |  |
| `rabbitmq.memory` | gauge | Memory of the node against its high watermark | dev |
| `rabbitmq.fds` | gauge | File descriptors used by the node |  |
| `rabbitmq.queues` | table | Queues, deepest first: state, messages, rates, consumers, memory | default, prod, dev, tv |
| `rabbitmq.queue` | stat | One queue in detail; pick it with [ ] (zoom) |  |
| `rabbitmq.depth` | sparkline | Messages of the queue chosen in the queue widget over time |  |
| `rabbitmq.connections` | table | Client connections: user, state, channels, traffic | dev |
| `rabbitmq.consumers` | table | Consumers: queue, tag, prefetch, whether they ack |  |
| `rabbitmq.exchanges` | table | Exchanges with their message rates in and out |  |
| `rabbitmq.nodes` | table | Cluster nodes: uptime, memory, disk, file descriptors, alarms | prod |
| `rabbitmq.log` | logstream | The broker's log file | default, prod, dev, tv |

## system

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `system.cpu` | gauge | CPU utilization | default, prod, dev, tv |
| `system.memory` | gauge | Memory in use (excluding reclaimable cache) | default, prod, dev, tv |
| `system.disk` | gauge | Filesystem usage (modules.system.disk_path, default /) | default, prod, dev, tv |
| `system.network` | sparkline | Network throughput (all physical interfaces, or the one picked with [ ]) | default, prod, dev, tv |
| `system.processes` | table | Top processes by CPU | prod |
| `system.cpu.info` | stat | CPU model, clock, load average and time split |  |
| `system.cpu.cores` | table | Utilization and clock per logical CPU |  |
| `system.memory.info` | stat | Memory and swap breakdown |  |
| `system.disk.mounts` | table | Mounted filesystems and their usage |  |
| `system.disk.io` | table | Throughput and busy time per block device |  |
| `system.network.ifaces` | table | Rates, totals and errors per network interface |  |
| `system.network.top` | table | TCP connections by traffic, with bytes per second and totals |  |
| `system.network.conns` | logstream | TCP connections opening and closing, with direction and interface |  |

## systemd

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `systemd.services` | table | Failed units and the ones you watch | prod, dev |
| `systemd.unit` | stat | Properties of the chosen unit |  |

Module settings are in [configuration](configuration.md#modules).
