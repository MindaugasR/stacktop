# mysql

MySQL and MariaDB: server counters, the statements running right now, the slow
query log and the statements that cost the most. Read-only: it never writes and
never enables logging on the server.

## Detection

A `mysqld` / `mariadbd` process or a socket in one of the usual places
(`/var/run/mysqld/mysqld.sock`, `/run/mysqld/mysqld.sock`, `/tmp/mysql.sock`).
A server inside a container is not seen from the host: set `host` (below) and
put the widgets on a page yourself.

## Widgets

| ID | Type | Description | Presets |
|----|------|-------------|---------|
| `mysql.stats` | stat | Version, uptime, queries/s, threads vs `max_connections`, connections, slow queries, table cache | prod, dev |
| `mysql.queries` | table | Running statements (`information_schema.PROCESSLIST`, no sleeping connections), longest first; >5 s warn, >30 s error | prod, dev |
| `mysql.qps` | sparkline | Statements per second | prod, dev |
| `mysql.history` | logstream | Statements as they finish: user@schema, duration, rows sent/examined, SQL, errors in red. Scrolls, old lines drop off | prod, dev |
| `mysql.slow` | logstream | Slow queries: time, user@schema, rows sent/examined, SQL | prod, dev |
| `mysql.errors` | logstream | Server error log | prod, dev |
| `mysql.threads` | sparkline | Running threads | - |
| `mysql.traffic` | sparkline | Bytes received + sent per second | - |
| `mysql.memory` | sparkline | Resident memory of `mysqld`; when it runs elsewhere, the memory the server accounts for (`performance_schema`) | - |
| `mysql.cpu` | sparkline | CPU of `mysqld` (100% = one core). Only when `mysqld` runs on this machine | - |
| `mysql.innodb` | stat | Buffer pool size/fill/dirty, hit rate, row operations/s, disk i/o, row locks, deadlocks | - |
| `mysql.commands` | stat | select/insert/update/delete/transactions per second, full scans, joins without index, temp tables, sorts | - |
| `mysql.locks` | table | Transactions waiting for a row lock, and the one blocking them (with both queries) | zoom |
| `mysql.replication` | stat | Replica threads, lag, last error; "not a replica" otherwise | - |
| `mysql.sizes` | table | Biggest tables by data + index (refreshed every minute) | - |
| `mysql.digest` | table | Statements by total time since server start (`performance_schema`, refreshed every 10 s) | zoom |

Only widgets that are on screen cost queries.

## Logging in

In this order: `dsn` in the config; else `user`/`password`/`socket`/`host` from
the config over `~/.my.cnf` (`[client]` section); else the current Linux user
over the detected socket.

```yaml
modules:
  mysql:
    user: stacktop
    password: "…"          # or keep it in ~/.my.cnf under [client]
    socket: /var/run/mysqld/mysqld.sock
    # host: 127.0.0.1:3306 # instead of socket, e.g. for a container
    redact_literals: true  # default: 'quoted strings' in SQL are shown as '?'
    interval: 2s
    history_interval: 2s   # how often finished statements are fetched (default: interval)
    history_min: 0s        # hide statements faster than this, e.g. 10ms
```

Passwords are never shown in messages or logs.

### A read-only user

```sql
CREATE USER 'stacktop'@'localhost' IDENTIFIED BY '…';
GRANT PROCESS, REPLICATION CLIENT ON *.* TO 'stacktop'@'localhost';  -- all queries, lock waits, replica status
GRANT SELECT ON performance_schema.* TO 'stacktop'@'localhost';       -- top statements, error log, lock waits, memory
GRANT SELECT ON mysql.slow_log TO 'stacktop'@'localhost';             -- only if log_output includes TABLE
-- table sizes list only tables the user may see; grant per schema if you want them:
-- GRANT SELECT ON shop.* TO 'stacktop'@'localhost';
```

Each widget says which privilege it misses.

## Slow query log and error log

Both come from the **file** when stacktop can open it, else from **SQL tables**,
which also works when the server runs in a container or on another host:

- slow queries: `mysql.slow_log`, available when `log_output` includes `TABLE`
  (`SET GLOBAL log_output = 'TABLE,FILE';`). The log itself must be on:
  `SET GLOBAL slow_query_log = 'ON'; SET GLOBAL long_query_time = 1;`
- error log: `performance_schema.error_log` (MySQL 8.0.22+) when `log_error`
  is `stderr` or unreadable. MariaDB needs a readable file.

Quoted strings in SQL are replaced by `'?'` unless `redact_literals: false`.
Never turn on `general_log` in production for this.

## Query history

`mysql.history` reads `performance_schema.events_statements_history`: the last
~10 statements each connection finished. It changes nothing on the server, but:

- the consumer must be on (it is by default in MySQL 8.0). If it is off the
  widget says so and shows the one `UPDATE performance_schema.setup_consumers`
  that turns it on;
- the first poll shows what finished just before stacktop looked (times are
  approximate); afterwards each statement is shown once, at the time stacktop
  noticed it;
- a connection that finishes more than ~10 statements between two polls loses
  some. On a very busy server use a shorter `history_interval` or a
  `history_min` to keep only the slow ones;
- stacktop's own connection names itself (`program_name=stacktop`) and is left
  out. With a custom `dsn` that name is not set.

`mysql.queries` shows what is running *now*; long statements are visible there
while they run and in the history when they finish.

## Long statements

On the dashboard a log row is one line: the time and user stay where they are
and the SQL is cut with `…`. **Zoom the widget** (focus it with `tab`, press
`enter`) and every log entry is wrapped over several rows (up to 15), the text
indented under the time, so the whole statement is readable. This applies to
every module's log widgets. Limits: lines keep up to 2000 characters of SQL;
the statement history comes from `performance_schema`, which itself cuts
statements at `performance_schema_max_sql_text_length` (1024 by default; raise
it in `my.cnf` and restart if you need more). The slow log file has the full text.

## Check it against your server: `stacktop diag`

```sh
stacktop diag
```

runs every query the widgets use against the live server and prints one line
per probe: the version, the settings that matter, and for each widget whether
it works and, if not, which privilege it misses. The report contains no data
from the server (no rows, statements or passwords), so it is safe to paste into
an issue.

## How this module is tested

Besides unit tests, `go test -tags integration ./modules/mysql` starts real
servers (MySQL 8.4 and Percona Server 8.0) in throwaway containers, loads data,
a lock wait and slow statements, and checks every widget as a monitoring user,
as a user without `PROCESS`, and with a wrong password.
`examples/mysql-demo/demo.sh up` starts one such server with traffic so you
can look at the dashboard yourself.
