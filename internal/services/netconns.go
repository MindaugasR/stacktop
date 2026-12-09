package services

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// TCPConns implements module.ProcFS.
func (p *ProcFS) TCPConns() ([]module.Conn, error) {
	return p.tcp.get(p.clk, func() ([]module.Conn, error) {
		var all []module.Conn
		var firstErr error
		ok := false
		for _, name := range []string{"net/tcp", "net/tcp6"} {
			b, err := p.read(name)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue // IPv6 may be disabled
			}
			conns, err := ParseTCP(b)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			ok = true
			all = append(all, conns...)
		}
		if !ok {
			return nil, firstErr
		}
		return all, nil
	})
}

// IfaceAddrs implements module.ProcFS.
func (p *ProcFS) IfaceAddrs() (map[string][]netip.Addr, error) {
	return p.addrs.get(p.clk, p.ifaceAddrs)
}

// systemIfaceAddrs asks the kernel (netlink, through the standard library; no
// process is spawned and no privileges are needed).
func systemIfaceAddrs() (map[string][]netip.Addr, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make(map[string][]netip.Addr, len(ifs))
	for _, i := range ifs {
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if pfx, err := netip.ParsePrefix(a.String()); err == nil {
				out[i.Name] = append(out[i.Name], pfx.Addr().Unmap())
			}
		}
	}
	return out, nil
}

// ParseTCP parses /proc/net/tcp or /proc/net/tcp6.
func ParseTCP(b []byte) ([]module.Conn, error) {
	var out []module.Conn
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Scan() // header
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 10 {
			continue
		}
		local, err1 := parseAddrPort(f[1])
		remote, err2 := parseAddrPort(f[2])
		st, err3 := strconv.ParseUint(f[3], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, fmt.Errorf("bad line %q", sc.Text())
		}
		c := module.Conn{Local: local, Remote: remote, State: module.ConnState(st)}
		if tx, rx, ok := strings.Cut(f[4], ":"); ok {
			c.TxQueue, _ = strconv.ParseUint(tx, 16, 64)
			c.RxQueue, _ = strconv.ParseUint(rx, 16, 64)
		}
		c.UID, _ = strconv.Atoi(f[7])
		c.Inode, _ = strconv.ParseUint(f[9], 10, 64)
		out = append(out, c)
	}
	return out, nil
}

// parseAddrPort reads "0100007F:0050" (IPv4) or a 32-hex-digit IPv6 address
// with its port. The kernel prints each 32-bit word of the address in host
// (little-endian) byte order.
func parseAddrPort(s string) (netip.AddrPort, error) {
	host, port, ok := strings.Cut(s, ":")
	if !ok {
		return netip.AddrPort{}, fmt.Errorf("no port in %q", s)
	}
	pt, err := strconv.ParseUint(port, 16, 16)
	if err != nil {
		return netip.AddrPort{}, err
	}
	raw, err := hex.DecodeString(host)
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.AddrPort{}, fmt.Errorf("bad address %q", host)
	}
	for i := 0; i+4 <= len(raw); i += 4 { // reverse every 32-bit word
		raw[i], raw[i+1], raw[i+2], raw[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	a, _ := netip.AddrFromSlice(raw)
	return netip.AddrPortFrom(a.Unmap(), uint16(pt)), nil
}
