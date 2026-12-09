package services

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"golang.org/x/sys/unix"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// The kernel's sock_diag netlink interface is what `ss -i` reads: per-socket
// TCP counters, including the bytes moved. It needs no privileges for TCP and
// no process is spawned; we talk to the kernel directly.

const (
	inetDiagInfo  = 2 // INET_DIAG_INFO attribute: struct tcp_info
	diagMsgLen    = 72
	reqLen        = unix.NLMSG_HDRLEN + 56
	tcpInfoRecv   = 128 // offsets in struct tcp_info (Linux >= 4.1)
	tcpInfoAcked  = 120
	tcpInfoMinLen = tcpInfoRecv + 8
	diagTimeout   = 500 * time.Millisecond
	maxDiagBytes  = 8 << 20 // a safety cap on what one dump may read
)

// liveStates is the set of TCP states of open connections (not LISTEN, which
// carries no data, and not TIME_WAIT, of which a busy server has thousands).
const liveStates = 1<<module.StateEstablished | 1<<module.StateSynSent | 1<<module.StateSynRecv |
	1<<module.StateFinWait1 | 1<<module.StateFinWait2 | 1<<module.StateCloseWait |
	1<<module.StateLastAck | 1<<module.StateClosing

// TCPBytes implements module.ProcFS.
func (p *ProcFS) TCPBytes() ([]module.ConnBytes, error) {
	return p.bytes.get(p.clk, p.tcpBytes)
}

// systemTCPBytes asks the kernel for every live IPv4 and IPv6 TCP socket.
func systemTCPBytes() ([]module.ConnBytes, error) {
	var all []module.ConnBytes
	var firstErr error
	ok := false
	for _, fam := range []uint8{unix.AF_INET, unix.AF_INET6} {
		c, err := dumpTCP(fam)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		ok = true
		all = append(all, c...)
	}
	if !ok {
		return nil, firstErr
	}
	return all, nil
}

func dumpTCP(family uint8) ([]module.ConnBytes, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_INET_DIAG)
	if err != nil {
		return nil, fmt.Errorf("sock_diag: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	tv := unix.NsecToTimeval(int64(diagTimeout))
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
	if err := unix.Sendto(fd, diagRequest(family), 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, fmt.Errorf("sock_diag: %w", err)
	}
	var out []module.ConnBytes
	buf := make([]byte, 64<<10)
	read := 0
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			return nil, fmt.Errorf("sock_diag: %w", err)
		}
		if read += n; read > maxDiagBytes {
			return out, nil // enough; a server with this many sockets is not a table anyone reads
		}
		conns, done, err := parseDiag(buf[:n])
		out = append(out, conns...)
		if err != nil {
			return nil, err
		}
		if done {
			return out, nil
		}
	}
}

// diagRequest builds a SOCK_DIAG_BY_FAMILY dump request for TCP sockets in
// liveStates, asking for the tcp_info extension.
func diagRequest(family uint8) []byte {
	b := make([]byte, reqLen)
	le := binary.NativeEndian
	le.PutUint32(b[0:], reqLen)
	le.PutUint16(b[4:], unix.SOCK_DIAG_BY_FAMILY)
	le.PutUint16(b[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	b[16] = family                  // inet_diag_req_v2.sdiag_family
	b[17] = unix.IPPROTO_TCP        // sdiag_protocol
	b[18] = 1 << (inetDiagInfo - 1) // idiag_ext
	le.PutUint32(b[20:], liveStates)
	return b // the sockid that follows stays zero: match every socket
}

// parseDiag reads the netlink messages in b. done is true at NLMSG_DONE.
func parseDiag(b []byte) (conns []module.ConnBytes, done bool, err error) {
	le := binary.NativeEndian
	for len(b) >= unix.NLMSG_HDRLEN {
		n := int(le.Uint32(b[0:]))
		if n < unix.NLMSG_HDRLEN || n > len(b) {
			return conns, false, errors.New("sock_diag: truncated message")
		}
		typ, body := le.Uint16(b[4:]), b[unix.NLMSG_HDRLEN:n]
		switch typ {
		case unix.NLMSG_DONE:
			return conns, true, nil
		case unix.NLMSG_ERROR:
			if len(body) >= 4 {
				if code := int32(le.Uint32(body)); code != 0 {
					return conns, false, fmt.Errorf("sock_diag: %w", unix.Errno(-code))
				}
			}
		case unix.SOCK_DIAG_BY_FAMILY:
			if c, ok := parseDiagMsg(body); ok {
				conns = append(conns, c)
			}
		}
		adv := (n + 3) &^ 3 // messages are 4-byte aligned
		if adv >= len(b) {
			break
		}
		b = b[adv:]
	}
	return conns, false, nil
}

// parseDiagMsg reads one struct inet_diag_msg and its attributes.
func parseDiagMsg(body []byte) (module.ConnBytes, bool) {
	if len(body) < diagMsgLen {
		return module.ConnBytes{}, false
	}
	le := binary.NativeEndian
	family, state := body[0], body[1]
	addr := func(raw []byte) netip.Addr {
		if family == unix.AF_INET {
			return netip.AddrFrom4([4]byte(raw[:4]))
		}
		return netip.AddrFrom16([16]byte(raw[:16])).Unmap()
	}
	c := module.ConnBytes{
		Local:  netip.AddrPortFrom(addr(body[8:24]), binary.BigEndian.Uint16(body[4:])),
		Remote: netip.AddrPortFrom(addr(body[24:40]), binary.BigEndian.Uint16(body[6:])),
		State:  module.ConnState(state),
		UID:    int(le.Uint32(body[64:])),
		Inode:  uint64(le.Uint32(body[68:])),
	}
	attrs := body[diagMsgLen:]
	for len(attrs) >= 4 { // struct rtattr: len, type, payload
		l, t := int(le.Uint16(attrs[0:])), le.Uint16(attrs[2:])
		if l < 4 || l > len(attrs) {
			break
		}
		if t == inetDiagInfo && l-4 >= tcpInfoMinLen {
			info := attrs[4:l]
			c.BytesSent, c.BytesRecv = le.Uint64(info[tcpInfoAcked:]), le.Uint64(info[tcpInfoRecv:])
			c.HaveBytes = true
		}
		adv := (l + 3) &^ 3
		if adv >= len(attrs) {
			break
		}
		attrs = attrs[adv:]
	}
	return c, true
}
