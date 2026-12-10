package laravel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// parseEnv reads a .env file: KEY=VALUE lines, optional `export`, quotes and
// trailing comments. Variable references (${X}) are left as they are.
func parseEnv(text string) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || line[0] == '#' {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch {
		case len(v) >= 2 && (v[0] == '"' || v[0] == '\''):
			if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
				v = v[1 : 1+end]
			}
		default:
			if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
		}
		out[k] = v
	}
	return out
}

// get returns the first non-empty value among keys ("null" counts as empty, as in Laravel).
func get(env map[string]string, def string, keys ...string) string {
	for _, k := range keys {
		if v := env[k]; v != "" && v != "null" && v != "(null)" {
			return v
		}
	}
	return def
}

// packages lists the Laravel first-party packages stacktop mentions.
var interesting = map[string]string{
	"laravel/horizon": "horizon", "laravel/pulse": "pulse", "laravel/telescope": "telescope", "laravel/octane": "octane",
	"laravel/reverb": "reverb", "laravel/sanctum": "sanctum", "laravel/passport": "passport", "laravel/scout": "scout",
	"livewire/livewire": "livewire", "inertiajs/inertia-laravel": "inertia", "spatie/laravel-permission": "permission",
}

type composerInfo struct {
	Framework string   // laravel/framework version
	Packages  []string // interesting packages, sorted
	PHP       string
}

// readComposer extracts the framework version and notable packages from composer.lock.
func readComposer(dir string) composerInfo {
	var info composerInfo
	b, err := os.ReadFile(filepath.Join(dir, "composer.lock"))
	if err != nil {
		return info
	}
	var lock struct {
		Packages []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"packages"`
		PlatformOverrides map[string]string `json:"platform-overrides"`
	}
	if json.Unmarshal(b, &lock) != nil {
		return info
	}
	set := map[string]bool{}
	for _, p := range lock.Packages {
		if p.Name == "laravel/framework" {
			info.Framework = strings.TrimPrefix(p.Version, "v")
		}
		if label, ok := interesting[p.Name]; ok {
			set[label] = true
		}
	}
	for l := range set {
		info.Packages = append(info.Packages, l)
	}
	sort.Strings(info.Packages)
	info.PHP = lock.PlatformOverrides["php"]
	return info
}
