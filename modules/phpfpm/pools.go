package phpfpm

import (
	"bufio"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// pool is one [section] of a php-fpm pool configuration file.
type pool struct {
	Name        string `json:"name"`    // section name
	Label       string `json:"label"`   // "php8.1/www" when the version is known
	Listen      string `json:"listen"`  // unix socket path or host:port
	StatusPath  string `json:"status"`  // pm.status_path; empty = status page disabled
	SlowLog     string `json:"slowlog"` // slowlog path (empty = none)
	AccessLog   string `json:"access"`  // access.log path (empty = none)
	ErrorLog    string `json:"errors"`  // error log: pool php error_log, else the global one
	MaxChildren int    `json:"max"`     // pm.max_children
	File        string `json:"file"`
}

var versionRe = regexp.MustCompile(`/php/?(\d+\.\d+)/|php-?(\d+\.\d+)`)

// parsePools reads the pools of one configuration file. globals ($pool in
// paths) are expanded for slowlog.
func parsePools(path string, data []byte) []pool {
	var pools []pool
	var cur *pool
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := strings.TrimSpace(line[1 : len(line)-1])
			if strings.EqualFold(name, "global") {
				cur = nil
				continue
			}
			pools = append(pools, pool{Name: name, File: path})
			cur = &pools[len(pools)-1]
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok || cur == nil {
			continue
		}
		key, val = strings.TrimSpace(key), unquote(stripComment(val))
		switch key {
		case "listen":
			cur.Listen = val
		case "pm.status_path":
			cur.StatusPath = val
		case "slowlog":
			cur.SlowLog = strings.ReplaceAll(val, "$pool", cur.Name)
		case "access.log":
			if strings.HasPrefix(val, "/") {
				cur.AccessLog = strings.ReplaceAll(val, "$pool", cur.Name)
			}
		case "php_admin_value[error_log]", "php_value[error_log]":
			cur.ErrorLog = val
		case "pm.max_children":
			cur.MaxChildren, _ = strconv.Atoi(val)
		}
	}
	version := ""
	if m := versionRe.FindStringSubmatch(path); m != nil {
		version = m[1] + m[2]
	}
	for i := range pools {
		pools[i].Label = pools[i].Name
		if version != "" {
			pools[i].Label = "php" + version + "/" + pools[i].Name
		}
	}
	return pools
}

// stripComment removes a trailing "; comment" (php-fpm uses INI syntax).
func stripComment(s string) string {
	if i := strings.Index(s, " ;"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

func encodePools(p []pool) string {
	b, _ := json.Marshal(p)
	return string(b)
}

func decodePools(s string) ([]pool, error) {
	var p []pool
	if s == "" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		return nil, fmt.Errorf("pools: %w", err)
	}
	return p, nil
}
