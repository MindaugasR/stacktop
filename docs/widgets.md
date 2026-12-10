# Widgets

Every widget id you can put in `pages` or `zoom`. Types: **table**, **logstream** (scrolling
lines), **sparkline** (a graph over time), **gauge** (a bar), **stat** (key/value pairs), **flow** (a map of services and the traffic between them).
*In presets* lists where it is shown by default; an empty cell means you add it yourself.

This file is generated: `go run ./internal/docshots widgets`.

## apache

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `apache.stats` | stat | Version, uptime, workers, requests/s and traffic from mod_status | default, prod, dev, tv |
| `apache.workers` | gauge | Busy workers out of all worker slots | default, prod, dev, tv |
| `apache.busy` | sparkline | Busy workers over time |  |
| `apache.rate` | sparkline | Requests per second over time (mod_status) | default, prod, dev, tv |
| `apache.throughput` | sparkline | Bytes sent per second over time (mod_status) |  |
| `apache.cpu` | sparkline | CPU used by Apache over time (mod_status CPULoad) |  |
| `apache.scoreboard` | table | Workers per state: waiting, sending, reading, keepalive, ... | dev |
| `apache.requests` | table | Latest requests from the access log | default, prod, dev, tv |
| `apache.traffic` | sparkline | Requests per second from the access log |  |
| `apache.bandwidth` | sparkline | Bytes sent per second from the access log |  |
| `apache.status` | stat | Status classes and timing over the last minute (access log) | default, prod, dev, tv |
| `apache.codes` | table | Exact status codes of the last 5 minutes |  |
| `apache.slowest` | table | Slowest requests of the last 5 minutes (needs %D in LogFormat) | dev |
| `apache.top` | table | Busiest paths of the last 5 minutes |  |
| `apache.clients` | table | Busiest client addresses of the last 5 minutes |  |
| `apache.flow` | flow | This server's part of the traffic map: requests in, how they ended, static files (access log) |  |
| `apache.access` | logstream | The access log, line by line |  |
| `apache.errors` | logstream | Apache error log | default, prod, dev, tv |

## caddy

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `caddy.stats` | stat | Servers, sites, upstreams, requests/s, memory and CPU from the admin API | default, prod, dev, tv |
| `caddy.sites` | table | Hosts the running config serves and what handles them | dev |
| `caddy.upstreams` | table | Reverse proxy upstreams: in-flight requests and failures | dev |
| `caddy.rate` | sparkline | Requests per second over time (needs the `metrics` option) | default, prod, dev, tv |
| `caddy.inflight` | sparkline | Requests being handled right now (needs `metrics`) |  |
| `caddy.latency` | sparkline | Average request duration over time (needs `metrics`) |  |
| `caddy.memory` | sparkline | Resident memory of Caddy over time |  |
| `caddy.cpu` | sparkline | CPU used by Caddy over time (100% = one core) |  |
| `caddy.goroutines` | sparkline | Go goroutines over time |  |
| `caddy.requests` | table | Latest requests from the JSON access log | default, prod, dev, tv |
| `caddy.traffic` | sparkline | Requests per second from the access log |  |
| `caddy.bandwidth` | sparkline | Bytes sent per second from the access log |  |
| `caddy.status` | stat | Status classes and timing over the last minute (access log) | default, prod, dev, tv |
| `caddy.codes` | table | Exact status codes of the last 5 minutes |  |
| `caddy.slowest` | table | Slowest requests of the last 5 minutes | dev |
| `caddy.top` | table | Busiest paths of the last 5 minutes |  |
| `caddy.clients` | table | Busiest client addresses of the last 5 minutes |  |
| `caddy.flow` | flow | This server's part of the traffic map: requests in, how they ended, static files (access log) |  |
| `caddy.access` | logstream | The JSON access log, one readable line per request |  |
| `caddy.errors` | logstream | Caddy runtime log (everything that is not an access record) | default, prod, dev, tv |

## docker

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `docker.containers` | table | Containers with CPU and memory | prod, dev |
| `docker.logs` | logstream | Live output of the chosen container |  |

## flow

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `flow.map` | flow | Where traffic goes: clients, web server, application, databases, caches and queues, with rates and the share that fails |  |

## kafka

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `kafka.stats` | stat | Cluster id, brokers, topics, partitions, under-replicated partitions, groups and total lag | default, prod, dev, tv |
| `kafka.brokers` | table | Brokers: address, rack, controller, partitions led and held | dev, prod |
| `kafka.topics` | table | Topics: partitions, replication, messages kept, messages in per second, under-replicated | default, prod, dev, tv |
| `kafka.partitions` | table | Partitions of one topic: leader, replicas, in-sync replicas, offsets; pick the topic with [ ] (zoom) |  |
| `kafka.problems` | table | Partitions without a leader or with fewer in-sync replicas than replicas | prod |
| `kafka.groups` | table | Consumer groups: state, members, topics and total lag | default, prod, dev, tv |
| `kafka.lag` | table | The partitions with the biggest consumer lag | dev |
| `kafka.flow` | flow | Kafka's part of the traffic map: messages produced per second, consumer lag |  |
| `kafka.in` | sparkline | Messages produced per second (all topics) | default, prod, dev, tv |
| `kafka.out` | sparkline | Offsets committed per second by all groups (an estimate of the consume rate) |  |
| `kafka.lagtotal` | sparkline | Messages waiting for consumer groups, over time | default, prod, dev, tv |

## laravel

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `laravel.app` | stat | The app: environment, debug flag, version, packages, maintenance mode, queue and cache drivers, workers | default, dev, prod, tv |
| `laravel.flow` | flow | The app's part of the traffic map: which database, cache, queue and workers it uses (from .env), errors per minute |  |
| `laravel.log` | logstream | storage/logs: one line per entry, stack traces folded, exception class and location in front | default, dev, prod, tv |
| `laravel.exceptions` | table | Errors and warnings of the last hour grouped by message (ids and numbers folded), most frequent first | dev, prod |
| `laravel.levels` | stat | Entries per level over the last hour |  |
| `laravel.errors` | sparkline | Entries of level error or worse in the last minute | dev, prod |
| `laravel.queues` | table | Redis queues: ready, delayed and reserved jobs (QUEUE_CONNECTION=redis) | dev, prod |
| `laravel.queue` | sparkline | Ready jobs in all queues over time |  |
| `laravel.workers` | table | Running artisan queue:work, horizon, schedule:work, octane, reverb ... processes of this project | dev, prod |
| `laravel.failed` | table | The newest rows of the failed_jobs table: job, queue and the first line of the exception | dev, prod |
| `laravel.requests` | table | Laravel Telescope: the newest requests with method, URI, status and duration | dev |
| `laravel.queries` | table | Laravel Telescope: the newest queries folded by statement, most total time first | dev |
| `laravel.jobs` | table | Laravel Telescope: the newest queued jobs with their status | dev |
| `laravel.schedule` | table | The scheduled tasks read from app/Console/Kernel.php and routes/console.php; with Telescope also when each ran last | dev, prod |
| `laravel.migrations` | table | Migration files not yet run (database/migrations against the migrations table) | dev |
| `laravel.sessions` | stat | Active sessions, logged-in users and guests (SESSION_DRIVER=database) |  |
| `laravel.batches` | table | The newest job batches: progress, failures and state |  |
| `laravel.mail` | table | Laravel Telescope: the newest mails sent |  |

## litespeed

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `litespeed.requests` | table | Latest requests from the access log | default, prod, dev, tv |
| `litespeed.traffic` | sparkline | Requests per second from the access log | default, prod, dev, tv |
| `litespeed.bandwidth` | sparkline | Bytes sent per second from the access log |  |
| `litespeed.status` | stat | Status classes and timing over the last minute (access log) | default, prod, dev, tv |
| `litespeed.codes` | table | Exact status codes of the last 5 minutes |  |
| `litespeed.slowest` | table | Slowest requests of the last 5 minutes (needs %D in the log format) | dev |
| `litespeed.top` | table | Busiest paths of the last 5 minutes |  |
| `litespeed.clients` | table | Busiest client addresses of the last 5 minutes |  |
| `litespeed.flow` | flow | This server's part of the traffic map: requests in, how they ended, static files (access log) |  |
| `litespeed.access` | logstream | The access log, line by line |  |
| `litespeed.errors` | logstream | LiteSpeed error log | default, prod, dev, tv |

## logs

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `logs.stream` | logstream | Merged tail of application and system logs | default, prod, dev, tv |

## mongodb

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `mongodb.stats` | stat | Version and role, uptime, operations/s, connections, memory, WiredTiger cache, network, asserts, cursors | prod, dev |
| `mongodb.operations` | table | Operations executing now, longest first: user, namespace, plan, the command's shape without its values | prod, dev |
| `mongodb.flow` | flow | MongoDB's part of the traffic map: operations per second by kind, connections |  |
| `mongodb.ops` | sparkline | Operations per second over time | prod, dev |
| `mongodb.connections` | sparkline | Open connections over time |  |
| `mongodb.slow` | table | The profiler's latest operations (system.profile): time, plan, documents examined vs returned. Needs profiling on | prod, dev |
| `mongodb.databases` | table | Size on disk per database |  |
| `mongodb.collections` | table | Collections of one database by size: documents, data, storage, indexes (refreshed every minute) |  |
| `mongodb.replication` | stat | Replica set members, their state and lag, the oplog window; says so for a standalone |  |

## mysql

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `mysql.stats` | stat | Queries/s, threads, connections, slow queries, table cache | prod, dev |
| `mysql.queries` | table | What the server is executing right now, longest first | prod, dev |
| `mysql.history` | logstream | Statements as they finish: who, how long, rows, SQL. Scrolls; old ones drop off (performance_schema) | prod, dev |
| `mysql.flow` | flow | MySQL's part of the traffic map: statements per second, how many were slow, threads running |  |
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
| `nginx.flow` | flow | This server's part of the traffic map: requests in, how they ended, static files and where the rest is passed on (access log and nginx.conf) |  |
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
| `phpfpm.flow` | flow | This pool's part of the traffic map: requests per second and how busy the workers are |  |

## postgres

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `postgres.stats` | stat | Version, uptime, transactions/s, connections, cache hit rate, deadlocks, temp files | prod, dev |
| `postgres.queries` | table | Sessions executing a statement or idle in a transaction, longest first | prod, dev |
| `postgres.flow` | flow | PostgreSQL's part of the traffic map: transactions per second, rollbacks, busy connections |  |
| `postgres.tps` | sparkline | Commits plus rollbacks per second over time | prod, dev |
| `postgres.connections` | sparkline | Client connections over time |  |
| `postgres.locks` | table | Sessions waiting for a lock and who holds it | prod, dev |
| `postgres.statements` | table | Statements by total time since the statistics were reset (needs the pg_stat_statements extension) |  |
| `postgres.databases` | table | Size, connections, cache hit rate and rollbacks per database |  |
| `postgres.tables` | table | Tables of the connected database by size, with dead rows and sequential scans (refreshed every 15 s) |  |
| `postgres.replication` | stat | Primary or replica, replicas and their lag; says so when there is no replication |  |

## rabbitmq

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `rabbitmq.stats` | stat | Version, queues, connections, channels, consumers, ready and unacked messages, alarms | default, prod, dev, tv |
| `rabbitmq.messages` | sparkline | Messages in all queues (ready + unacked) over time | default, prod, dev, tv |
| `rabbitmq.ready` | sparkline | Messages ready to be delivered over time |  |
| `rabbitmq.unacked` | sparkline | Delivered but not yet acknowledged messages over time |  |
| `rabbitmq.flow` | flow | RabbitMQ's part of the traffic map: messages published per second, how many wait |  |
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

## redis

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `redis.stats` | stat | Version, role, uptime, clients, operations/s, hit rate, memory, keys, evictions | prod, dev |
| `redis.flow` | flow | Redis's part of the traffic map: commands per second, hits and misses |  |
| `redis.ops` | sparkline | Commands processed per second over time | prod, dev |
| `redis.memory` | sparkline | Memory used by the dataset and overhead over time (against maxmemory when set) | prod, dev |
| `redis.clients` | sparkline | Client connections over time |  |
| `redis.hitrate` | sparkline | Share of key lookups that found the key, over time |  |
| `redis.network` | sparkline | Bytes received plus sent per second |  |
| `redis.cpu` | sparkline | CPU used by the server (100% = one core) |  |
| `redis.keys` | table | Databases that hold keys: keys, keys with an expiry, average time to live | prod, dev |
| `redis.commands` | table | Commands by total time since the server started: calls, time per call, failures |  |
| `redis.slowlog` | logstream | Commands that exceeded slowlog-log-slower-than, newest last | prod, dev |
| `redis.clientlist` | table | Connected clients: address, name, age, idle time, last command |  |
| `redis.memory.info` | stat | Used, resident and peak memory, fragmentation, maxmemory and eviction policy |  |
| `redis.persistence` | stat | Last save, changes since, background save status, append-only file |  |
| `redis.replication` | stat | Role, replicas and their lag, or the link to the primary |  |
| `redis.channels` | table | Active channels and how many clients subscribe to each |  |
| `redis.publish` | sparkline | PUBLISH calls per second over time |  |
| `redis.messages` | logstream | Live messages on the patterns you choose with modules.redis.pubsub_patterns ("*" shows all); zoom to pick one channel |  |
| `redis.streams` | table | Streams: length, consumer groups, first and last entry |  |
| `redis.consumers` | table | Stream consumer groups: consumers, pending entries, lag, last delivered id |  |
| `redis.errors` | table | Error replies sent to clients by kind (since start) |  |

## supervisor

| Widget | Type | Shows | In presets |
|---|---|---|---|
| `supervisor.stats` | stat | Version, state and how many programs run, wait or failed | default, prod, dev, tv |
| `supervisor.processes` | table | Every program: state, pid, uptime, restarts seen, last error | default, prod, dev, tv |
| `supervisor.health` | gauge | Programs running out of all programs | dev |
| `supervisor.problems` | table | Programs that are not running as they should (FATAL, BACKOFF, EXITED unexpectedly) | prod |
| `supervisor.logs` | logstream | stdout and stderr of the programs, merged (modules.supervisor.log_programs narrows it) | dev |
| `supervisor.events` | logstream | supervisord's own log: spawned, exited, gave up, ... | default, prod, dev, tv |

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
| `system.cpu.top` | table | Processes by CPU (100% = one core), like top |  |
| `system.memory.top` | table | Resident memory per program, all its processes added up. Shared pages count once per process, so a pool of workers shows more than it really takes |  |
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
