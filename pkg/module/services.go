package module

import (
	"context"
	"net/netip"
	"time"
)

// Services are shared by all modules so the same work is never done twice.
type Services interface {
	// Tail follows a file from its end (unless opts.FromStart), surviving
	// rotation and truncation. One inotify watch per file; several callers
	// get the same lines fanned out. The channel closes when ctx is done.
	// A slow reader loses lines instead of blocking others.
	Tail(ctx context.Context, path string, opts TailOptions) (<-chan Line, error)
	// Proc gives cached /proc readers.
	Proc() ProcFS
	// Mask redacts secrets from s (see SPEC §11).
	Mask(s string) string
	// Clock is mockable in tests.
	Clock() Clock
}

// TailOptions configure Services.Tail.
type TailOptions struct {
	FromStart bool // read the existing content first (default: from the end)
	Buffer    int  // channel capacity; 0 means a default
}

// Line is one line read from a tailed file.
type Line struct {
	Path string
	Text string
	Time time.Time // when stacktop read it
}

// Clock abstracts time.
type Clock interface {
	Now() time.Time
}

// ProcFS reads /proc and /sys. Counters are cumulative; callers compute rates.
type ProcFS interface {
	Stat() (ProcStat, error)
	MemInfo() (MemInfo, error)
	LoadAvg() (LoadAvg, error)
	Uptime() (time.Duration, error)
	NetDev() ([]NetIface, error)
	DiskStats() ([]DiskStat, error)
	Mounts() ([]Mount, error)
	Statfs(path string) (FSUsage, error)
	Hostname() (string, error)
	// CPUInfo reads /proc/cpuinfo: model name and current clock per logical CPU.
	CPUInfo() (CPUInfo, error)
	// TCPConns reads /proc/net/tcp and /proc/net/tcp6: every TCP socket of
	// this network namespace, listeners included.
	TCPConns() ([]Conn, error)
	// TCPBytes asks the kernel (sock_diag, the source of `ss -i`) for the bytes
	// moved by every open TCP connection. No privileges needed for TCP.
	TCPBytes() ([]ConnBytes, error)
	// IfaceAddrs maps interface name to its IP addresses.
	IfaceAddrs() (map[string][]netip.Addr, error)
	// Processes reads /proc/[pid]/stat for every process.
	Processes() ([]Process, error)
}

// Process is one /proc/[pid]/stat entry. Times are cumulative clock ticks.
type Process struct {
	PID      int
	Comm     string
	State    byte
	UTime    uint64
	STime    uint64
	Threads  int
	RSSPages uint64
}

// CPUTimes are cumulative jiffies.
type CPUTimes struct {
	User, Nice, System, Idle, IOWait, IRQ, SoftIRQ, Steal uint64
}

// Total is the sum of all counted fields.
func (c CPUTimes) Total() uint64 {
	return c.User + c.Nice + c.System + c.Idle + c.IOWait + c.IRQ + c.SoftIRQ + c.Steal
}

// Busy is Total minus idle time (idle + iowait).
func (c CPUTimes) Busy() uint64 { return c.Total() - c.Idle - c.IOWait }

// ProcStat is /proc/stat.
type ProcStat struct {
	Total CPUTimes
	Cores []CPUTimes
}

// MemInfo is /proc/meminfo, in bytes.
type MemInfo struct {
	Total, Free, Available, Buffers, Cached uint64
	SwapTotal, SwapFree                     uint64
}

// LoadAvg is /proc/loadavg.
type LoadAvg struct{ One, Five, Fifteen float64 }

// NetIface is a row of /proc/net/dev (cumulative).
type NetIface struct {
	Name                 string
	RxBytes, TxBytes     uint64
	RxPackets, TxPackets uint64
	RxErrs, TxErrs       uint64
}

// DiskStat is a row of /proc/diskstats (cumulative). Sectors are 512 bytes.
type DiskStat struct {
	Name                      string
	Reads, Writes             uint64
	ReadSectors, WriteSectors uint64
	IOMillis                  uint64 // time spent doing I/O
}

// Mount is an entry of /proc/mounts.
type Mount struct{ Device, Path, FSType string }

// FSUsage is the result of statfs, in bytes.
type FSUsage struct{ Total, Free, Avail uint64 }

// CPUInfo is /proc/cpuinfo condensed: the model name and the current clock of
// every logical CPU (0 where the kernel does not report it, e.g. some VMs).
type CPUInfo struct {
	Model string
	MHz   []float64
}

// ConnState is the TCP state of a socket, numbered like the kernel does.
type ConnState uint8

// TCP states (include/net/tcp_states.h).
const (
	StateEstablished ConnState = 0x01 + iota
	StateSynSent
	StateSynRecv
	StateFinWait1
	StateFinWait2
	StateTimeWait
	StateClose
	StateCloseWait
	StateLastAck
	StateListen
	StateClosing
)

var connStateNames = [...]string{"", "ESTABLISHED", "SYN_SENT", "SYN_RECV", "FIN_WAIT1", "FIN_WAIT2",
	"TIME_WAIT", "CLOSE", "CLOSE_WAIT", "LAST_ACK", "LISTEN", "CLOSING"}

func (s ConnState) String() string {
	if int(s) < len(connStateNames) && s > 0 {
		return connStateNames[s]
	}
	return "UNKNOWN"
}

// Live reports whether the state is one of an open (or opening, or closing)
// connection, as opposed to a listener or a socket that is finished.
func (s ConnState) Live() bool {
	switch s {
	case StateEstablished, StateSynSent, StateSynRecv, StateFinWait1, StateFinWait2,
		StateCloseWait, StateLastAck, StateClosing:
		return true
	}
	return false
}

// Conn is one TCP socket.
type Conn struct {
	Local, Remote    netip.AddrPort
	State            ConnState
	TxQueue, RxQueue uint64 // bytes waiting in the send / receive queue
	UID              int
	Inode            uint64
}

// ConnBytes is an open TCP connection with its cumulative byte counters.
type ConnBytes struct {
	Local, Remote        netip.AddrPort
	State                ConnState
	BytesSent, BytesRecv uint64 // BytesSent counts bytes the peer acknowledged
	HaveBytes            bool   // false on kernels that do not report them
	UID                  int
	Inode                uint64
}
