#!/usr/bin/env bash
# A real MongoDB with something going on, to look at in stacktop.
#
#   examples/mongodb-demo/demo.sh up       start the server and the load (needs Docker)
#   examples/mongodb-demo/demo.sh status   what is running
#   examples/mongodb-demo/demo.sh down     remove everything it made
#
# Then, from the repository root:
#   ./bin/stacktop diag --config examples/mongodb-demo/stacktop.yaml     # every probe, pass or fail
#   ./bin/stacktop --config examples/mongodb-demo/stacktop.yaml          # the dashboard
#
# It only touches its own container (stacktop-mongo-demo) and the loopback port
# 57017. Set MONGO_IMAGE to try another version (MONGO_IMAGE=mongo:6.0) and
# MONGO_RS=1 for a single-node replica set instead of a standalone server.
set -euo pipefail

NAME=stacktop-mongo-demo
PORT=${MONGO_PORT:-57017}
IMAGE=${MONGO_IMAGE:-mongo:7.0}

sh_root() { docker exec -i "$NAME" mongosh --quiet -u root -p rootpw --authenticationDatabase admin "$@"; }

up() {
  if docker inspect "$NAME" >/dev/null 2>&1; then echo "already running: $NAME (use 'down' first)"; exit 1; fi
  if [ "${MONGO_RS:-}" = 1 ]; then
    # a replica set with auth needs a key file, made when the container starts
    docker run -d --name "$NAME" -p "127.0.0.1:$PORT:27017" -e MONGO_INITDB_ROOT_USERNAME=root -e MONGO_INITDB_ROOT_PASSWORD=rootpw \
      --entrypoint bash "$IMAGE" -c 'openssl rand -base64 756 > /data/keyfile && chmod 400 /data/keyfile && chown mongodb /data/keyfile && exec docker-entrypoint.sh mongod --replSet rs0 --keyFile /data/keyfile --bind_ip_all' >/dev/null
  else
    docker run -d --name "$NAME" -p "127.0.0.1:$PORT:27017" -e MONGO_INITDB_ROOT_USERNAME=root -e MONGO_INITDB_ROOT_PASSWORD=rootpw "$IMAGE" >/dev/null
  fi
  printf 'waiting for the server'
  until sh_root --eval 'db.runCommand({ping:1}).ok' >/dev/null 2>&1; do printf .; sleep 1; done
  echo
  if [ "${MONGO_RS:-}" = 1 ]; then
    sh_root --eval 'try { rs.status() } catch (e) { rs.initiate({_id: "rs0", members: [{_id: 0, host: "127.0.0.1:27017"}]}) }' >/dev/null
    sleep 4
  fi
  sh_root --eval '
    const admin = db.getSiblingDB("admin");
    // the read-only login stacktop should use: see docs/modules/mongodb.md
    admin.createUser({user: "stacktop", pwd: "stacktop", roles: [{role: "clusterMonitor", db: "admin"}, {role: "read", db: "shop"}]});
    admin.createUser({user: "shop", pwd: "shop", roles: [{role: "readWrite", db: "shop"}]});
    const shop = db.getSiblingDB("shop");
    let docs = [];
    for (let i = 0; i < 200000; i++) docs.push({n: i, email: "user" + i + "@example.com", customer: i % 500, total: Math.random() * 500, created: new Date()});
    shop.orders.insertMany(docs);
    shop.orders.createIndex({n: 1});
    shop.customers.insertMany(Array.from({length: 5000}, (_, i) => ({_id: i, name: "customer " + i})));
    shop.stock.insertMany(Array.from({length: 100}, (_, i) => ({sku: i, qty: 100})));
    shop.setProfilingLevel(1, {slowms: 50});
  ' >/dev/null
  load
  cat <<MSG

MongoDB is up on 127.0.0.1:$PORT with load running.
  ./bin/stacktop diag --config examples/mongodb-demo/stacktop.yaml
  ./bin/stacktop --config examples/mongodb-demo/stacktop.yaml
MSG
}

load() {
  local run='docker exec -d '"$NAME"' mongosh --quiet -u shop -p shop --authenticationDatabase admin shop --eval'
  # steady traffic: reads by index, updates and inserts
  $run 'while (true) { const n = Math.floor(Math.random() * 200000); db.orders.findOne({n: n}); db.stock.updateOne({sku: n % 100}, {$inc: {qty: -1}}); db.orders.insertOne({n: 200000 + n, email: "new" + n + "@example.com", customer: n % 500, total: 10, created: new Date()}); sleep(20); }'
  # a collection scan with a literal that must not show
  $run 'while (true) { db.orders.find({email: "user42@example.com"}).toArray(); sleep(5000); }'
  # a slow operation, now and then
  $run 'while (true) { try { db.orders.find({$where: "sleep(40) || this.customer === 7"}).maxTimeMS(12000).toArray(); } catch (e) {} sleep(3000); }'
  # an aggregation that groups everything
  $run 'while (true) { db.orders.aggregate([{$group: {_id: "$customer", total: {$sum: "$total"}}}, {$sort: {total: -1}}, {$limit: 5}]).toArray(); sleep(7000); }'
}

case "${1:-}" in
  up) up ;;
  status) docker ps --filter "name=^$NAME\$" --format '{{.Names}}  {{.Image}}  {{.Status}}  {{.Ports}}' ;;
  down) docker rm -f "$NAME" >/dev/null 2>&1 && echo "removed $NAME" || echo "$NAME was not running" ;;
  *) sed -n '2,13p' "$0"; exit 2 ;;
esac
