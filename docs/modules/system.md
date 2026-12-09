# system

Always active. Reads `/proc` and `statfs` directly; no root, no processes spawned.

| Widget | Type | Data |
|---|---|---|
| `system.cpu` | gauge | busy share from `/proc/stat` deltas |
| `system.memory` | gauge | `MemTotal - MemAvailable` from `/proc/meminfo` |
| `system.disk` | gauge | `statfs` of `disk_path` (default `/`) |
| `system.network` | sparkline | rx+tx bytes/s over physical interfaces (loopback, veth, docker, bridges excluded) |
| `system.processes` | table | top processes by CPU from `/proc/[pid]/stat` |

## Config (`modules.system`)

```yaml
modules:
  system:
    disk_path: /
    intervals: { cpu: 1s, network: 1s, memory: 2s, disk: 10s, processes: 3s }   # minimum 200ms
```

Not yet exposed: disk I/O rates (`/proc/diskstats` is parsed, but no widget uses it).
