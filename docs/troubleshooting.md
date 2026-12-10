# Troubleshooting

Start with:

    stacktop doctor

It prints what each module found, which files are readable and what to change. It never prints
passwords, so its output is safe to paste into a bug report.

A widget is empty, or a module is red? `doctor` only says what was found on this machine. To check
a running service, use:

    stacktop diag

It connects with the same configuration the module would use, runs every query its widgets rely on and
prints one line per probe: what works, and for what does not, the cause (a missing extension, a missing
privilege, an older version) and the fix. Like `doctor` it carries no data from the service, only
versions, settings and error codes. Today `postgres`, `mongodb`, `mysql`, `redis` and `kafka` support it; other modules are added as they get
the same treatment.

Inside the dashboard, `?` shows the same module list with each module's current state, and `:modules`
shows it as an overlay.

## A module is "not found"

Detection looks at processes, sockets and well-known config files **on this machine**. Something
inside a container is not seen. Tell stacktop where it is under `modules:`; widgets you list in
your own `pages` still show: [MySQL in Docker](../examples/mysql-in-docker.yaml),
[nginx in Docker](../examples/nginx-in-docker.yaml).

## "no permission" on a log

Logs are usually readable by the `adm` group:

    sudo usermod -aG adm $USER     # then log out and in

## nginx shows no durations (`ms` is 0 or missing)

The default `combined` log format has no timing. Add `$request_time` to `log_format`
([nginx](modules/nginx.md)).

## nginx in Docker or Kubernetes shows nothing ("waiting for data")

`stacktop doctor` says `not a regular file -> /dev/stdout` when this is the case: the image links
`/var/log/nginx/access.log` to the container's stdout, and stacktop cannot read another process's stdout.

Keep the stdout log (`kubectl logs` still works) and write a second copy to a file. In the
`http` or `server` block of nginx.conf:

    access_log /var/log/nginx/access.log main;            # as before (stdout)
    access_log /var/log/nginx/access-file.log main;       # new: a real file

then `nginx -s reload` and point stacktop at the file:

    modules:
      nginx:
        access_log: /var/log/nginx/access-file.log

Do the same for `error_log` if you want the errors panel (`error_log /var/log/nginx/error-file.log warn;`
in the main context). Rotate or truncate these files, or they grow without limit inside the container.

The official image writes its logs to stdout, which cannot be read. Mount a folder for
`/var/log/nginx` and point `modules.nginx.access_log` at it:
[example](../examples/nginx-in-docker.yaml).

## php-fpm has no worker data

Enable the status page in the pool: `pm.status_path = /status`, reload php-fpm
([php-fpm](modules/phpfpm.md)). For slow requests also set `request_slowlog_timeout` and `slowlog`.

## MySQL: access denied or nothing shown

stacktop needs its own read-only user, created with the statements in [mysql](modules/mysql.md). From a
container host, connect to the published port with `host: 127.0.0.1:3306` and a user allowed from
that address (`'stacktop'@'%'`). Keep the password in a `chmod 600` file referenced with `cnf:`.

## MySQL history is empty

The statement history is off in `performance_schema`. The panel says so and prints the one statement
that turns it on; it only changes what the server keeps in memory.

## Docker: permission denied

The user must be in the `docker` group, or the socket must be readable. Check with
`stacktop doctor`, which tries to connect.

## "unknown key" when starting

Config files are checked strictly, so a typo is reported with the file name instead of being
ignored. The message names the key; compare with the [configuration reference](configuration.md).

## The screen looks garbled

Use a terminal with true-colour and Unicode box drawing (any current one), and a font that has
block characters. `NO_COLOR=1` turns colours off. Try `:theme light` on a light background.

## It uses too much CPU

Lower the redraw rate and collect less often:

```yaml
ui:
  max_fps: 2
modules:
  mysql: { interval: 5s }
  system: { intervals: { cpu: 2s, network: 2s } }
```

`--preset prod` is the cheapest layout.

## Something else

Open an issue at https://github.com/MindaugasR/stacktop/issues and paste `stacktop doctor`.
