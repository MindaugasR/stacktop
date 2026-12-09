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
| `mysql.stats` | stat | Version, uptime, queries/s, threads vs `max_connections`, connections, slow queries, buffer pool hit rate, tmp tables on disk, row lock waits | prod, dev |
| `mysql.queries` | table | `information_schema.PROCESSLIST` without sleeping connections, longest first; >5 s warn, >30 s error | prod, dev |
| `mysql.qps` | sparkline | Statements per second over time | prod, dev |
| `mysql.threads` | sparkline | Running threads over time | - |
| `mysql.slow` | logstream | The slow query log: time, user@schema, rows sent/examined, SQL | dev |
| `mysql.digest` | table | Statements by total time since start, from `performance_schema` (refreshed every 10 s) | zoom |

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
```

Passwords are never shown in messages or logs.

### A read-only user

```sql
CREATE USER 'stacktop'@'localhost' IDENTIFIED BY '…';
GRANT PROCESS ON *.* TO 'stacktop'@'localhost';                  -- see every user's queries
GRANT SELECT ON performance_schema.* TO 'stacktop'@'localhost';  -- top statements
```

Without `PROCESS` the query list shows only the stacktop user's own threads.

## Slow log

Shown only when the server has `slow_query_log = ON` and logs to a **file**
(`log_output = FILE`) that your user can read; otherwise the widget says what to
change. Quoted strings in the SQL are replaced by `'?'` unless
`redact_literals: false`. Never turn on `general_log` in production for this.
