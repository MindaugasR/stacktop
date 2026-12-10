# postgres

PostgreSQL 13 and newer: what the sessions run right now, throughput, cache hit
rate, lock waits, the statements that cost the most, table bloat hints and
replication. Read-only: the session it opens is `default_transaction_read_only`,
has a statement timeout of 5 s and is named `stacktop` in `pg_stat_activity`.

## Detection

A `postgres` process or a socket in `/var/run/postgresql`, `/run/postgresql` or
`/tmp`. A server in a container or on another host is not seen from here: set
`host` (below) and put the widgets on a page yourself, like
[examples/postgres.yaml](../../examples/postgres.yaml).

## Widgets

| ID | Type | Description | Presets |
|----|------|-------------|---------|
| `postgres.stats` | stat | Version, uptime, transactions/s and rollbacks, cache hit rate, deadlocks, temp files, connections vs `max_connections`, sessions idle in a transaction | prod, dev |
| `postgres.queries` | table | Sessions running a statement or idle in a transaction, longest first, with the wait event; >5 s warn, >60 s error (idle in transaction: >5 s / >30 s) | prod, dev |
| `postgres.tps` | sparkline | Commits plus rollbacks per second | prod, dev |
| `postgres.locks` | table | Sessions waiting for a lock, who holds it, both statements | prod, dev |
| `postgres.connections` | sparkline | Client connections | - |
| `postgres.statements` | table | Statements by total time (`pg_stat_statements`, refreshed every 15 s) | zoom |
| `postgres.databases` | table | Size, connections, cache hit rate, rollback share, deadlocks and temp bytes per database | zoom |
| `postgres.tables` | table | Biggest tables of the connected database: dead rows, sequential vs index scans, last vacuum (every 15 s) | zoom |
| `postgres.replication` | stat | Primary or replica, replica lag, replicas and how far behind they are | zoom |

Only widgets that are on screen cost queries.

## Logging in

Whatever the config leaves out is left to what `psql` would use: the `PG*`
environment variables, `~/.pgpass` and the default socket. So on the server a
plain `postgres` user over the socket needs no configuration at all.

```yaml
modules:
  postgres:
    host: 127.0.0.1            # a host, or a directory for a unix socket
    port: 5432
    user: stacktop
    password_file: /home/you/.config/stacktop/pg-password   # chmod 600; or password:, or ~/.pgpass
    dbname: shop               # which database table sizes and pg_stat_statements are read from
    sslmode: prefer
    # dsn: "host=… user=… dbname=…"   # instead of the pieces above
    redact_literals: true      # default: 'quoted strings' in SQL are shown as '?'
    show_idle: false           # true: also list idle sessions
    statements: 15             # rows of top statements
    interval: 2s
```

Passwords never appear in messages or logs.

### A read-only role

```sql
CREATE ROLE stacktop LOGIN PASSWORD '…';
GRANT pg_monitor TO stacktop;   -- sessions and statements of all roles, lock waits, replication, pg_stat_statements
```

`pg_monitor` is read-only and exists since PostgreSQL 10. Without it stacktop
still runs: it counts the other roles' sessions, says their statements are
hidden and tells you which grant fixes it.

### Top statements

`postgres.statements` needs the `pg_stat_statements` extension, which is not
on by default:

1. in `postgresql.conf`: `shared_preload_libraries = 'pg_stat_statements'` and restart,
2. in the database you look at: `CREATE EXTENSION pg_stat_statements;`
3. point `dbname` at that database.

The widget says which of these is missing. Statements the server normalises
show `$1`; utility statements such as `CREATE ROLE … PASSWORD '…'` keep their
literals, which stacktop replaces with `'?'` unless `redact_literals: false`.

## Check it against your server: `stacktop diag`

```sh
stacktop diag
```

runs every query the widgets use against the live server and prints one line
per probe: the version, the settings that matter, and for each widget whether
it works and, if not, why and what to do. The report contains no data from the
server (no rows, statements or passwords), so it is safe to paste into an issue.

## How this module is tested

Besides unit tests, `go test -tags integration ./modules/postgres` starts real
servers (13, 15, 17 and 18) in throwaway containers, loads data, locks and
slow statements, and checks every widget as a superuser, as a role without
`pg_monitor`, in a database without the extension, and with a wrong password.
`examples/postgres-demo/demo.sh up` starts one such server with traffic so you
can look at the dashboard yourself.
