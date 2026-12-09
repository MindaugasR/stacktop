package redis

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

// A minimal RESP2 client: enough to run INFO, SLOWLOG and CLIENT LIST. Redis
// itself is never written to; the only commands sent are the read-only ones the
// poller asks for.

// serverError is an error reply from the server (-ERR …, -NOAUTH …).
type serverError string

func (e serverError) Error() string { return string(e) }

type conn struct {
	c  net.Conn
	r  *bufio.Reader
	to time.Duration
}

// dial connects to host:port, or to a unix socket when addr starts with "/".
func dial(ctx context.Context, addr string, useTLS bool, timeout time.Duration) (*conn, error) {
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
	return &conn{c: nc, r: bufio.NewReaderSize(nc, 1<<16), to: timeout}, nil
}

func (c *conn) close() { _ = c.c.Close() }

// do sends one command and reads its reply: string, int64, []any, nil, or a
// serverError as the error.
func (c *conn) do(args ...string) (any, error) {
	_ = c.c.SetDeadline(time.Now().Add(c.to))
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, err := io.WriteString(c.c, b.String()); err != nil {
		return nil, err
	}
	return c.read()
}

func (c *conn) line() (string, error) {
	s, err := c.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}

func (c *conn) read() (any, error) {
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
		return nil, serverError(body)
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
			v, err := c.read()
			var se serverError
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

// auth logs in when a password (and optionally a user name) is configured.
func (c *conn) auth(user, pass string) error {
	if pass == "" {
		return nil
	}
	var err error
	if user != "" {
		_, err = c.do("AUTH", user, pass)
	} else {
		_, err = c.do("AUTH", pass)
	}
	return err
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return ""
}

func asInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}
