package rabbitmq

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// client reads RabbitMQ's management HTTP API. Only GET requests are made.
type client struct {
	base, user, pass string
	hc               *http.Client
}

func newClient(base, user, pass string, insecure bool) *client {
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}} //nolint:gosec // opt-in for self-signed certificates
	return &client{base: strings.TrimRight(base, "/"), user: user, pass: pass, hc: &http.Client{Timeout: 8 * time.Second, Transport: tr}}
}

type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

func (c *client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.user, c.pass)
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return &apiError{resp.StatusCode, "401 unauthorized; set modules.rabbitmq.username and password (the guest user works from localhost only)"}
	case http.StatusForbidden:
		return &apiError{resp.StatusCode, "403 forbidden; the user needs the `monitoring` tag"}
	default:
		return &apiError{resp.StatusCode, fmt.Sprintf("%s%s: HTTP %d", c.base, path, resp.StatusCode)}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

type rate struct {
	Rate float64 `json:"rate"`
}

type msgStats struct {
	Publish    rate `json:"publish_details"`
	Deliver    rate `json:"deliver_get_details"`
	Ack        rate `json:"ack_details"`
	Redeliver  rate `json:"redeliver_details"`
	PublishIn  rate `json:"publish_in_details"`
	PublishOut rate `json:"publish_out_details"`
}

type overview struct {
	Version  string   `json:"rabbitmq_version"`
	Erlang   string   `json:"erlang_version"`
	Cluster  string   `json:"cluster_name"`
	Node     string   `json:"node"`
	Totals   totals   `json:"object_totals"`
	Queue    qtot     `json:"queue_totals"`
	Messages msgStats `json:"message_stats"`
}

type totals struct {
	Queues, Connections, Channels, Consumers, Exchanges int
}

type qtot struct {
	Messages int64 `json:"messages"`
	Ready    int64 `json:"messages_ready"`
	Unacked  int64 `json:"messages_unacknowledged"`
}

func (c *client) overview(ctx context.Context) (overview, error) {
	var o overview
	return o, c.get(ctx, "/api/overview", &o)
}

type node struct {
	Name         string   `json:"name"`
	Running      bool     `json:"running"`
	MemUsed      float64  `json:"mem_used"`
	MemLimit     float64  `json:"mem_limit"`
	MemAlarm     bool     `json:"mem_alarm"`
	DiskFree     float64  `json:"disk_free"`
	DiskLimit    float64  `json:"disk_free_limit"`
	DiskAlarm    bool     `json:"disk_free_alarm"`
	FDUsed       float64  `json:"fd_used"`
	FDTotal      float64  `json:"fd_total"`
	SocketsUsed  float64  `json:"sockets_used"`
	SocketsTotal float64  `json:"sockets_total"`
	ProcUsed     float64  `json:"proc_used"`
	ProcTotal    float64  `json:"proc_total"`
	UptimeMS     float64  `json:"uptime"`
	Partitions   []string `json:"partitions"`
}

func (c *client) nodes(ctx context.Context) ([]node, error) {
	var n []node
	return n, c.get(ctx, "/api/nodes", &n)
}

type queue struct {
	Name     string   `json:"name"`
	Vhost    string   `json:"vhost"`
	State    string   `json:"state"`
	Type     string   `json:"type"`
	Durable  bool     `json:"durable"`
	Node     string   `json:"node"`
	Policy   string   `json:"policy"`
	Messages int64    `json:"messages"`
	Ready    int64    `json:"messages_ready"`
	Unacked  int64    `json:"messages_unacknowledged"`
	Cons     int      `json:"consumers"`
	Memory   int64    `json:"memory"`
	Stats    msgStats `json:"message_stats"`
}

// list decodes either a plain JSON array or the paged {"items": [...]} shape.
func list[T any](c *client, ctx context.Context, path string) ([]T, error) {
	var raw json.RawMessage
	if err := c.get(ctx, path, &raw); err != nil {
		return nil, err
	}
	var arr []T
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr, nil
	}
	var page struct {
		Items []T `json:"items"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, err
	}
	return page.Items, nil
}

func (c *client) queues(ctx context.Context, vhost string, limit int) ([]queue, error) {
	p := "/api/queues"
	if vhost != "" {
		p += "/" + url.PathEscape(vhost)
	}
	return list[queue](c, ctx, fmt.Sprintf("%s?page=1&page_size=%d&sort=messages&sort_reverse=true", p, limit))
}

type connection struct {
	Name     string `json:"name"`
	User     string `json:"user"`
	State    string `json:"state"`
	Channels int    `json:"channels"`
	Peer     string `json:"peer_host"`
	Port     int    `json:"peer_port"`
	Vhost    string `json:"vhost"`
	Recv     rate   `json:"recv_oct_details"`
	Send     rate   `json:"send_oct_details"`
	Props    struct {
		Name string `json:"connection_name"`
	} `json:"client_properties"`
}

func (c *client) connections(ctx context.Context, limit int) ([]connection, error) {
	return list[connection](c, ctx, fmt.Sprintf("/api/connections?page=1&page_size=%d&sort=recv_oct_details.rate&sort_reverse=true", limit))
}

type consumer struct {
	Tag      string `json:"consumer_tag"`
	Prefetch int    `json:"prefetch_count"`
	Ack      bool   `json:"ack_required"`
	Active   bool   `json:"active"`
	Queue    struct {
		Name  string `json:"name"`
		Vhost string `json:"vhost"`
	} `json:"queue"`
	Channel struct {
		Name string `json:"name"`
	} `json:"channel_details"`
}

func (c *client) consumers(ctx context.Context) ([]consumer, error) {
	return list[consumer](c, ctx, "/api/consumers")
}

type exchange struct {
	Name  string   `json:"name"`
	Vhost string   `json:"vhost"`
	Type  string   `json:"type"`
	Stats msgStats `json:"message_stats"`
}

func (c *client) exchanges(ctx context.Context, limit int) ([]exchange, error) {
	return list[exchange](c, ctx, fmt.Sprintf("/api/exchanges?page=1&page_size=%d", limit))
}
