package caddy

import (
	"bufio"
	"strconv"
	"strings"
)

// sample is one line of the Prometheus text format.
type sample struct {
	name   string
	labels string // raw "{...}" contents
	value  float64
}

func parseMetrics(body string) []sample {
	var out []sample
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		var name, labels, rest string
		if i := strings.IndexByte(line, '{'); i >= 0 {
			j := strings.LastIndexByte(line, '}')
			if j < i {
				continue
			}
			name, labels, rest = line[:i], line[i+1:j], strings.TrimSpace(line[j+1:])
		} else {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			name, rest = f[0], f[1]
		}
		if f := strings.Fields(rest); len(f) > 0 {
			if v, err := strconv.ParseFloat(f[0], 64); err == nil {
				out = append(out, sample{name, labels, v})
			}
		}
	}
	return out
}

// metrics is what stacktop reads from Caddy's /metrics.
type metrics struct {
	Requests   float64 // total HTTP requests handled; HasHTTP tells whether it exists
	DurSum     float64 // seconds
	InFlight   float64
	HasHTTP    bool
	RSS        float64
	CPUSeconds float64
	Goroutines float64
	OpenFDs    float64
	HasProcess bool
}

func summarize(samples []sample) metrics {
	var m metrics
	for _, s := range samples {
		switch s.name {
		case "caddy_http_request_duration_seconds_count":
			m.Requests += s.value
			m.HasHTTP = true
		case "caddy_http_request_duration_seconds_sum":
			m.DurSum += s.value
		case "caddy_http_requests_in_flight":
			m.InFlight += s.value
			m.HasHTTP = true
		case "process_resident_memory_bytes":
			m.RSS, m.HasProcess = s.value, true
		case "process_cpu_seconds_total":
			m.CPUSeconds = s.value
		case "go_goroutines":
			m.Goroutines = s.value
		case "process_open_fds":
			m.OpenFDs = s.value
		}
	}
	return m
}
