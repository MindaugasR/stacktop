# supervisor

Detected when a process named `supervisord` runs or a `supervisord.conf` exists
(`/etc/supervisor/supervisord.conf`, `/etc/supervisord.conf`, ...). stacktop talks XML-RPC to
supervisord and only calls read-only methods (`getAllProcessInfo`, `getState`,
`getSupervisorVersion`, `getPID`). It never starts, stops or restarts anything.

The connection comes from the config: `[unix_http_server] file=` (preferred) or
`[inet_http_server] port=`, including files from `[include]`. If the HTTP server has a
username, the password is read from the same file, so you do not repeat it. A supervisord
without either section has its RPC interface off; add

```ini
[unix_http_server]
file=/var/run/supervisor.sock
chmod=0770
chown=root:adm
```

| Widget | Type | Data |
|---|---|---|
| `supervisor.stats` | stat | version, state, pid, programs per state, restarts seen |
| `supervisor.processes` | table | every program: state, pid, uptime, restarts seen, last error |
| `supervisor.health` | gauge | programs running out of all programs |
| `supervisor.problems` | table | FATAL, BACKOFF, UNKNOWN and EXITED with a non-zero status |
| `supervisor.logs` | logstream | stdout and stderr files of the programs, merged |
| `supervisor.events` | logstream | supervisord's own log (spawned, exited, gave up, ...) |

*Restarts seen* counts pid changes while stacktop is running; supervisord does not keep such a
counter.

`supervisor.logs` follows the log file each program reports (`stdout_logfile`,
`stderr_logfile`), up to 30 files. Programs with `redirect_stderr`, `NONE` or `syslog` have
no file to follow. Narrow it with `log_programs`.

## Config (`modules.supervisor`)

```yaml
modules:
  supervisor:
    url: auto                 # unix:///var/run/supervisor.sock, or http://127.0.0.1:9001
    username: ""              # only if the HTTP server needs it
    password: ""              # empty: read from supervisord.conf, or use password_file
    password_file: ""
    config: auto              # supervisord.conf to read the password from (detected)
    interval: 2s
    supervisord_log: auto     # /var/log/supervisor/supervisord.log
    log_programs: []          # follow only these programs (names or group:name)
```

## Permissions

The socket is usually `root`-owned with mode `0700`; stacktop shows a hint when it is refused.
Set `chmod`/`chown` in `[unix_http_server]` (as above) or run stacktop as that group. Log files
need to be readable as well.
