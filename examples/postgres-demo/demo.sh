#!/usr/bin/env bash
# A real PostgreSQL with something going on, to look at in stacktop.
#
#   examples/postgres-demo/demo.sh up       start the server and the load (needs Docker)
#   examples/postgres-demo/demo.sh status   what is running
#   examples/postgres-demo/demo.sh down     remove everything it made
#
# Then, from the repository root:
#   ./bin/stacktop diag --config examples/postgres-demo/stacktop.yaml     # every probe, pass or fail
#   ./bin/stacktop --config examples/postgres-demo/stacktop.yaml          # the dashboard
#
# It only touches its own container (stacktop-pg-demo) and the loopback port
# 55432. Set PG_IMAGE to try another version, e.g. PG_IMAGE=postgres:13-alpine.
set -euo pipefail

NAME=stacktop-pg-demo
PORT=${PG_PORT:-55432}
IMAGE=${PG_IMAGE:-postgres:17-alpine}

psql_admin() { docker exec -i "$NAME" psql -q -U postgres -d "${DB:-shop}" -v ON_ERROR_STOP=1 "$@"; }

up() {
  if docker inspect "$NAME" >/dev/null 2>&1; then echo "already running: $NAME (use 'down' first)"; exit 1; fi
  docker run -d --name "$NAME" -p "127.0.0.1:$PORT:5432" -e POSTGRES_PASSWORD=postgres "$IMAGE" \
    -c shared_preload_libraries=pg_stat_statements -c track_activity_query_size=2048 \
    -c log_min_duration_statement=500 >/dev/null
  printf 'waiting for the server'
  until docker exec "$NAME" pg_isready -q -h 127.0.0.1 -U postgres 2>/dev/null; do printf .; sleep 1; done
  sleep 2 # the entrypoint restarts the server once after initdb
  echo
  DB=postgres psql_admin -c "CREATE DATABASE shop" >/dev/null
  psql_admin <<'SQL'
CREATE EXTENSION pg_stat_statements;
-- the read-only login stacktop should use: see docs/modules/postgres.md
CREATE ROLE stacktop LOGIN PASSWORD 'stacktop';
GRANT pg_monitor TO stacktop;
-- an application role, so there are statements of "other users" to see
CREATE ROLE shop LOGIN PASSWORD 'shop';
CREATE TABLE customers AS SELECT g AS id, 'user' || g || '@example.com' AS email, md5(g::text) AS token FROM generate_series(1, 200000) g;
CREATE TABLE orders AS SELECT g AS id, 1 + g % 200000 AS customer_id, now() - (g || ' minutes')::interval AS created_at, (random() * 500)::numeric(8,2) AS total FROM generate_series(1, 600000) g;
CREATE TABLE stock AS SELECT g AS sku, 100 AS qty FROM generate_series(1, 1000) g;
ALTER TABLE customers ADD PRIMARY KEY (id);
ALTER TABLE orders ADD PRIMARY KEY (id);
ALTER TABLE stock ADD PRIMARY KEY (sku);
DELETE FROM orders WHERE id % 4 = 0;   -- dead rows, for the "biggest tables" widget
GRANT ALL ON ALL TABLES IN SCHEMA public TO shop;
SQL
  docker exec "$NAME" pgbench -q -i -s 5 -U postgres shop >/dev/null 2>&1 || true
  load
  cat <<MSG

PostgreSQL is up on 127.0.0.1:$PORT with load running.
  ./bin/stacktop diag --config examples/postgres-demo/stacktop.yaml
  ./bin/stacktop --config examples/postgres-demo/stacktop.yaml
MSG
}

load() {
  # steady traffic: pgbench, 4 clients, no end until 'down'
  docker exec -d "$NAME" pgbench -U postgres -c 4 -j 2 -T 86400 -P 0 shop
  # a slow statement now and then, and one with a literal that must not show
  docker exec -d "$NAME" sh -c 'while true; do psql -q -U shop -d shop -c "SELECT pg_sleep(8), count(*) FROM customers WHERE email = '"'"'user42@example.com'"'"'" >/dev/null; sleep 4; done'
  # a heavy scan that shows up in "top statements"
  docker exec -d "$NAME" sh -c 'while true; do psql -q -U shop -d shop -c "SELECT c.id, sum(o.total) FROM customers c JOIN orders o ON o.customer_id = c.id GROUP BY c.id ORDER BY 2 DESC LIMIT 10" >/dev/null; sleep 6; done'
  # a lock: one session sits in a transaction holding a row, another waits for it, for 25 s at a time
  docker exec -d "$NAME" sh -c 'while true; do (psql -q -U shop -d shop -c "BEGIN; UPDATE stock SET qty = qty - 1 WHERE sku = 1; SELECT pg_sleep(25); COMMIT;" >/dev/null &) ; sleep 3; psql -q -U shop -d shop -c "UPDATE stock SET qty = qty + 1 WHERE sku = 1" >/dev/null; sleep 5; done'
  # a session left idle in a transaction
  docker exec -d "$NAME" sh -c 'while true; do psql -q -U shop -d shop -c "BEGIN; SELECT 1 FROM stock WHERE sku = 2 FOR UPDATE;" -c "\\! sleep 40" >/dev/null; done'
}

case "${1:-}" in
  up) up ;;
  status) docker ps --filter "name=^$NAME\$" --format '{{.Names}}  {{.Image}}  {{.Status}}  {{.Ports}}' ;;
  down) docker rm -f "$NAME" >/dev/null 2>&1 && echo "removed $NAME" || echo "$NAME was not running" ;;
  *) sed -n '2,12p' "$0"; exit 2 ;;
esac
