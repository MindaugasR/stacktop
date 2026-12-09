package docker

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// client talks to the Docker Engine HTTP API over its unix socket. No SDK: the
// few endpoints we need are plain JSON.
type client struct {
	hc *http.Client
}

func newClient(socket string) *client {
	return &client{hc: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}}}
}

func (c *client) close() { c.hc.CloseIdleConnections() }

func (c *client) get(ctx context.Context, path string, q url.Values) (*http.Response, error) {
	u := "http://docker" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("docker API %s: %s %s", path, resp.Status, strings.TrimSpace(string(msg)))
	}
	return resp, nil
}

func (c *client) getJSON(ctx context.Context, path string, q url.Values, out any) error {
	resp, err := c.get(ctx, path, q)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

// ---- API types (only the fields we use) ----

type container struct {
	ID     string   `json:"Id"`
	Names  []string `json:"Names"`
	Image  string   `json:"Image"`
	State  string   `json:"State"`
	Status string   `json:"Status"`
}

// name is the container name without the leading slash.
func (c container) name() string {
	if len(c.Names) > 0 {
		return strings.TrimPrefix(c.Names[0], "/")
	}
	if len(c.ID) >= 12 {
		return c.ID[:12]
	}
	return c.ID
}

type stats struct {
	CPU struct {
		Usage struct {
			Total uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		System uint64 `json:"system_cpu_usage"`
		Online int    `json:"online_cpus"`
	} `json:"cpu_stats"`
	Memory struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		Rx uint64 `json:"rx_bytes"`
		Tx uint64 `json:"tx_bytes"`
	} `json:"networks"`
}

func (c *client) containers(ctx context.Context, all bool) ([]container, error) {
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	var out []container
	return out, c.getJSON(ctx, "/containers/json", q, &out)
}

// stats takes one reading. one-shot avoids the second of sampling the daemon
// would otherwise do; CPU% is computed from our own previous reading.
func (c *client) stats(ctx context.Context, id string) (stats, error) {
	var s stats
	err := c.getJSON(ctx, "/containers/"+id+"/stats", url.Values{"stream": {"false"}, "one-shot": {"true"}}, &s)
	return s, err
}

func (c *client) isTTY(ctx context.Context, id string) (bool, error) {
	var v struct {
		Config struct{ Tty bool } `json:"Config"`
	}
	err := c.getJSON(ctx, "/containers/"+id+"/json", nil, &v)
	return v.Config.Tty, err
}

// logLine is one line of container output.
type logLine struct {
	at     time.Time
	stderr bool
	text   string
}

// followLogs streams a container's output to emit until ctx is done or the
// stream ends. tail is how many existing lines to start with.
func (c *client) followLogs(ctx context.Context, id string, tty bool, tail string, emit func(logLine)) error {
	resp, err := c.get(ctx, "/containers/"+id+"/logs", url.Values{
		"stdout": {"1"}, "stderr": {"1"}, "follow": {"1"}, "timestamps": {"1"}, "tail": {tail},
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return readLogStream(resp.Body, tty, emit)
}

const maxLogLine = 64 << 10

// readLogStream decodes the log stream. Without a TTY the daemon multiplexes
// stdout and stderr in frames with an 8-byte header (stream, 0, 0, 0, size);
// with a TTY it is plain text.
func readLogStream(r io.Reader, tty bool, emit func(logLine)) error {
	br := bufio.NewReaderSize(r, 32<<10)
	if tty {
		sc := bufio.NewScanner(br)
		sc.Buffer(make([]byte, 0, 64<<10), maxLogLine)
		for sc.Scan() {
			emit(parseLogLine(sc.Text(), false))
		}
		return sc.Err()
	}
	var partial [3]strings.Builder // per stream: a line can span frames
	for {
		var hdr [8]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		stream, size := hdr[0], int(binary.BigEndian.Uint32(hdr[4:]))
		if stream > 2 || size < 0 || size > 1<<20 {
			return fmt.Errorf("docker log stream: bad frame header % x", hdr)
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(br, payload); err != nil {
			return err
		}
		buf := &partial[stream]
		for _, part := range strings.SplitAfter(string(payload), "\n") {
			if part == "" {
				continue
			}
			buf.WriteString(part)
			if strings.HasSuffix(part, "\n") {
				emit(parseLogLine(strings.TrimRight(buf.String(), "\r\n"), stream == 2))
				buf.Reset()
			} else if buf.Len() > maxLogLine {
				emit(parseLogLine(buf.String(), stream == 2))
				buf.Reset()
			}
		}
	}
}

// parseLogLine splits the RFC 3339 timestamp the daemon prepends.
func parseLogLine(s string, stderr bool) logLine {
	l := logLine{stderr: stderr, text: s}
	if ts, rest, ok := strings.Cut(s, " "); ok {
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			l.at, l.text = t, rest
		}
	}
	return l
}
