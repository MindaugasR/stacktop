// Package resp is a minimal, read-only-by-use RESP2 client shared by the modules
// that talk to Redis (redis, laravel).
package resp

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// Callers send only read-only commands; the client itself does not enforce it.

// ServerError is an error reply from the server (-ERR …, -NOAUTH …).
type ServerError string

func (e ServerError) Error() string { return string(e) }

type Conn struct {
	c  net.Conn
	r  *bufio.Reader
	to time.Duration
}

// Dial connects to host:port, or to a unix socket when addr starts with "/".
func Dial(ctx context.Context, addr string, useTLS bool, timeout time.Duration) (*Conn, error) {
	d := net.Dialer{Timeout: timeout}
	network := "tcp"
	if strings.HasPrefix(addr, "/") || strings.HasPrefix(addr, "unix:") {
		network, addr = "unix", strings.TrimPrefix(addr, "unix:")
	}
	nc, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	if useTLS {
		host, _, _ := net.SplitHostPort(addr)
		tc := tls.Client(nc, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = nc.Close()
			return nil, err
		}
		nc = tc
	}
	return &Conn{c: nc, r: bufio.NewReaderSize(nc, 1<<16), to: timeout}, nil
}

func (c *Conn) Close() { _ = c.c.Close() }

// Do sends one command and reads its reply: string, int64, []any, nil, or a
// ServerError as the error.
func (c *Conn) Do(args ...string) (any, error) {
	_ = c.c.SetDeadline(time.Now().Add(c.to))
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, err := io.WriteString(c.c, b.String()); err != nil {
		return nil, err
	}
	return c.Read()
}

func (c *Conn) line() (string, error) {
	s, err := c.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// Read reads one reply from the connection.
func (c *Conn) Read() (any, error) {
	l, err := c.line()
	if err != nil {
		return nil, err
	}
	if l == "" {
		return nil, errors.New("redis: empty reply")
	}
	body := l[1:]
	switch l[0] {
	case '+':
		return body, nil
	case '-':
		return nil, ServerError(body)
	case ':':
		return strconv.ParseInt(body, 10, 64)
	case '$':
		n, err := strconv.Atoi(body)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(c.r, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*':
		n, err := strconv.Atoi(body)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		out := make([]any, 0, n)
		for i := 0; i < n; i++ {
			v, err := c.Read()
			var se ServerError
			if errors.As(err, &se) {
				v, err = string(se), nil // an error element inside an array
			}
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	return nil, fmt.Errorf("redis: unexpected reply %q", l)
}

// Auth logs in when a password (and optionally a user name) is configured.
func (c *Conn) Auth(user, pass string) error {
	if pass == "" {
		return nil
	}
	var err error
	if user != "" {
		_, err = c.Do("AUTH", user, pass)
	} else {
		_, err = c.Do("AUTH", pass)
	}
	return err
}

// AsString converts a reply to a string ("" for anything else).
func AsString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return ""
}

// AsInt converts a reply to an integer (0 for anything else).
func AsInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// SetReadDeadline sets the deadline of reads on the connection (zero: none), for
// callers that wait for pushed messages.
func (c *Conn) SetReadDeadline(t time.Time) { _ = c.c.SetReadDeadline(t) }
