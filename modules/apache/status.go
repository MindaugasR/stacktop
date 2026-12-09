package apache

import (
	"strconv"
	"strings"
)

// status is the machine-readable mod_status page (`server-status?auto`).
type status struct {
	Version       string
	MPM           string
	Uptime        float64 // seconds
	TotalAccesses float64
	TotalKBytes   float64
	CPULoad       float64 // percent
	Busy, Idle    int
	HasWorkers    bool
	Scoreboard    string
	Load1, Load5  float64
	Load15        float64
	HasLoad       bool
	Restart       int // ParentServerConfigGeneration
	Raw           map[string]string
}

// parseStatus reads "Key: value" lines. Unknown keys are kept in Raw.
func parseStatus(body string) (status, bool) {
	s := status{Raw: map[string]string{}}
	for _, line := range strings.Split(body, "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		s.Raw[k] = v
		f, _ := strconv.ParseFloat(v, 64)
		n, _ := strconv.Atoi(v)
		switch k {
		case "ServerVersion":
			s.Version = v
		case "ServerMPM":
			s.MPM = v
		case "Uptime":
			s.Uptime = f
		case "Total Accesses":
			s.TotalAccesses = f
		case "Total kBytes":
			s.TotalKBytes = f
		case "CPULoad":
			s.CPULoad = f
		case "BusyWorkers", "BusyServers":
			s.Busy, s.HasWorkers = n, true
		case "IdleWorkers", "IdleServers":
			s.Idle, s.HasWorkers = n, true
		case "Scoreboard":
			s.Scoreboard = v
		case "Load1":
			s.Load1, s.HasLoad = f, true
		case "Load5":
			s.Load5 = f
		case "Load15":
			s.Load15 = f
		case "ParentServerConfigGeneration":
			s.Restart = n
		}
	}
	_, ok := s.Raw["Total Accesses"]
	return s, ok || s.Scoreboard != ""
}

// scoreboardLegend maps scoreboard characters to their meaning, in display order.
var scoreboardLegend = []struct {
	Char  byte
	Name  string
	Sever int // 0 none
}{
	{'_', "waiting", 0}, {'W', "sending", 0}, {'R', "reading request", 0}, {'K', "keepalive", 0},
	{'D', "dns lookup", 0}, {'C', "closing", 0}, {'L', "logging", 0}, {'G', "finishing", 0},
	{'I', "idle cleanup", 0}, {'S', "starting", 0}, {'.', "open slot", 0},
}

// countScoreboard counts workers per state.
func countScoreboard(sb string) map[byte]int {
	m := map[byte]int{}
	for i := 0; i < len(sb); i++ {
		m[sb[i]]++
	}
	return m
}
