package kafka

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// describe turns a failure into a message with a hint.
func describe(boot []string, tls bool, sasl saslConfig, err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "timeout") || strings.Contains(msg, "no such host"):
		return fmt.Sprintf("cannot reach Kafka at %s (modules.kafka.brokers); the advertised listener must be reachable from here: %v", strings.Join(boot, ","), err)
	case strings.Contains(msg, "sasl login refused"):
		return msg + " (check modules.kafka.sasl_username and sasl_password)"
	case strings.Contains(msg, "bad response size") || strings.Contains(msg, "EOF") || strings.Contains(msg, "connection reset") || err == io.ErrUnexpectedEOF:
		switch {
		case !sasl.enabled() && !tls:
			return msg + ": the broker closed the connection. A listener that needs SASL does that to clients that do not log in (set modules.kafka.sasl_mechanism, sasl_username and sasl_password), and one that needs TLS does too (modules.kafka.tls: true)"
		case !tls:
			return msg + ": the broker closed the connection. Is this listener SASL_SSL? Then set modules.kafka.tls: true"
		}
		return msg + ": the broker closed the connection. Is the port a TLS listener that wants a client certificate, or a SASL one while sasl_mechanism is unset?"
	}
	return msg
}

// Diagnose implements module.Diagnoser. It runs every request the widgets use
// and reports the outcome. Nothing it prints is data from the cluster: versions,
// counts and error codes only. Topic and group names never appear.
func (m *Module) Diagnose(ctx context.Context, cfg module.Config) []module.Check {
	var out []module.Check
	add := func(name string, st module.CheckState, format string, a ...any) {
		out = append(out, module.Check{Name: name, State: st, Detail: fmt.Sprintf(format, a...)})
	}
	boot := bootstrapFrom(cfg)
	tls := cfg.Bool("tls", cfg.String("tls", "") == "true")
	sasl, err := saslFrom(cfg)
	if err != nil {
		add("target", module.CheckFail, "%v", err)
		return out
	}
	login := "no login"
	if sasl.enabled() {
		login = "SASL " + sasl.Mechanism + " as " + sasl.User
	}
	add("target", module.CheckInfo, "%s (%s, %s)", strings.Join(boot, ","), map[bool]string{true: "TLS", false: "plain"}[tls], login)

	var c *conn
	var addr string
	for _, a := range boot {
		cc, err := dial(ctx, a, tls, cfg.Bool("insecure_skip_verify", false))
		if err != nil {
			add("connect", module.CheckFail, "%s", describe(boot, tls, sasl, err))
			continue
		}
		if err := cc.checkVersions(ctx); err != nil {
			cc.close()
			add("connect", module.CheckFail, "%s", describe(boot, tls, sasl, err))
			continue
		}
		c, addr = cc, a
		break
	}
	if c == nil {
		return out
	}
	defer c.close()
	add("connect", module.CheckPass, "%s speaks every request stacktop uses", addr)
	if sasl.enabled() {
		if err := c.authenticate(ctx, sasl); err != nil {
			add("sasl login", module.CheckFail, "%s", describe(boot, tls, sasl, err))
			return out
		}
		add("sasl login", module.CheckPass, "%s accepted", sasl.Mechanism)
	}
	md, err := c.metadata(ctx)
	if err != nil {
		add("metadata", module.CheckFail, "%s", describe(boot, tls, sasl, err))
		return out
	}
	denied := 0
	var parts []tp
	for _, t := range md.Topics {
		if t.Err != 0 {
			denied++
			continue
		}
		for _, p := range t.Partitions {
			parts = append(parts, tp{t.Name, p.ID})
		}
	}
	add("cluster", module.CheckInfo, "%d brokers, %d topics, %d partitions", len(md.Brokers), len(md.Topics), len(parts))
	st := module.CheckPass
	note := ""
	if denied > 0 {
		st, note = module.CheckWarn, fmt.Sprintf(" (%d topics refused: the user needs Describe on them)", denied)
	}
	add("metadata", st, "read%s", note)
	if len(md.Brokers) > 1 {
		unreach := 0
		for _, b := range md.Brokers {
			bc, err := dial(ctx, b.addr(), tls, cfg.Bool("insecure_skip_verify", false))
			if err != nil {
				unreach++
				continue
			}
			bc.close()
		}
		if unreach > 0 {
			add("brokers", module.CheckWarn, "%d of %d brokers are not reachable at their advertised address from here: partition offsets of the partitions they lead are missing", unreach, len(md.Brokers))
		} else {
			add("brokers", module.CheckPass, "every broker is reachable at its advertised address")
		}
	}
	if len(parts) > 0 {
		lead := map[int32][]tp{}
		for _, t := range md.Topics {
			for _, p := range t.Partitions {
				if p.Leader >= 0 && t.Err == 0 {
					lead[p.Leader] = append(lead[p.Leader], tp{t.Name, p.ID})
				}
			}
		}
		got := 0
		for id, ps := range lead {
			var b *broker
			for i := range md.Brokers {
				if md.Brokers[i].ID == id {
					b = &md.Brokers[i]
				}
			}
			bc := c
			if b != nil && b.addr() != addr && len(md.Brokers) > 1 {
				var err error
				if bc, err = dial(ctx, b.addr(), tls, cfg.Bool("insecure_skip_verify", false)); err != nil {
					continue
				}
				if bc.checkVersions(ctx) != nil || bc.authenticate(ctx, sasl) != nil {
					bc.close()
					continue
				}
				defer bc.close()
			}
			if e, err := bc.listOffsets(ctx, ps, -1); err == nil {
				got += len(e)
			}
		}
		if got < len(parts) {
			add("offsets", module.CheckWarn, "end offsets for %d of %d partitions", got, len(parts))
		} else {
			add("offsets", module.CheckPass, "end offsets for %d partitions", got)
		}
	}
	groups, err := c.listGroups(ctx)
	if err != nil {
		add("consumer groups", module.CheckWarn, "%v (the user needs Describe on the cluster or the groups)", err)
		return out
	}
	add("consumer groups", module.CheckPass, "%d groups", len(groups))
	if len(groups) > 0 {
		if gi, err := c.describeGroups(ctx, groups); err != nil {
			add("group members", module.CheckWarn, "%v", err)
		} else {
			bad := 0
			for _, g := range gi {
				if g.Err != 0 {
					bad++
				}
			}
			if bad > 0 {
				add("group members", module.CheckWarn, "%d of %d groups refused (Describe on the group is missing)", bad, len(gi))
			} else {
				add("group members", module.CheckPass, "%d groups described", len(gi))
			}
		}
		if co, err := c.findCoordinator(ctx, groups[0]); err != nil {
			add("lag", module.CheckWarn, "%v", err)
		} else if cc, err := m.coordinatorConn(ctx, c, co, addr, tls, cfg, sasl); err != nil {
			add("lag", module.CheckWarn, "the group coordinator is not reachable: %v", err)
		} else {
			defer func() {
				if cc != c {
					cc.close()
				}
			}()
			if _, err := cc.offsetFetch(ctx, groups[0]); err != nil {
				add("lag", module.CheckWarn, "%v (needs Describe on the groups and Describe on their topics)", err)
			} else {
				add("lag", module.CheckPass, "committed offsets readable")
			}
		}
	}
	return out
}

// coordinatorConn reaches the group coordinator, the bootstrap connection when
// that is the same broker.
func (m *Module) coordinatorConn(ctx context.Context, c *conn, co broker, addr string, tls bool, cfg module.Config, sasl saslConfig) (*conn, error) {
	if co.addr() == addr {
		return c, nil
	}
	cc, err := dial(ctx, co.addr(), tls, cfg.Bool("insecure_skip_verify", false))
	if err != nil {
		return nil, err
	}
	if err := cc.checkVersions(ctx); err != nil {
		cc.close()
		return nil, err
	}
	if err := cc.authenticate(ctx, sasl); err != nil {
		cc.close()
		return nil, err
	}
	return cc, nil
}
