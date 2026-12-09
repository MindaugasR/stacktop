package phpfpm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// A minimal FastCGI client: one GET request to the FPM status path, the same
// thing `cgi-fcgi` or a web server would send. No web server is involved.

const (
	fcgiVersion      = 1
	fcgiBeginRequest = 1
	fcgiEndRequest   = 3
	fcgiParams       = 4
	fcgiStdin        = 5
	fcgiStdout       = 6
	fcgiStderr       = 7
	fcgiResponder    = 1
	requestID        = 1
	maxResponse      = 4 << 20
)

func writeRecord(w io.Writer, typ uint8, body []byte) error {
	for first := true; first || len(body) > 0; first = false {
		n := min(len(body), 0xffff)
		hdr := []byte{fcgiVersion, typ, 0, requestID, byte(n >> 8), byte(n), 0, 0}
		if _, err := w.Write(append(hdr, body[:n]...)); err != nil {
			return err
		}
		body = body[n:]
	}
	return nil
}

// encodeParams writes FastCGI name-value pairs (lengths below 128 take one byte).
func encodeParams(params [][2]string) []byte {
	var b bytes.Buffer
	length := func(n int) {
		if n < 128 {
			b.WriteByte(byte(n))
			return
		}
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(n)|1<<31)
		b.Write(l[:])
	}
	for _, p := range params {
		length(len(p[0]))
		length(len(p[1]))
		b.WriteString(p[0])
		b.WriteString(p[1])
	}
	return b.Bytes()
}

// dial opens the pool's listen address: a unix socket path, host:port, [::]:port
// or a bare port.
func dial(listen string, timeout time.Duration) (net.Conn, error) {
	network, addr := splitListen(listen)
	return net.DialTimeout(network, addr, timeout)
}

func splitListen(listen string) (network, addr string) {
	switch {
	case strings.HasPrefix(listen, "/"):
		return "unix", listen
	case strings.HasPrefix(listen, ":"):
		return "tcp", "127.0.0.1" + listen
	case !strings.Contains(listen, ":"):
		return "tcp", "127.0.0.1:" + listen
	}
	host, port, found := strings.Cut(listen, ":")
	if found && (host == "*" || host == "0.0.0.0") {
		host = "127.0.0.1"
	}
	if strings.HasPrefix(listen, "[") { // [::]:9000, [::1]:9000
		h, p, ok := strings.Cut(strings.TrimPrefix(listen, "["), "]:")
		if ok {
			if h == "::" {
				h = "::1"
			}
			return "tcp", "[" + h + "]:" + p
		}
	}
	return "tcp", host + ":" + port
}

// fcgiGet sends GET <path>?<query> to the FPM listening on conn and returns
// the response body. Anything the pool writes to stderr is added to errors.
func fcgiGet(conn net.Conn, path, query string, timeout time.Duration) ([]byte, error) {
	conn.SetDeadline(time.Now().Add(timeout))
	begin := []byte{0, fcgiResponder, 0, 0, 0, 0, 0, 0} // role, flags (no keep-alive)
	params := encodeParams([][2]string{
		{"REQUEST_METHOD", "GET"}, {"SCRIPT_NAME", path}, {"SCRIPT_FILENAME", path},
		{"QUERY_STRING", query}, {"REQUEST_URI", path + "?" + query}, {"SERVER_PROTOCOL", "HTTP/1.1"},
		{"GATEWAY_INTERFACE", "CGI/1.1"}, {"REMOTE_ADDR", "127.0.0.1"}, {"SERVER_NAME", "stacktop"},
		{"SERVER_SOFTWARE", "stacktop"},
	})
	for _, r := range []struct {
		typ  uint8
		body []byte
	}{{fcgiBeginRequest, begin}, {fcgiParams, params}, {fcgiParams, nil}, {fcgiStdin, nil}} {
		if err := writeRecord(conn, r.typ, r.body); err != nil {
			return nil, err
		}
	}
	var stdout, stderr bytes.Buffer
	for {
		var hdr [8]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return nil, fmt.Errorf("reading FastCGI response: %w", err)
		}
		n := int(binary.BigEndian.Uint16(hdr[4:6]))
		body := make([]byte, n+int(hdr[6]))
		if _, err := io.ReadFull(conn, body); err != nil {
			return nil, fmt.Errorf("reading FastCGI response: %w", err)
		}
		body = body[:n]
		switch hdr[1] {
		case fcgiStdout:
			if stdout.Len()+n > maxResponse {
				return nil, errors.New("FastCGI response too large")
			}
			stdout.Write(body)
		case fcgiStderr:
			stderr.Write(body)
		case fcgiEndRequest:
			return splitResponse(stdout.Bytes(), strings.TrimSpace(stderr.String()))
		}
	}
}

// splitResponse separates the CGI headers from the body and turns an error
// status into an error.
func splitResponse(out []byte, stderr string) ([]byte, error) {
	head, body, ok := bytes.Cut(out, []byte("\r\n\r\n"))
	if !ok {
		head, body, ok = bytes.Cut(out, []byte("\n\n"))
	}
	if !ok {
		body = out
		head = nil
	}
	for _, line := range strings.Split(string(head), "\n") {
		if st, found := strings.CutPrefix(strings.TrimSpace(line), "Status:"); found {
			code := strings.TrimSpace(st)
			if !strings.HasPrefix(code, "200") {
				msg := strings.TrimSpace(string(body))
				if stderr != "" {
					msg += " " + stderr
				}
				return nil, fmt.Errorf("pool answered %q: %s", code, strings.TrimSpace(msg))
			}
		}
	}
	return body, nil
}
