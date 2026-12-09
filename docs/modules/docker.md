# docker

Detected when `/var/run/docker.sock` (or `/run/docker.sock`) exists. Talks to the Docker Engine HTTP API over that unix socket; no SDK, no `docker` binary, read-only.

> **Permissions.** Reading the socket requires the `docker` group, which is effectively root on the machine. stacktop only issues `GET` requests, but you decide whether the account running it should have that access. Without it the module shows a warning with this hint instead of failing.

| Widget | Type | Data |
|---|---|---|
| `docker.containers` | table | name, image, status, CPU%, memory (working set), memory% from `/containers/json` and one-shot `/containers/{id}/stats` |
| `docker.logs` | log | live output of one container (zoom only) |

CPU% is computed like `docker stats` (100% is one core) from the difference between two readings. Stats are fetched for running containers only, at most 30 per poll, four at a time. Rows are sorted running first, then by displayed CPU, then name. Unhealthy and restarting containers are marked as errors; a non-zero exit is a warning.

## Zoom

`enter` on `docker.containers` shows the log of one container below the table. Controls:

| Key | |
|---|---|
| `[` `]` | choose the container whose log is shown (default: the first row) |
| `a` | include stopped containers in the table |

The log stream only opens while it is visible, starts with the last 200 lines, and survives restarts of the container.

## Config (`modules.docker`)

```yaml
modules:
  docker:
    socket: /var/run/docker.sock   # also read from DOCKER_HOST=unix://...
    interval: 3s                   # minimum 500ms
    show_stopped: false
```
