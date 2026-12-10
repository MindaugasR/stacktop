# mongodb

MongoDB 4 and newer: what is running right now, throughput, connections, the
WiredTiger cache, the profiler's slow operations, the biggest collections and
the replica set. Read-only: it only runs commands that change nothing
(`serverStatus`, `$currentOp`, `listDatabases`, `collStats`, `replSetGetStatus`,
`profile: -1`, reads of `system.profile` and the oplog) and it never switches
the profiler or anything else on for you.

## Detection

A `mongod` / `mongos` process or a socket in `/tmp/mongodb-27017.sock` or
`/var/run/mongodb`. A server in a container or on another host is not seen from
here: set `host` or `uri` (below) and put the widgets on a page yourself, like
[examples/mongodb.yaml](../../examples/mongodb.yaml).

## Widgets

| ID | Type | Description | Presets |
|----|------|-------------|---------|
| `mongodb.stats` | stat | Version and role, uptime, operations/s by kind, connections, WiredTiger cache, memory, network, cursors, asserts, operations waiting for a lock | prod, dev |
| `mongodb.operations` | table | Operations running now, longest first: user, client, namespace, plan, the command's *shape*; >5 s warn, >30 s error, `COLLSCAN` warns | prod, dev |
| `mongodb.ops` | sparkline | Operations per second | prod, dev |
| `mongodb.slow` | table | The profiler's latest operations: time, plan, documents examined vs returned, user, command shape | prod, dev |
| `mongodb.connections` | sparkline | Open connections | - |
| `mongodb.databases` | table | Size on disk per database | zoom |
| `mongodb.collections` | table | Biggest collections of one database: documents, data, storage, indexes (refreshed every minute) | zoom |
| `mongodb.replication` | stat | Replica set members, state and lag, the oplog window; says so for a standalone | zoom |

Only widgets that are on screen cost commands. Driver heartbeats (the awaitable
`hello` every client keeps open) and stacktop's own session are left out of the
operations list.

## Logging in

```yaml
modules:
  mongodb:
    host: 127.0.0.1             # host, host:port, or a unix socket path
    port: 27017
    user: stacktop
    password_file: /home/you/.config/stacktop/mongo-password   # chmod 600; or password:
    auth_source: admin
    dbname: shop                # which database collections and the profiler are read from
    tls: false
    # uri: "mongodb://…"        # instead of the pieces above; "mongodb+srv://" works too
    # direct: true              # watch this one node (the default with host); false follows the set
    redact_literals: true       # default: values in commands are shown as ?
    interval: 2s
```

Without `host` or `uri` it tries `127.0.0.1:27017` without credentials. With
`host` it connects **to that node only**, not to whichever member is primary,
so you see the node you pointed at. `dbname` defaults to the biggest user
database.

Passwords never appear in messages or logs.

### A read-only user

```js
db.getSiblingDB('admin').createUser({
  user: 'stacktop', pwd: '…',
  roles: [
    { role: 'clusterMonitor', db: 'admin' },   // serverStatus, other users' operations, replica set status
    { role: 'read', db: 'shop' }               // collections and the profiler of that database
  ]
})
```

Without `clusterMonitor` stacktop still runs: it shows only its own session's
operations and says which role fixes it.

## What a command looks like on screen

Commands show their **shape**, not their values, unless you set
`redact_literals: false`:

    {find: orders, filter: {email: ?, age: {$gt: ?}}, limit: ?}

Keys and the collection name stay; every value, including every `$in` list, is
`?`. The same goes for `$match` and the other stages of a pipeline.

## Slow operations need the profiler

`mongodb.slow` reads `<dbname>.system.profile`. The profiler is off by default
and stacktop never switches it on, because it writes to the database. To record
operations slower than 100 ms:

```js
db.setProfilingLevel(1, { slowms: 100 })
```

The widget says so when it is off, and shows a `COLLSCAN` plan or a high
examined/returned ratio in yellow.

## Check it against your server: `stacktop diag`

```sh
stacktop diag
```

runs every command the widgets use and prints one line per probe: version,
role, and for each widget whether it works and, if not, why and what to do.
The report contains no data from the server, so it is safe to paste into an
issue.

## How this module is tested

Besides unit tests, `go test -tags integration ./modules/mongodb` starts real
servers (6.0, 7.0 and 8.0) in throwaway containers, loads data, a slow
collection scan and a profiler, and checks every widget with a monitoring user,
with a user that only has `read`, on a single-node replica set, and with a wrong
password. `examples/mongodb-demo/demo.sh up` starts one such server with
traffic (`MONGO_RS=1` for a replica set) so you can look at the dashboard
yourself.
