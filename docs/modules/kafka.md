# kafka

Detected when a `server.properties` exists (`/etc/kafka`, `/opt/kafka/config`,
`/opt/kafka/config/kraft`, ...) and a `java` process runs, or a `redpanda` process runs.
`listeners` / `advertised.listeners` give the broker address. stacktop speaks the Kafka
protocol itself (no client library, no extra packages) and only sends read-only requests:
Metadata (with topic auto-creation switched off), ListOffsets, ListGroups, FindCoordinator,
DescribeGroups and OffsetFetch. It never creates topics, commits offsets or joins a group.

Supported: PLAINTEXT and TLS listeners, Kafka 1.0+ through 4.x and Redpanda. **Not supported yet:**
SASL. If the broker only has SASL listeners, add a PLAINTEXT listener on `localhost` for monitoring.

| Widget | Type | Data |
|---|---|---|
| `kafka.stats` | stat | cluster id, brokers, topics, partitions, under-replicated and offline partitions, groups, total lag |
| `kafka.brokers` | table | brokers: address, rack, controller, partitions led and held |
| `kafka.topics` | table | topics, busiest first: partitions, replication factor, messages kept, in per second, under-replicated |
| `kafka.partitions` | table | partitions of one topic: leader, replicas, in-sync replicas, offsets; pick the topic with `[` `]` |
| `kafka.problems` | table | partitions without a leader or with fewer in-sync replicas than replicas |
| `kafka.groups` | table | consumer groups: state, members, topics, total lag |
| `kafka.lag` | table | the partitions with the biggest lag |
| `kafka.in` | sparkline | messages produced per second (all topics) |
| `kafka.out` | sparkline | offsets committed per second by all groups (an estimate of the consume rate) |
| `kafka.lagtotal` | sparkline | messages waiting for consumer groups |

*Messages* are `end offset - start offset`, so compacted or transactional topics show an upper
bound. A group with lag and no members (`Empty`) is red: nobody is consuming.

## Config (`modules.kafka`)

```yaml
modules:
  kafka:
    brokers: [127.0.0.1:9092]   # bootstrap addresses; the first reachable one is used
    tls: false
    insecure_skip_verify: false
    interval: 5s
    topics: ["orders*", "events"]   # only these (exact or a prefix with a trailing *); empty = all
    show_internal: false            # __consumer_offsets and friends
    limit: 30                       # rows in the tables
    group_limit: 50                 # consumer groups inspected
```

The addresses brokers **advertise** must be reachable from where stacktop runs. With a single
broker that is not the case (typical for Docker), stacktop falls back to the bootstrap address.
With several brokers, set `advertised.listeners` accordingly.

## Cost

Every interval: one Metadata request, one ListOffsets per partition leader (two for the topic
widgets), and per group a FindCoordinator, DescribeGroups and OffsetFetch. On big clusters narrow
it with `topics`, `group_limit` and a longer `interval`.
