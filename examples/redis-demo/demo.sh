#!/usr/bin/env bash
# A real Redis with something going on, to look at in stacktop.
#
#   examples/redis-demo/demo.sh up       start the server and the load (needs Docker)
#   examples/redis-demo/demo.sh status   what is running
#   examples/redis-demo/demo.sh down     remove everything it made
#
# Then, from the repository root:
#   ./bin/stacktop diag --config examples/redis-demo/stacktop.yaml     # every probe, pass or fail
#   ./bin/stacktop --config examples/redis-demo/stacktop.yaml          # the dashboard
#
# It only touches its own container (stacktop-redis-demo) and the loopback port
# 56379. Set REDIS_IMAGE to try another version, e.g. REDIS_IMAGE=redis:5-bullseye.
set -euo pipefail

NAME=stacktop-redis-demo
PORT=${REDIS_PORT:-56379}
IMAGE=${REDIS_IMAGE:-redis:7-alpine}

cli() { docker exec -i "$NAME" redis-cli -a demo --no-auth-warning "$@"; }
bg() { docker exec -d "$NAME" sh -c "$1"; }

up() {
  if docker inspect "$NAME" >/dev/null 2>&1; then echo "already running: $NAME (use 'down' first)"; exit 1; fi
  docker run -d --name "$NAME" -p "127.0.0.1:$PORT:6379" "$IMAGE" \
    redis-server --requirepass demo --slowlog-log-slower-than 1000 >/dev/null
  printf 'waiting for the server'
  until cli ping 2>/dev/null | grep -q PONG; do printf .; sleep 0.5; done
  echo
  cli XADD orders '*' sku 1 buyer user1@example.com >/dev/null
  cli XGROUP CREATE orders workers 0 >/dev/null
  cli XREADGROUP GROUP workers w1 COUNT 1 STREAMS orders '>' >/dev/null
  # steady traffic: sets and gets (some of the gets miss)
  bg "redis-benchmark -a demo -q -c 4 -n 100000000 -r 20000 -t set,get >/dev/null 2>&1"
  # a slow command now and then (shows up in the slow log), with a value that must not show
  bg "while true; do redis-cli -a demo --no-auth-warning EVAL \"for i=1,300000 do redis.call('SET','tmp:'..i,'secret@mail.lt','EX',30) end return 1\" 0 >/dev/null; sleep 6; done"
  # a subscriber and a publisher
  bg "redis-cli -a demo --no-auth-warning SUBSCRIBE events >/dev/null"
  bg "while true; do redis-cli -a demo --no-auth-warning PUBLISH events '{\"order\":1}' >/dev/null; sleep 1; done"
  # a stream producer
  bg "while true; do redis-cli -a demo --no-auth-warning XADD orders '*' sku 2 buyer user2@example.com >/dev/null; sleep 2; done"
  # an error reply now and then
  bg "while true; do redis-cli -a demo --no-auth-warning LPUSH tmp:x 1 >/dev/null; redis-cli -a demo --no-auth-warning GET tmp:x >/dev/null; sleep 3; done"
  cat <<MSG

Redis is up on 127.0.0.1:$PORT (password: demo) with load running.
  ./bin/stacktop diag --config examples/redis-demo/stacktop.yaml
  ./bin/stacktop --config examples/redis-demo/stacktop.yaml
MSG
}

case "${1:-}" in
  up) up ;;
  status) docker ps --filter "name=^$NAME\$" --format '{{.Names}}  {{.Image}}  {{.Status}}  {{.Ports}}' ;;
  down) docker rm -f "$NAME" >/dev/null 2>&1 && echo "removed $NAME" || echo "$NAME was not running" ;;
  *) sed -n '2,12p' "$0"; exit 2 ;;
esac
