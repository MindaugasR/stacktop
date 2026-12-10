//go:build integration

// Integration tests against a real Kafka broker (KRaft), in a throwaway
// container this test starts and removes itself. The broker has a plain
// listener and a SASL one (PLAIN and SCRAM). Run with:
//
//	go test -tags integration -count=1 -timeout 15m ./modules/kafka
//
// STACKTOP_KAFKA_IMAGES overrides the versions (comma separated image names).
// Fakes only show what the code expects; this shows what a broker does.
package kafka

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/internal/services"
	"github.com/MindaugasR/stacktop/pkg/module"
)

func images() []string {
	if v := os.Getenv("STACKTOP_KAFKA_IMAGES"); v != "" {
		return strings.Split(v, ",")
	}
	return []string{"apache/kafka:4.3.1"}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startBroker starts a container whose advertised ports equal the published ones,
// so the clients inside and outside see the same addresses.
func startBroker(t *testing.T, image string) (plain, sasl string, name string) {
	t.Helper()
	pp, sp := freePort(t), freePort(t)
	name = fmt.Sprintf("stacktop-it-%d", time.Now().UnixNano())
	env := map[string]string{
		"KAFKA_NODE_ID": "1", "KAFKA_PROCESS_ROLES": "broker,controller",
		"KAFKA_LISTENERS":                                             fmt.Sprintf("PLAINTEXT://:%d,SASL://:%d,CONTROLLER://:9094", pp, sp),
		"KAFKA_ADVERTISED_LISTENERS":                                  fmt.Sprintf("PLAINTEXT://127.0.0.1:%d,SASL://127.0.0.1:%d", pp, sp),
		"KAFKA_LISTENER_SECURITY_PROTOCOL_MAP":                        "PLAINTEXT:PLAINTEXT,SASL:SASL_PLAINTEXT,CONTROLLER:PLAINTEXT",
		"KAFKA_CONTROLLER_LISTENER_NAMES":                             "CONTROLLER",
		"KAFKA_CONTROLLER_QUORUM_VOTERS":                              "1@localhost:9094",
		"KAFKA_INTER_BROKER_LISTENER_NAME":                            "PLAINTEXT",
		"KAFKA_LISTENER_NAME_SASL_SASL_ENABLED_MECHANISMS":            "PLAIN,SCRAM-SHA-256,SCRAM-SHA-512",
		"KAFKA_LISTENER_NAME_SASL_PLAIN_SASL_JAAS_CONFIG":             `org.apache.kafka.common.security.plain.PlainLoginModule required user_alice="pw";`,
		"KAFKA_LISTENER_NAME_SASL_SCRAM___SHA___256_SASL_JAAS_CONFIG": "org.apache.kafka.common.security.scram.ScramLoginModule required;",
		"KAFKA_LISTENER_NAME_SASL_SCRAM___SHA___512_SASL_JAAS_CONFIG": "org.apache.kafka.common.security.scram.ScramLoginModule required;",
		"KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR":                      "1", "KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR": "1", "KAFKA_TRANSACTION_STATE_LOG_MIN_ISR": "1",
		"KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS": "0",
	}
	args := []string{"run", "-d", "--rm", "--name", name, "-p", fmt.Sprintf("127.0.0.1:%d:%d", pp, pp), "-p", fmt.Sprintf("127.0.0.1:%d:%d", sp, sp)}
	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}
	if out, err := exec.Command("docker", append(args, image)...).CombinedOutput(); err != nil {
		t.Skipf("cannot start %s: %v: %s", image, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	plain, sasl = fmt.Sprintf("127.0.0.1:%d", pp), fmt.Sprintf("127.0.0.1:%d", sp)
	deadline := time.Now().Add(90 * time.Second)
	for {
		c, err := dial(context.Background(), plain, false, false)
		if err == nil {
			_, err = c.metadata(context.Background())
			c.close()
			if err == nil {
				return plain, sasl, name
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not come up: %v", image, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func sh(t *testing.T, name, script string) {
	t.Helper()
	if out, err := exec.Command("docker", "exec", name, "sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v: %s", script, err, out)
	}
}

// load makes topics, messages, SCRAM users and a consumer group with lag.
func load(t *testing.T, plain, name string) {
	t.Helper()
	k := "/opt/kafka/bin/"
	bs := "--bootstrap-server " + plain
	sh(t, name, k+"kafka-topics.sh "+bs+" --create --topic orders --partitions 3")
	sh(t, name, k+"kafka-topics.sh "+bs+" --create --topic emails --partitions 1")
	sh(t, name, "for i in 1 2 3 4 5 6 7 8 9 10; do echo \"order $i secret@mail.lt\"; done | "+k+"kafka-console-producer.sh "+bs+" --topic orders")
	// the group reads 4 of the 10 messages and leaves: the rest is lag
	sh(t, name, k+"kafka-console-consumer.sh "+bs+" --topic orders --group billing --from-beginning --max-messages 4 --timeout-ms 20000 >/dev/null 2>&1 || true")
	for _, m := range []string{"SCRAM-SHA-256", "SCRAM-SHA-512"} {
		sh(t, name, k+"kafka-configs.sh "+bs+" --alter --add-config '"+m+"=[password=pw]' --entity-type users --entity-name bob")
	}
}

func runModule(t *testing.T, cfg module.Config) *rec {
	t.Helper()
	svc := services.New(services.Options{})
	t.Cleanup(func() { _ = svc.Close() })
	r := newRec()
	m := New()
	cfg["interval"] = "1s"
	ids := []string{}
	for _, w := range m.Widgets() {
		ids = append(ids, w.ID)
	}
	if err := m.Start(context.Background(), module.Runtime{Config: cfg, Widgets: ids, Emit: r, Services: svc, Log: module.NopLogger{}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop() })
	return r
}

func textOf(d module.WidgetData) string {
	var b strings.Builder
	switch v := d.(type) {
	case module.TableData:
		for _, r := range v.Rows {
			for _, c := range r {
				b.WriteString(c.Text + " | ")
			}
			b.WriteString("\n")
		}
	case module.StatData:
		for _, i := range v.Items {
			b.WriteString(i.Key + ": " + i.Value + "\n")
		}
	}
	return b.String()
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if f() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (r *rec) lastStatus() module.ModuleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.stat) == 0 {
		return module.ModuleStatus{}
	}
	return r.stat[len(r.stat)-1]
}

func TestRealBroker(t *testing.T) {
	for _, image := range images() {
		t.Run(image, func(t *testing.T) {
			plain, sasl, name := startBroker(t, image)
			load(t, plain, name)

			widgets := func(r *rec) {
				t.Helper()
				waitFor(t, "topics, groups, lag, flow", func() bool {
					return strings.Contains(textOf(r.get(idTopics)), "orders") && strings.Contains(textOf(r.get(idGroups)), "billing") &&
						strings.Contains(textOf(r.get(idLag)), "orders") && r.get(idFlow) != nil && r.get(idStats) != nil
				})
				if s := textOf(r.get(idLag)); !strings.Contains(s, "6") { // 10 produced, 4 consumed
					t.Errorf("lag of the billing group should be 6:\n%s", s)
				}
				if s := textOf(r.get(idStats)); !strings.Contains(s, "brokers: 1") {
					t.Errorf("stats:\n%s", s)
				}
				for _, id := range []string{idTopics, idGroups, idLag, idStats, idBrokers, idProblems} {
					if s := textOf(r.get(id)); strings.Contains(s, "secret@mail.lt") {
						t.Errorf("message content leaked into %s:\n%s", id, s)
					}
				}
			}

			t.Run("plain listener", func(t *testing.T) {
				widgets(runModule(t, module.Config{"brokers": plain}))
			})
			for _, c := range []struct{ mech, user string }{{"PLAIN", "alice"}, {"SCRAM-SHA-256", "bob"}, {"SCRAM-SHA-512", "bob"}} {
				t.Run("sasl "+c.mech, func(t *testing.T) {
					widgets(runModule(t, module.Config{"brokers": sasl, "sasl_mechanism": c.mech, "sasl_username": c.user, "sasl_password": "pw"}))
				})
			}

			t.Run("wrong password", func(t *testing.T) {
				r := runModule(t, module.Config{"brokers": sasl, "sasl_mechanism": "SCRAM-SHA-256", "sasl_username": "bob", "sasl_password": "nope"})
				waitFor(t, "a warning", func() bool {
					return r.lastStatus().State == module.Warn && strings.Contains(r.lastStatus().Message, "sasl")
				})
			})
			t.Run("no login on a SASL listener", func(t *testing.T) {
				r := runModule(t, module.Config{"brokers": sasl})
				waitFor(t, "a warning that names SASL", func() bool {
					m := r.lastStatus().Message
					return r.lastStatus().State == module.Warn && strings.Contains(m, "sasl_mechanism")
				})
			})

			t.Run("diagnose", func(t *testing.T) {
				for _, cfg := range []module.Config{
					{"brokers": plain},
					{"brokers": sasl, "sasl_mechanism": "PLAIN", "sasl_username": "alice", "sasl_password": "pw"},
					{"brokers": sasl, "sasl_mechanism": "scram-sha-512", "sasl_username": "bob", "sasl_password": "pw"},
				} {
					checks := New().Diagnose(context.Background(), cfg)
					for _, c := range checks {
						if c.State == module.CheckFail || c.State == module.CheckWarn {
							t.Errorf("%v: %s: %s", cfg["brokers"], c.Name, c.Detail)
						}
						if strings.Contains(c.Detail, "orders") || strings.Contains(c.Detail, "billing") {
							t.Errorf("a topic or group name in the report: %s: %s", c.Name, c.Detail)
						}
					}
					if len(checks) < 6 {
						t.Errorf("only %d checks: %+v", len(checks), checks)
					}
				}
				bad := New().Diagnose(context.Background(), module.Config{"brokers": sasl, "sasl_mechanism": "PLAIN", "sasl_username": "alice", "sasl_password": "bad"})
				if l := bad[len(bad)-1]; l.State != module.CheckFail || !strings.Contains(l.Detail, "sasl_password") {
					t.Errorf("%+v", l)
				}
				none := New().Diagnose(context.Background(), module.Config{"brokers": sasl})
				found := false
				for _, c := range none {
					found = found || c.State == module.CheckFail && strings.Contains(c.Detail, "SASL")
				}
				if !found {
					t.Errorf("a SASL listener without login should say so: %+v", none)
				}
			})
		})
	}
}
