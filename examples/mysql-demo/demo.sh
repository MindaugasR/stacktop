#!/usr/bin/env bash
# A real MySQL with something going on, to look at in stacktop.
#
#   examples/mysql-demo/demo.sh up       start the server and the load (needs Docker)
#   examples/mysql-demo/demo.sh status   what is running
#   examples/mysql-demo/demo.sh down     remove everything it made
#
# Then, from the repository root:
#   ./bin/stacktop diag --config examples/mysql-demo/stacktop.yaml     # every probe, pass or fail
#   ./bin/stacktop --config examples/mysql-demo/stacktop.yaml          # the dashboard
#
# It only touches its own container (stacktop-mysql-demo) and the loopback port
# 53306. Set MYSQL_IMAGE to try another version, e.g. MYSQL_IMAGE=percona/percona-server:8.0.
set -euo pipefail

NAME=stacktop-mysql-demo
PORT=${MYSQL_PORT:-53306}
IMAGE=${MYSQL_IMAGE:-mysql:8.4}

sql() { docker exec -i "$NAME" mysql -uroot -proot --batch "$@" 2>/dev/null; }

up() {
  if docker inspect "$NAME" >/dev/null 2>&1; then echo "already running: $NAME (use 'down' first)"; exit 1; fi
  docker run -d --name "$NAME" -p "127.0.0.1:$PORT:3306" -e MYSQL_ROOT_PASSWORD=root "$IMAGE" \
    --slow_query_log=ON --long_query_time=0.5 --log-output=TABLE >/dev/null
  printf 'waiting for the server'
  ok=0
  while [ "$ok" -lt 4 ]; do # the entrypoint restarts the server once after initialising
    if sql -e 'SELECT 1' >/dev/null 2>&1; then ok=$((ok + 1)); else ok=0; fi
    printf .; sleep 1
  done
  echo
  sql <<'SQL'
CREATE DATABASE shop;
-- the read-only login stacktop should use: see docs/modules/mysql.md
CREATE USER 'stacktop'@'%' IDENTIFIED BY 'stacktop';
GRANT PROCESS, REPLICATION CLIENT ON *.* TO 'stacktop'@'%';
GRANT SELECT ON performance_schema.* TO 'stacktop'@'%';
GRANT SELECT ON mysql.slow_log TO 'stacktop'@'%';
GRANT SELECT ON shop.* TO 'stacktop'@'%';
-- an application user, so there are statements of "other users" to see
CREATE USER 'shop'@'%' IDENTIFIED BY 'shop';
GRANT ALL ON shop.* TO 'shop'@'%';
CREATE TABLE shop.customers (id INT PRIMARY KEY, email VARCHAR(80), token CHAR(32));
CREATE TABLE shop.orders (id INT PRIMARY KEY, customer_id INT, total DECIMAL(8,2), KEY(customer_id));
CREATE TABLE shop.stock (sku INT PRIMARY KEY, qty INT);
SET SESSION cte_max_recursion_depth = 300000;
INSERT INTO shop.customers WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 100000) SELECT i, CONCAT('user', i, '@example.com'), MD5(i) FROM n;
INSERT INTO shop.orders WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200000) SELECT i, 1 + i % 100000, i % 500 FROM n;
INSERT INTO shop.stock WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000) SELECT i, 100 FROM n;
SQL
  load
  cat <<MSG

MySQL is up on 127.0.0.1:$PORT with load running.
  ./bin/stacktop diag --config examples/mysql-demo/stacktop.yaml
  ./bin/stacktop --config examples/mysql-demo/stacktop.yaml
MSG
}

# each loop runs inside the container until 'down'
bg() { docker exec -d "$NAME" sh -c "$1"; }
shopsql() { echo "mysql -ushop -pshop shop -e \"$1\" 2>/dev/null"; }

load() {
  # steady traffic: point lookups and small updates
  bg "while true; do $(shopsql "SELECT COUNT(*) FROM orders WHERE customer_id = FLOOR(RAND() * 100000) + 1; UPDATE orders SET total = total + 1 WHERE id = FLOOR(RAND() * 200000) + 1") >/dev/null; sleep 0.05; done"
  # a slow statement with a literal that must not show
  bg "while true; do $(shopsql "SELECT SLEEP(8), COUNT(*) FROM customers WHERE email = 'user42@example.com'") >/dev/null; sleep 4; done"
  # a heavy scan that shows up in "top statements" and the slow log
  bg "while true; do $(shopsql "SELECT c.id, SUM(o.total) FROM customers c JOIN orders o ON o.customer_id = c.id GROUP BY c.id ORDER BY 2 DESC LIMIT 10") >/dev/null; sleep 6; done"
  # a lock: one session holds a row for 25 s, another waits for it
  bg "while true; do ($(shopsql "BEGIN; UPDATE stock SET qty = qty - 1 WHERE sku = 1; SELECT SLEEP(25); COMMIT") >/dev/null &) ; sleep 3; $(shopsql "UPDATE stock SET qty = qty + 1 WHERE sku = 1") >/dev/null; sleep 5; done"
}

case "${1:-}" in
  up) up ;;
  status) docker ps --filter "name=^$NAME\$" --format '{{.Names}}  {{.Image}}  {{.Status}}  {{.Ports}}' ;;
  down) docker rm -f "$NAME" >/dev/null 2>&1 && echo "removed $NAME" || echo "$NAME was not running" ;;
  *) sed -n '2,12p' "$0"; exit 2 ;;
esac
