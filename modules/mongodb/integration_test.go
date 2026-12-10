//go:build integration

// Integration tests against real MongoDB servers, in throwaway containers this
// test starts and removes itself. Run with:
//
//	go test -tags integration -count=1 -timeout 15m ./modules/mongodb
//
// STACKTOP_MONGO_IMAGES overrides the versions (comma separated image names).
// Fakes only show what the code expects; these show what the servers do.
package mongodb

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func images() []string {
	if v := os.Getenv("STACKTOP_MONGO_IMAGES"); v != "" {
		return strings.Split(v, ",")
	}
	return []string{"mongo:6.0", "mongo:7.0", "mongo:8.0"}
}

// server starts a container and returns the published port once it answers.
func server(t *testing.T, image string, env []string, args ...string) string {
	t.Helper()
	name := fmt.Sprintf("stacktop-it-%d", time.Now().UnixNano())
	a := []string{"run", "-d", "--rm", "--name", name, "-p", "127.0.0.1::27017"}
	for _, e := range env {
		a = append(a, "-e", e)
	}
	a = append(a, image)
	a = append(a, args...)
	if out, err := exec.Command("docker", a...).CombinedOutput(); err != nil {
		t.Skipf("cannot start %s: %v: %s", image, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	p, err := exec.Command("docker", "port", name, "27017/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	addr := strings.Fields(strings.TrimSpace(string(p)))[0]
	return addr[strings.LastIndexByte(addr, ':')+1:]
}

func connect(t *testing.T, uri string) *mongo.Client {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		c, err := mongo.Connect(options.Client().ApplyURI(uri).SetDirect(true).SetServerSelectionTimeout(2 * time.Second))
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err = c.Ping(ctx, nil)
			cancel()
			if err == nil {
				t.Cleanup(func() { _ = c.Disconnect(context.Background()) })
				return c
			}
			_ = c.Disconnect(context.Background())
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not come up: %v", uri, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// load builds a small, busy database: data with and without an index, the
// profiler on, a slow operation running and a collection scan recorded.
func load(t *testing.T, c *mongo.Client) {
	t.Helper()
	ctx := context.Background()
	shop := c.Database("shop")
	var docs []any
	for i := 0; i < 20000; i++ {
		docs = append(docs, bson.D{{Key: "n", Value: i}, {Key: "email", Value: fmt.Sprintf("user%d@example.com", i)}, {Key: "customer", Value: i % 50}})
	}
	_, err := shop.Collection("orders").InsertMany(ctx, docs)
	must(t, err)
	_, err = shop.Collection("orders").Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "n", Value: 1}}})
	must(t, err)
	_, err = shop.Collection("customers").InsertOne(ctx, bson.D{{Key: "name", Value: "a"}})
	must(t, err)
	must(t, shop.RunCommand(ctx, bson.D{{Key: "profile", Value: 1}, {Key: "slowms", Value: 0}}).Err())
	// a collection scan with a literal that must never show on screen
	cur, err := shop.Collection("orders").Find(ctx, bson.D{{Key: "email", Value: "secret@mail.lt"}})
	must(t, err)
	_ = cur.Close(ctx)
	// something long-running
	go func() {
		sctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		cur, err := shop.Collection("orders").Find(sctx, bson.D{{Key: "$where", Value: "sleep(300) || this.customer === 7"}})
		if err == nil {
			_ = cur.Close(sctx)
		}
	}()
}

func recorderFor(t *testing.T, cfg module.Config) *recorder {
	t.Helper()
	svc := services.New(services.Options{})
	t.Cleanup(func() { _ = svc.Close() })
	rec := newRecorder()
	m := New()
	cfg["interval"] = "500ms"
	var ids []string
	for _, w := range m.Widgets() {
		ids = append(ids, w.ID)
	}
	must(t, m.Start(context.Background(), module.Runtime{Config: cfg, Widgets: ids, Emit: rec, Services: svc, Log: module.NopLogger{}}))
	t.Cleanup(func() { _ = m.Stop() })
	return rec
}

func allWidgets(rec *recorder) bool {
	for _, id := range []string{idStats, idOps, idRate, idConns, idDatabases, idCollections, idSlow, idRepl, idFlow} {
		if rec.last(id) == nil {
			return false
		}
	}
	return true
}

// problems lists widgets that say they could not read their data.
func problems(rec *recorder) []string {
	var out []string
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for id, l := range rec.emits {
		if s := text(l[len(l)-1]); strings.Contains(s, "cannot") {
			out = append(out, id+": "+strings.TrimSpace(s))
		}
	}
	return out
}

func TestRealServers(t *testing.T) {
	for _, image := range images() {
		t.Run(image, func(t *testing.T) {
			t.Parallel()

			t.Run("standalone with auth", func(t *testing.T) {
				t.Parallel()
				port := server(t, image, []string{"MONGO_INITDB_ROOT_USERNAME=root", "MONGO_INITDB_ROOT_PASSWORD=rootpw"}, "--auth")
				root := connect(t, "mongodb://root:rootpw@127.0.0.1:"+port+"/?authSource=admin")
				ctx := context.Background()
				load(t, root)
				admin := root.Database("admin")
				must(t, admin.RunCommand(ctx, bson.D{{Key: "createUser", Value: "monitor"}, {Key: "pwd", Value: "p@ss/w:rd"}, {Key: "roles", Value: bson.A{
					bson.D{{Key: "role", Value: "clusterMonitor"}, {Key: "db", Value: "admin"}}, bson.D{{Key: "role", Value: "read"}, {Key: "db", Value: "shop"}}}}}).Err())
				must(t, admin.RunCommand(ctx, bson.D{{Key: "createUser", Value: "limited"}, {Key: "pwd", Value: "pw"}, {Key: "roles", Value: bson.A{
					bson.D{{Key: "role", Value: "read"}, {Key: "db", Value: "shop"}}}}}).Err())

				t.Run("monitor role", func(t *testing.T) {
					rec := recorderFor(t, module.Config{"host": "127.0.0.1", "port": port, "user": "monitor", "password": "p@ss/w:rd", "auth_source": "admin", "dbname": "shop"})
					waitFor(t, "running operation", func() bool { return strings.Contains(text(rec.last(idOps)), "orders") })
					waitFor(t, "every widget", func() bool { return allWidgets(rec) })
					if p := problems(rec); len(p) > 0 {
						t.Errorf("widgets that cannot read their data:\n%s", strings.Join(p, "\n"))
					}
					ops := text(rec.last(idOps))
					if strings.Contains(ops, "secret@mail.lt") || !strings.Contains(ops, "$where") {
						t.Errorf("the slow operation should show its shape without values:\n%s", ops)
					}
					if strings.Contains(ops, "stacktop") && strings.Contains(ops, "$currentOp") {
						t.Errorf("stacktop's own $currentOp must not be listed:\n%s", ops)
					}
					waitFor(t, "profiler", func() bool { return strings.Contains(text(rec.last(idSlow)), "COLLSCAN") })
					if s := text(rec.last(idSlow)); strings.Contains(s, "secret@mail.lt") {
						t.Errorf("a profiler entry leaked its literal:\n%s", s)
					}
					waitFor(t, "collections", func() bool { return strings.Contains(text(rec.last(idCollections)), "shop.orders") })
					if s := text(rec.last(idDatabases)); !strings.Contains(s, "shop") {
						t.Errorf("databases:\n%s", s)
					}
					if s := text(rec.last(idStats)); !strings.Contains(s, "MongoDB") || !strings.Contains(s, "standalone") {
						t.Errorf("stats:\n%s", s)
					}
					if s := text(rec.last(idRepl)); !strings.Contains(s, "standalone") {
						t.Errorf("replication:\n%s", s)
					}
				})

				t.Run("limited role", func(t *testing.T) {
					rec := recorderFor(t, module.Config{"host": "127.0.0.1", "port": port, "user": "limited", "password": "pw", "auth_source": "admin", "dbname": "shop"})
					waitFor(t, "widgets", func() bool { return rec.last(idStats) != nil && rec.last(idOps) != nil && rec.last(idDatabases) != nil })
					time.Sleep(time.Second)
					if s := text(rec.last(idOps)); strings.Contains(s, "$where") {
						t.Errorf("a role without inprog must not see other users' operations:\n%s", s)
					}
					joined := text(rec.last(idStats)) + text(rec.last(idOps)) + text(rec.last(idDatabases))
					if !strings.Contains(joined, "clusterMonitor") {
						t.Errorf("a limited role should be told which role to get:\n%s", joined)
					}
				})

				t.Run("diagnose", func(t *testing.T) {
					for _, user := range []string{"monitor", "limited"} {
						pw := map[string]string{"monitor": "p@ss/w:rd", "limited": "pw"}[user]
						checks := New().Diagnose(context.Background(), module.Config{"host": "127.0.0.1", "port": port, "user": user, "password": pw, "auth_source": "admin", "dbname": "shop"})
						for _, c := range checks {
							if c.State == module.CheckFail && user == "monitor" {
								t.Errorf("%s: %s: %s", user, c.Name, c.Detail)
							}
						}
						if len(checks) < 8 {
							t.Errorf("%s: only %d checks: %+v", user, len(checks), checks)
						}
					}
				})

				t.Run("wrong password", func(t *testing.T) {
					checks := New().Diagnose(context.Background(), module.Config{"host": "127.0.0.1", "port": port, "user": "monitor", "password": "nope", "auth_source": "admin"})
					last := checks[len(checks)-1]
					if last.State != module.CheckFail || !strings.Contains(last.Detail, "createUser") {
						t.Errorf("%+v", last)
					}
				})
			})

			t.Run("replica set", func(t *testing.T) {
				t.Parallel()
				port := server(t, image, nil, "--replSet", "rs0", "--bind_ip_all")
				c := connect(t, "mongodb://127.0.0.1:"+port+"/")
				ctx := context.Background()
				must(t, c.Database("admin").RunCommand(ctx, bson.D{{Key: "replSetInitiate", Value: 1}}).Err())
				waitFor(t, "primary", func() bool {
					var r bson.M
					return c.Database("admin").RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&r) == nil && r["isWritablePrimary"] == true
				})
				load(t, c)
				rec := recorderFor(t, module.Config{"host": "127.0.0.1", "port": port, "dbname": "shop"})
				waitFor(t, "every widget", func() bool { return allWidgets(rec) && strings.Contains(text(rec.last(idRepl)), "oplog window") })
				if p := problems(rec); len(p) > 0 {
					t.Errorf("widgets that cannot read their data:\n%s", strings.Join(p, "\n"))
				}
				if s := text(rec.last(idRepl)); !strings.Contains(s, "rs0") || !strings.Contains(s, "primary") {
					t.Errorf("replication:\n%s", s)
				}
				if s := text(rec.last(idStats)); !strings.Contains(s, "primary of rs0") {
					t.Errorf("stats:\n%s", s)
				}
			})
		})
	}
}
