package kafka

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// A minimal, read-only Kafka wire protocol client. Only the non-flexible
// request versions below are used, so headers stay simple (v1) and no tagged
// fields appear. Nothing here can create, change or delete anything: Metadata
// is sent with allow_auto_topic_creation=false.

const (
	apiListOffsets     = 2
	apiMetadata        = 3
	apiOffsetFetch     = 9
	apiFindCoordinator = 10
	apiDescribeGroups  = 15
	apiListGroups      = 16
	apiVersions        = 18

	verListOffsets     = 1
	verMetadata        = 4
	verOffsetFetch     = 3
	verFindCoordinator = 1
	verDescribeGroups  = 1
	verListGroups      = 1
)

var wantVersions = map[int16]int16{
	apiListOffsets: verListOffsets, apiMetadata: verMetadata, apiOffsetFetch: verOffsetFetch,
	apiFindCoordinator: verFindCoordinator, apiDescribeGroups: verDescribeGroups, apiListGroups: verListGroups,
}

var apiNames = map[int16]string{
	apiListOffsets: "ListOffsets", apiMetadata: "Metadata", apiOffsetFetch: "OffsetFetch",
	apiFindCoordinator: "FindCoordinator", apiDescribeGroups: "DescribeGroups", apiListGroups: "ListGroups",
}

// ---- encoding ----

type enc struct{ b []byte }

func (e *enc) i8(v int8)   { e.b = append(e.b, byte(v)) }
func (e *enc) i16(v int16) { e.b = binary.BigEndian.AppendUint16(e.b, uint16(v)) }
func (e *enc) i32(v int32) { e.b = binary.BigEndian.AppendUint32(e.b, uint32(v)) }
func (e *enc) i64(v int64) { e.b = binary.BigEndian.AppendUint64(e.b, uint64(v)) }
func (e *enc) str(s string) {
	e.i16(int16(len(s)))
	e.b = append(e.b, s...)
}
func (e *enc) nullStr() { e.i16(-1) }

// ---- decoding ----

type dec struct {
	b   []byte
	err error
}

var errShort = errors.New("kafka: response too short")

func (d *dec) take(n int) []byte {
	if d.err != nil {
		return nil
	}
	if n < 0 || n > len(d.b) {
		d.err = errShort
		return nil
	}
	out := d.b[:n]
	d.b = d.b[n:]
	return out
}
func (d *dec) i8() int8 {
	if b := d.take(1); b != nil {
		return int8(b[0])
	}
	return 0
}
func (d *dec) i16() int16 {
	if b := d.take(2); b != nil {
		return int16(binary.BigEndian.Uint16(b))
	}
	return 0
}
func (d *dec) i32() int32 {
	if b := d.take(4); b != nil {
		return int32(binary.BigEndian.Uint32(b))
	}
	return 0
}
func (d *dec) i64() int64 {
	if b := d.take(8); b != nil {
		return int64(binary.BigEndian.Uint64(b))
	}
	return 0
}
func (d *dec) str() string {
	n := int(d.i16())
	if n < 0 {
		return ""
	}
	return string(d.take(n))
}
func (d *dec) skipBytes() {
	if n := int(d.i32()); n > 0 {
		d.take(n)
	}
}

// arr reads an array length; a null array is length 0. The count is bounded by
// the remaining bytes so a corrupt length cannot allocate a lot.
func (d *dec) arr() int {
	n := int(d.i32())
	if n < 0 {
		return 0
	}
	if n > len(d.b) {
		d.err = errShort
		return 0
	}
	return n
}

// ---- connection ----

type conn struct {
	c      net.Conn
	corr   int32
	client string
}

func dial(ctx context.Context, addr string, useTLS, insecure bool) (*conn, error) {
	d := &net.Dialer{Timeout: 4 * time.Second}
	var c net.Conn
	var err error
	if useTLS {
		c, err = (&tls.Dialer{NetDialer: d, Config: &tls.Config{InsecureSkipVerify: insecure}}).DialContext(ctx, "tcp", addr) //nolint:gosec // opt-in
	} else {
		c, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, err
	}
	return &conn{c: c, client: "stacktop"}, nil
}

func (c *conn) close() { _ = c.c.Close() }

// call sends one request and returns the response body (after the correlation id).
func (c *conn) call(ctx context.Context, api, ver int16, body []byte) ([]byte, error) {
	c.corr++
	var h enc
	h.i16(api)
	h.i16(ver)
	h.i32(c.corr)
	h.str(c.client)
	payload := append(h.b, body...)
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	frame = append(frame, payload...)

	deadline := time.Now().Add(8 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = c.c.SetDeadline(deadline)
	if _, err := c.c.Write(frame); err != nil {
		return nil, err
	}
	var szb [4]byte
	if _, err := io.ReadFull(c.c, szb[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(szb[:]))
	if n < 4 || n > 64<<20 {
		return nil, fmt.Errorf("kafka: bad response size %d (is this a Kafka port, and is TLS needed?)", n)
	}
	resp := make([]byte, n)
	if _, err := io.ReadFull(c.c, resp); err != nil {
		return nil, err
	}
	if got := int32(binary.BigEndian.Uint32(resp[:4])); got != c.corr {
		return nil, fmt.Errorf("kafka: correlation id mismatch (%d != %d)", got, c.corr)
	}
	return resp[4:], nil
}

// checkVersions asks the broker what it supports and fails clearly when one of
// the versions stacktop uses is missing.
func (c *conn) checkVersions(ctx context.Context) error {
	b, err := c.call(ctx, apiVersions, 0, nil)
	if err != nil {
		return err
	}
	d := &dec{b: b}
	if code := d.i16(); code != 0 {
		return kafkaErr(code)
	}
	type rng struct{ lo, hi int16 }
	have := map[int16]rng{}
	for i, n := 0, d.arr(); i < n; i++ {
		k, lo, hi := d.i16(), d.i16(), d.i16()
		have[k] = rng{lo, hi}
	}
	if d.err != nil {
		return d.err
	}
	for api, v := range wantVersions {
		r, ok := have[api]
		if !ok || v < r.lo || v > r.hi {
			return fmt.Errorf("kafka: broker does not support %s v%d (supports %v); this stacktop is too old or too new for it", apiNames[api], v, r)
		}
	}
	return nil
}

// ---- errors ----

var kafkaErrors = map[int16]string{
	1: "OFFSET_OUT_OF_RANGE", 3: "UNKNOWN_TOPIC_OR_PARTITION", 5: "LEADER_NOT_AVAILABLE", 6: "NOT_LEADER_OR_FOLLOWER",
	7: "REQUEST_TIMED_OUT", 14: "COORDINATOR_LOAD_IN_PROGRESS", 15: "COORDINATOR_NOT_AVAILABLE", 16: "NOT_COORDINATOR",
	29: "TOPIC_AUTHORIZATION_FAILED", 30: "GROUP_AUTHORIZATION_FAILED", 31: "CLUSTER_AUTHORIZATION_FAILED",
	35: "UNSUPPORTED_VERSION",
}

func kafkaErr(code int16) error {
	if s, ok := kafkaErrors[code]; ok {
		return fmt.Errorf("kafka error %d %s", code, s)
	}
	return fmt.Errorf("kafka error %d", code)
}

// ---- requests ----

type broker struct {
	ID   int32
	Host string
	Port int32
	Rack string
}

func (b broker) addr() string { return net.JoinHostPort(b.Host, fmt.Sprint(b.Port)) }

type partition struct {
	ID       int32
	Leader   int32
	Replicas []int32
	ISR      []int32
	Err      int16
}

type topic struct {
	Name       string
	Internal   bool
	Partitions []partition
	Err        int16
}

type metadata struct {
	Brokers    []broker
	ClusterID  string
	Controller int32
	Topics     []topic
}

func (c *conn) metadata(ctx context.Context) (metadata, error) {
	var e enc
	e.i32(-1) // null topics array: every topic
	e.i8(0)   // allow_auto_topic_creation = false
	b, err := c.call(ctx, apiMetadata, verMetadata, e.b)
	if err != nil {
		return metadata{}, err
	}
	d := &dec{b: b}
	d.i32() // throttle
	var m metadata
	for i, n := 0, d.arr(); i < n; i++ {
		br := broker{ID: d.i32(), Host: d.str(), Port: d.i32()}
		br.Rack = d.str()
		m.Brokers = append(m.Brokers, br)
	}
	m.ClusterID = d.str()
	m.Controller = d.i32()
	for i, n := 0, d.arr(); i < n; i++ {
		t := topic{Err: d.i16(), Name: d.str(), Internal: d.i8() != 0}
		for j, pn := 0, d.arr(); j < pn; j++ {
			p := partition{Err: d.i16(), ID: d.i32(), Leader: d.i32()}
			for k, rn := 0, d.arr(); k < rn; k++ {
				p.Replicas = append(p.Replicas, d.i32())
			}
			for k, rn := 0, d.arr(); k < rn; k++ {
				p.ISR = append(p.ISR, d.i32())
			}
			t.Partitions = append(t.Partitions, p)
		}
		m.Topics = append(m.Topics, t)
	}
	return m, d.err
}

type tp struct {
	Topic string
	Part  int32
}

// listOffsets returns the offset at the given timestamp (-1 latest, -2 earliest)
// for partitions that the connected broker leads.
func (c *conn) listOffsets(ctx context.Context, parts []tp, ts int64) (map[tp]int64, error) {
	byTopic := map[string][]int32{}
	var order []string
	for _, p := range parts {
		if _, ok := byTopic[p.Topic]; !ok {
			order = append(order, p.Topic)
		}
		byTopic[p.Topic] = append(byTopic[p.Topic], p.Part)
	}
	var e enc
	e.i32(-1) // replica_id: a normal client
	e.i32(int32(len(order)))
	for _, t := range order {
		e.str(t)
		e.i32(int32(len(byTopic[t])))
		for _, p := range byTopic[t] {
			e.i32(p)
			e.i64(ts)
		}
	}
	b, err := c.call(ctx, apiListOffsets, verListOffsets, e.b)
	if err != nil {
		return nil, err
	}
	d := &dec{b: b}
	out := map[tp]int64{}
	for i, n := 0, d.arr(); i < n; i++ {
		name := d.str()
		for j, pn := 0, d.arr(); j < pn; j++ {
			p, code := d.i32(), d.i16()
			d.i64() // timestamp
			off := d.i64()
			if code == 0 {
				out[tp{name, p}] = off
			}
		}
	}
	return out, d.err
}

func (c *conn) listGroups(ctx context.Context) ([]string, error) {
	b, err := c.call(ctx, apiListGroups, verListGroups, nil)
	if err != nil {
		return nil, err
	}
	d := &dec{b: b}
	d.i32() // throttle
	if code := d.i16(); code != 0 {
		return nil, kafkaErr(code)
	}
	var out []string
	for i, n := 0, d.arr(); i < n; i++ {
		id := d.str()
		d.str() // protocol type
		out = append(out, id)
	}
	return out, d.err
}

func (c *conn) findCoordinator(ctx context.Context, group string) (broker, error) {
	var e enc
	e.str(group)
	e.i8(0) // key type: group
	b, err := c.call(ctx, apiFindCoordinator, verFindCoordinator, e.b)
	if err != nil {
		return broker{}, err
	}
	d := &dec{b: b}
	d.i32() // throttle
	code := d.i16()
	d.str() // error message
	br := broker{ID: d.i32(), Host: d.str(), Port: d.i32()}
	if d.err != nil {
		return broker{}, d.err
	}
	if code != 0 {
		return broker{}, kafkaErr(code)
	}
	return br, nil
}

type groupInfo struct {
	ID       string
	State    string
	Protocol string
	Members  []member
	Err      int16
}

type member struct{ ID, Client, Host string }

func (c *conn) describeGroups(ctx context.Context, groups []string) ([]groupInfo, error) {
	var e enc
	e.i32(int32(len(groups)))
	for _, g := range groups {
		e.str(g)
	}
	b, err := c.call(ctx, apiDescribeGroups, verDescribeGroups, e.b)
	if err != nil {
		return nil, err
	}
	d := &dec{b: b}
	d.i32() // throttle
	var out []groupInfo
	for i, n := 0, d.arr(); i < n; i++ {
		g := groupInfo{Err: d.i16(), ID: d.str(), State: d.str()}
		d.str() // protocol type
		g.Protocol = d.str()
		for j, mn := 0, d.arr(); j < mn; j++ {
			m := member{ID: d.str(), Client: d.str(), Host: d.str()}
			d.skipBytes() // metadata
			d.skipBytes() // assignment
			g.Members = append(g.Members, m)
		}
		out = append(out, g)
	}
	return out, d.err
}

// offsetFetch returns the committed offsets of a group for every topic it has
// commits for (null topics array). Partitions without a commit are omitted.
func (c *conn) offsetFetch(ctx context.Context, group string) (map[tp]int64, error) {
	var e enc
	e.str(group)
	e.i32(-1)
	b, err := c.call(ctx, apiOffsetFetch, verOffsetFetch, e.b)
	if err != nil {
		return nil, err
	}
	d := &dec{b: b}
	d.i32() // throttle
	out := map[tp]int64{}
	for i, n := 0, d.arr(); i < n; i++ {
		name := d.str()
		for j, pn := 0, d.arr(); j < pn; j++ {
			p, off := d.i32(), d.i64()
			d.str() // metadata
			code := d.i16()
			if code == 0 && off >= 0 {
				out[tp{name, p}] = off
			}
		}
	}
	if code := d.i16(); code != 0 && d.err == nil {
		return nil, kafkaErr(code)
	}
	return out, d.err
}
