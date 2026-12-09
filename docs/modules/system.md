# system

Always active. Reads `/proc` and `statfs` directly; no root, no processes spawned.

| Widget | Type | Data |
|---|---|---|
| `system.cpu` | gauge | busy share from `/proc/stat` deltas |
| `system.memory` | gauge | `MemTotal - MemAvailable` from `/proc/meminfo` |
| `system.disk` | gauge | `statfs` of `disk_path` (default `/`) |
| `system.network` | sparkline | rx+tx bytes/s over physical interfaces (loopback, veth, docker, bridges excluded) |
| `system.processes` | table | top processes by CPU from `/proc/[pid]/stat` |

## Details on zoom

Press `enter` on a widget to zoom it. Widgets that have a detail view show it below the zoomed widget (side by side on terminals of 100+ columns). Detail widgets are only collected while zoomed, so they cost nothing the rest of the time. `tab` / `shift+tab` move to the next widget and its details; `esc` goes back.

| Zoomed widget | Detail widget | Type | Shows |
|---|---|---|---|
| `system.cpu` | `system.cpu.info` | stat | model, logical cores, clock, load average, uptime, user/system/iowait/steal/nice/irq/idle split |
| `system.cpu` | `system.cpu.cores` | table | utilization and clock (MHz) per logical CPU |
| `system.memory` | `system.memory.info` | stat | total, used, available, free, buffers, cached, swap |
| `system.disk` | `system.disk.mounts` | table | every real mounted filesystem: device, type, size, used, available, use% |
| `system.disk` | `system.disk.io` | table | read/write bytes per second, IOPS and busy% per block device (partitions, loop and zram hidden) |
| `system.network` | `system.network.ifaces` | table | per interface (including loopback and virtual): rates, totals, errors |
| `system.network` | `system.network.top` | table | busiest TCP connections: interface, direction, ports, bytes per second and totals |
| `system.network` | `system.network.conns` | log | TCP connections opening and closing, with direction and interface (see below) |

### Network: pick an interface, watch connections

While `system.network` is zoomed, a bar under it lists the interfaces (`all` plus every interface the kernel has, real ones first). `[` and `]` step through them. The choice applies to the throughput graph (the counters of that interface only, including `lo` and virtual ones, which `all` leaves out), marks the row in the interface table with `▸`, and filters the connection log.

The connection log is built from `/proc/net/tcp` and `/proc/net/tcp6`, sampled once a second (the `network` interval), no root needed. The busiest-connections table and the totals on a closing line use the kernel's `sock_diag` netlink interface, the same data `ss -i` prints (read directly, nothing is spawned; TCP needs no privileges):

```
14:18:01 eth0  ↓ in   203.0.113.7:51322 → :443        ESTABLISHED
14:18:01 eth1  ↑ out  :48210 → 10.0.0.9:3306          ESTABLISHED
14:18:09 eth0  ✕ closed ↓ 203.0.113.7:51322 → :443  after 8s  ↓250K ↑1.5K
```

- **Direction.** `↓ in` is a connection accepted by one of this host's listening sockets; `↑ out` is one this host opened.
- **Interface.** The connection belongs to the interface that owns its local address (`lo` for loopback, `?` if no interface has it).
- **Limits.** Connections shorter than the sampling interval can be missed. Only this host's own sockets are visible: connections inside containers (their own network namespace) and forwarded traffic are not, though their bytes still show in the interface rates. Payloads are not available without root and packet capture. Connections already open when stacktop starts are listed once, marked `already open`. The log keeps the last 500 events per session.
- **Bytes.** `↓` is what this host received on the connection, `↑` what it sent (and the peer acknowledged). Counters need Linux 4.1 or newer; on older kernels the table reports that and the log simply has no totals. The query only runs while the network widget is zoomed.
- **Not included yet.** Process names (finding the owner of a socket means walking `/proc/*/fd` and is not free; it would be an opt-in setting) and UDP.

Pseudo filesystems (proc, tmpfs, overlay, snap mounts, ...) are not listed under mounts. A mount that does not answer `statfs` within 750 ms (a dead NFS server, say) shows `n/a` instead of freezing the view. Rate columns need two samples, so they appear about a second after zooming.

Detail widgets use the same `intervals` key as their parent (`cpu`, `memory`, `disk`, `network`).

## Config (`modules.system`)

```yaml
modules:
  system:
    disk_path: /
    intervals: { cpu: 1s, network: 1s, memory: 2s, disk: 10s, processes: 3s }   # minimum 200ms
```

