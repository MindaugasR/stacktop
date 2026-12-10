package kafka

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"hash"
	"strconv"
	"strings"
)

// SASL login for a listener that requires it. PLAIN and SCRAM-SHA-256/512 are
// supported; both only prove who stacktop is, nothing is sent that could change
// the cluster. Without TLS, PLAIN sends the password in the clear: that is the
// listener's choice, and `tls: true` is the fix.

const (
	apiSaslHandshake    = 17
	apiSaslAuthenticate = 36
)

type saslConfig struct {
	Mechanism string // PLAIN, SCRAM-SHA-256 or SCRAM-SHA-512
	User      string
	Password  string
}

func (s saslConfig) enabled() bool { return s.Mechanism != "" }

// normalizeMechanism accepts the spellings people use (scram-sha-256, SCRAM_SHA_256).
func normalizeMechanism(m string) (string, error) {
	n := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(m), "_", "-"))
	switch n {
	case "", "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512":
		return n, nil
	}
	return "", fmt.Errorf("unsupported sasl_mechanism %q (use PLAIN, SCRAM-SHA-256 or SCRAM-SHA-512)", m)
}

func (e *enc) bytes(b []byte) {
	e.i32(int32(len(b)))
	e.b = append(e.b, b...)
}

func (d *dec) bytesVal() []byte {
	n := int(d.i32())
	if n <= 0 {
		return nil
	}
	return d.take(n)
}

// authenticate logs the connection in. Every request after it is an ordinary one.
func (c *conn) authenticate(ctx context.Context, s saslConfig) error {
	if !s.enabled() {
		return nil
	}
	var h enc
	h.str(s.Mechanism)
	b, err := c.call(ctx, apiSaslHandshake, 1, h.b)
	if err != nil {
		return err
	}
	d := &dec{b: b}
	code := d.i16()
	var offered []string
	for i, n := 0, d.arr(); i < n; i++ {
		offered = append(offered, d.str())
	}
	if code != 0 {
		if code == 33 {
			return fmt.Errorf("the broker does not offer %s on this listener (it offers %s)", s.Mechanism, strings.Join(offered, ", "))
		}
		return kafkaErr(code)
	}
	round := func(token []byte) ([]byte, error) {
		var e enc
		e.bytes(token)
		resp, err := c.call(ctx, apiSaslAuthenticate, 0, e.b)
		if err != nil {
			return nil, err
		}
		r := &dec{b: resp}
		code, msg := r.i16(), r.str()
		out := r.bytesVal()
		if r.err != nil {
			return nil, r.err
		}
		if code != 0 {
			if msg != "" {
				return nil, fmt.Errorf("sasl login refused: %s", msg)
			}
			return nil, fmt.Errorf("sasl login refused: %w", kafkaErr(code))
		}
		return out, nil
	}
	switch s.Mechanism {
	case "PLAIN":
		_, err = round([]byte("\x00" + s.User + "\x00" + s.Password))
		return err
	case "SCRAM-SHA-256":
		return scram(round, sha256.New, s)
	case "SCRAM-SHA-512":
		return scram(round, sha512.New, s)
	}
	return fmt.Errorf("unsupported sasl mechanism %q", s.Mechanism)
}

func scramName(u string) string {
	return strings.NewReplacer("=", "=3D", ",", "=2C").Replace(u)
}

func parseScram(msg string) map[string]string {
	out := map[string]string{}
	for _, p := range strings.Split(msg, ",") {
		if len(p) > 2 && p[1] == '=' {
			out[p[:1]] = p[2:]
		}
	}
	return out
}

// scram runs RFC 5802: client-first, server-first, client-final, server-final.
func scram(round func([]byte) ([]byte, error), newHash func() hash.Hash, s saslConfig) error {
	nb := make([]byte, 18)
	if _, err := rand.Read(nb); err != nil {
		return err
	}
	return scramWith(round, newHash, s, base64.RawStdEncoding.EncodeToString(nb))
}

func scramWith(round func([]byte) ([]byte, error), newHash func() hash.Hash, s saslConfig, nonce string) error {
	first := "n=" + scramName(s.User) + ",r=" + nonce
	sf, err := round([]byte("n,," + first))
	if err != nil {
		return err
	}
	attrs := parseScram(string(sf))
	salt, err := base64.StdEncoding.DecodeString(attrs["s"])
	iters, ierr := strconv.Atoi(attrs["i"])
	if err != nil || ierr != nil || iters < 1 || !strings.HasPrefix(attrs["r"], nonce) {
		return errors.New("sasl: the broker's SCRAM reply is not valid")
	}
	salted, err := pbkdf2.Key(newHash, s.Password, salt, iters, newHash().Size())
	if err != nil {
		return err
	}
	mac := func(key []byte, msg string) []byte {
		m := hmac.New(newHash, key)
		m.Write([]byte(msg))
		return m.Sum(nil)
	}
	clientKey := mac(salted, "Client Key")
	stored := newHash()
	stored.Write(clientKey)
	withoutProof := "c=biws,r=" + attrs["r"]
	authMsg := first + "," + string(sf) + "," + withoutProof
	sig := mac(stored.Sum(nil), authMsg)
	proof := make([]byte, len(clientKey))
	for i := range proof {
		proof[i] = clientKey[i] ^ sig[i]
	}
	final, err := round([]byte(withoutProof + ",p=" + base64.StdEncoding.EncodeToString(proof)))
	if err != nil {
		return err
	}
	want := base64.StdEncoding.EncodeToString(mac(mac(salted, "Server Key"), authMsg))
	if got := parseScram(string(final))["v"]; subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return errors.New("sasl: the broker did not prove it knows the password")
	}
	return nil
}
