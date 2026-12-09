package services

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// diagMsg builds one netlink SOCK_DIAG_BY_FAMILY message the way the kernel does.
func diagMsg(family, state uint8, sport, dport uint16, src, dst []byte, sent, recv uint64, withInfo bool) []byte {
	le := binary.NativeEndian
	body := make([]byte, diagMsgLen)
	body[0], body[1] = family, state
	binary.BigEndian.PutUint16(body[4:], sport)
	binary.BigEndian.PutUint16(body[6:], dport)
	copy(body[8:], src)
	copy(body[24:], dst)
	le.PutUint32(body[64:], 1000)
	le.PutUint32(body[68:], 4711)
	// an unrelated attribute first, so the parser has to skip it (INET_DIAG_TOS = 3)
	body = append(body, 5, 0, 3, 0, 0x10, 0, 0, 0)
	if withInfo {
		info := make([]byte, 232) // a modern tcp_info is this long
		le.PutUint64(info[tcpInfoAcked:], sent)
		le.PutUint64(info[tcpInfoRecv:], recv)
		attr := make([]byte, 4)
		le.PutUint16(attr[0:], uint16(4+len(info)))
		le.PutUint16(attr[2:], inetDiagInfo)
		body = append(body, append(attr, info...)...)
	}
	return netlinkMsg(unix.SOCK_DIAG_BY_FAMILY, body)
}

func netlinkMsg(typ uint16, body []byte) []byte {
	le := binary.NativeEndian
	n := unix.NLMSG_HDRLEN + len(body)
	b := make([]byte, (n+3)&^3)
	le.PutUint32(b[0:], uint32(n))
	le.PutUint16(b[4:], typ)
	copy(b[unix.NLMSG_HDRLEN:], body)
	return b
}

func TestParseDiag(t *testing.T) {
	v6src := net.ParseIP("2001:db8::5").To16()
	v6dst := net.ParseIP("2001:db8::99").To16()
	buf := append(diagMsg(unix.AF_INET, 1, 443, 51322, []byte{10, 0, 0, 5}, []byte{203, 0, 113, 7}, 1500, 250000, true), diagMsg(unix.AF_INET6, 1, 443, 50000, v6src, v6dst, 7, 9, true)...)
	buf = append(buf, diagMsg(unix.AF_INET, 2, 40000, 80, []byte{10, 0, 0, 5}, []byte{93, 184, 216, 34}, 0, 0, false)...)
	buf = append(buf, netlinkMsg(unix.NLMSG_DONE, make([]byte, 4))...)

	conns, done, err := parseDiag(buf)
	if err != nil || !done || len(conns) != 3 {
		t.Fatalf("%v %v %d", err, done, len(conns))
	}
	c := conns[0]
	if c.Local.String() != "10.0.0.5:443" || c.Remote.String() != "203.0.113.7:51322" || c.State != module.StateEstablished ||
		c.BytesSent != 1500 || c.BytesRecv != 250000 || !c.HaveBytes || c.UID != 1000 || c.Inode != 4711 {
		t.Errorf("%+v", c)
	}
	if conns[1].Local.String() != "[2001:db8::5]:443" || conns[1].Remote.String() != "[2001:db8::99]:50000" || conns[1].BytesRecv != 9 {
		t.Errorf("ipv6: %+v", conns[1])
	}
	if conns[2].HaveBytes || conns[2].State != module.StateSynSent {
		t.Errorf("a socket without tcp_info has no byte counters: %+v", conns[2])
	}
}

func TestParseDiagErrorsAndGarbage(t *testing.T) {
	// the kernel refused: NLMSG_ERROR with -EPERM
	body := make([]byte, 4)
	code := int32(unix.EPERM)
	binary.NativeEndian.PutUint32(body, uint32(-code))
	_, _, err := parseDiag(netlinkMsg(unix.NLMSG_ERROR, body))
	if !errors.Is(err, unix.EPERM) {
		t.Errorf("err = %v", err)
	}
	// a length field that points past the buffer must not panic or loop
	bad := netlinkMsg(unix.SOCK_DIAG_BY_FAMILY, make([]byte, 80))
	binary.NativeEndian.PutUint32(bad[0:], 9999)
	if _, _, err := parseDiag(bad); err == nil {
		t.Error("truncated message must be an error")
	}
	// a message too short to be an inet_diag_msg is skipped
	if c, _, err := parseDiag(netlinkMsg(unix.SOCK_DIAG_BY_FAMILY, make([]byte, 10))); err != nil || len(c) != 0 {
		t.Errorf("%v %v", c, err)
	}
	// an attribute with a bogus length ends attribute parsing without a panic
	msg := diagMsg(unix.AF_INET, 1, 1, 2, []byte{1, 2, 3, 4}, []byte{5, 6, 7, 8}, 1, 2, true)
	binary.NativeEndian.PutUint16(msg[unix.NLMSG_HDRLEN+diagMsgLen+8:], 60000) // the info attribute's length
	if c, _, err := parseDiag(msg); err != nil || len(c) != 1 || c[0].HaveBytes {
		t.Errorf("%v %v", c, err)
	}
	if c, done, err := parseDiag(nil); c != nil || done || err != nil {
		t.Error("empty input")
	}
}

func TestDiagRequestLayout(t *testing.T) {
	r := diagRequest(unix.AF_INET6)
	le := binary.NativeEndian
	if len(r) != 72 || le.Uint32(r) != 72 || le.Uint16(r[4:]) != unix.SOCK_DIAG_BY_FAMILY ||
		le.Uint16(r[6:]) != unix.NLM_F_REQUEST|unix.NLM_F_DUMP {
		t.Errorf("header: % x", r[:16])
	}
	if r[16] != unix.AF_INET6 || r[17] != unix.IPPROTO_TCP || r[18] != 1<<(inetDiagInfo-1) {
		t.Errorf("request: % x", r[16:24])
	}
	st := le.Uint32(r[20:])
	if st&(1<<module.StateEstablished) == 0 || st&(1<<module.StateListen) != 0 || st&(1<<module.StateTimeWait) != 0 {
		t.Errorf("states = %#x", st)
	}
}

// TestSystemTCPBytesAgainstTheKernel moves real bytes over loopback and checks
// that sock_diag reports them. It is skipped where the kernel offers no sock_diag
// (some sandboxes).
func TestSystemTCPBytesAgainstTheKernel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback:", err)
	}
	defer ln.Close()
	const total = 100_000
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.CopyN(io.Discard, c, total)
		time.Sleep(300 * time.Millisecond) // keep the connection open while the test looks
	}()
	cl, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	if _, err := cl.Write(make([]byte, total)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)

	conns, err := systemTCPBytes()
	if err != nil {
		t.Skip("sock_diag unavailable:", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	var server, client *module.ConnBytes
	for i := range conns {
		c := &conns[i]
		switch {
		case int(c.Local.Port()) == port && c.Remote.Addr().IsLoopback():
			server = c
		case int(c.Remote.Port()) == port && c.Local.Addr().IsLoopback():
			client = c
		}
	}
	if server == nil || client == nil {
		t.Fatalf("both ends of the connection should be listed (%d sockets)", len(conns))
	}
	if !server.HaveBytes || server.BytesRecv < total {
		t.Errorf("server received %d, want >= %d", server.BytesRecv, total)
	}
	if !client.HaveBytes || client.BytesSent < total {
		t.Errorf("client sent %d, want >= %d", client.BytesSent, total)
	}
	<-done
}
