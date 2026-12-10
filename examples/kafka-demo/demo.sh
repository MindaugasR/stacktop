#!/usr/bin/env bash
# A real Kafka broker with something going on, to look at in stacktop.
#
#   examples/kafka-demo/demo.sh up       start the broker and the load (needs Docker)
#   examples/kafka-demo/demo.sh status   what is running
#   examples/kafka-demo/demo.sh down     remove everything it made
#
# Then, from the repository root:
#   ./bin/stacktop diag --config examples/kafka-demo/stacktop.yaml     # every probe, pass or fail
#   ./bin/stacktop --config examples/kafka-demo/stacktop.yaml          # the dashboard
#
# The broker has a plain listener on 127.0.0.1:59092 and a SASL one on 59093
# (user stacktop / password stacktop, SCRAM-SHA-512; alice / pw for PLAIN).
# It only touches its own container (stacktop-kafka-demo). Set KAFKA_IMAGE to try another version.
set -euo pipefail

NAME=stacktop-kafka-demo
PLAIN=${KAFKA_PORT:-59092}
SASL=${KAFKA_SASL_PORT:-59093}
IMAGE=${KAFKA_IMAGE:-apache/kafka:4.3.1}
K=/opt/kafka/bin

bg() { docker exec -d "$NAME" sh -c "$1"; }

up() {
  if docker inspect "$NAME" >/dev/null 2>&1; then echo "already running: $NAME (use 'down' first)"; exit 1; fi
  docker run -d --name "$NAME" -p "127.0.0.1:$PLAIN:$PLAIN" -p "127.0.0.1:$SASL:$SASL" \
    -e KAFKA_NODE_ID=1 -e KAFKA_PROCESS_ROLES=broker,controller \
    -e KAFKA_LISTENERS="PLAINTEXT://:$PLAIN,SASL://:$SASL,CONTROLLER://:9094" \
    -e KAFKA_ADVERTISED_LISTENERS="PLAINTEXT://127.0.0.1:$PLAIN,SASL://127.0.0.1:$SASL" \
    -e KAFKA_LISTENER_SECURITY_PROTOCOL_MAP="PLAINTEXT:PLAINTEXT,SASL:SASL_PLAINTEXT,CONTROLLER:PLAINTEXT" \
    -e KAFKA_CONTROLLER_LISTENER_NAMES=CONTROLLER -e KAFKA_CONTROLLER_QUORUM_VOTERS=1@localhost:9094 \
    -e KAFKA_INTER_BROKER_LISTENER_NAME=PLAINTEXT \
    -e KAFKA_LISTENER_NAME_SASL_SASL_ENABLED_MECHANISMS=PLAIN,SCRAM-SHA-256,SCRAM-SHA-512 \
    -e KAFKA_LISTENER_NAME_SASL_PLAIN_SASL_JAAS_CONFIG='org.apache.kafka.common.security.plain.PlainLoginModule required user_alice="pw";' \
    -e KAFKA_LISTENER_NAME_SASL_SCRAM___SHA___256_SASL_JAAS_CONFIG='org.apache.kafka.common.security.scram.ScramLoginModule required;' \
    -e KAFKA_LISTENER_NAME_SASL_SCRAM___SHA___512_SASL_JAAS_CONFIG='org.apache.kafka.common.security.scram.ScramLoginModule required;' \
    -e KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1 -e KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR=1 \
    -e KAFKA_TRANSACTION_STATE_LOG_MIN_ISR=1 -e KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS=0 \
    "$IMAGE" >/dev/null
  printf 'waiting for the broker'
  until docker exec "$NAME" $K/kafka-topics.sh --bootstrap-server "127.0.0.1:$PLAIN" --list >/dev/null 2>&1; do printf .; sleep 2; done
  echo
  BS="--bootstrap-server 127.0.0.1:$PLAIN"
  for m in SCRAM-SHA-256 SCRAM-SHA-512; do
    docker exec "$NAME" $K/kafka-configs.sh $BS --alter --add-config "$m=[password=stacktop]" --entity-type users --entity-name stacktop >/dev/null
  done
  docker exec "$NAME" $K/kafka-topics.sh $BS --create --topic orders --partitions 3 >/dev/null
  docker exec "$NAME" $K/kafka-topics.sh $BS --create --topic emails --partitions 1 >/dev/null
  docker exec "$NAME" $K/kafka-topics.sh $BS --create --topic audit --partitions 2 >/dev/null
  # a producer: a few messages a second, with something that must never show up in stacktop
  bg "while true; do for i in 1 2 3 4 5; do echo \"order \$i secret@mail.lt\"; done | $K/kafka-console-producer.sh $BS --topic orders; sleep 1; done"
  bg "while true; do echo 'welcome secret@mail.lt' | $K/kafka-console-producer.sh $BS --topic emails; sleep 3; done"
  # a consumer group that keeps up, and one that fell behind and left (so it has lag)
  bg "$K/kafka-console-consumer.sh $BS --topic orders --group billing >/dev/null 2>&1"
  docker exec "$NAME" sh -c "$K/kafka-console-consumer.sh $BS --topic emails --group mailer --from-beginning --max-messages 1 --timeout-ms 20000 >/dev/null 2>&1 || true"
  cat <<MSG

Kafka is up on 127.0.0.1:$PLAIN (plain) and 127.0.0.1:$SASL (SASL) with load running.
  ./bin/stacktop diag --config examples/kafka-demo/stacktop.yaml
  ./bin/stacktop --config examples/kafka-demo/stacktop.yaml
MSG
}

case "${1:-}" in
  up) up ;;
  status) docker ps --filter "name=^$NAME\$" --format '{{.Names}}  {{.Image}}  {{.Status}}  {{.Ports}}' ;;
  down) docker rm -f "$NAME" >/dev/null 2>&1 && echo "removed $NAME" || echo "$NAME was not running" ;;
  *) sed -n '2,15p' "$0"; exit 2 ;;
esac
