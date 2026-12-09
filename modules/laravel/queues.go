package laravel

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/internal/resp"
)

type queueInfo struct {
	Name                     string
	Ready, Delayed, Reserved int64
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// defaultPrefix is Laravel's Redis key prefix: Str::slug(APP_NAME, '_').'_database_'.
func defaultPrefix(appName string) string {
	if appName == "" {
		appName = "laravel"
	}
	return strings.Trim(slugRe.ReplaceAllString(strings.ToLower(appName), "_"), "_") + "_database_"
}

type redisTarget struct {
	Addr, User, Pass, Prefix string
	DB                       int
}

// targetFromEnv derives the Redis connection of the queue from .env, the way
// config/database.php does.
func targetFromEnv(env map[string]string) redisTarget {
	host := get(env, "127.0.0.1", "REDIS_HOST")
	port := get(env, "6379", "REDIS_PORT")
	t := redisTarget{Addr: host + ":" + port, User: get(env, "", "REDIS_USERNAME"), Pass: get(env, "", "REDIS_PASSWORD")}
	t.Prefix = get(env, defaultPrefix(env["APP_NAME"]), "REDIS_PREFIX")
	t.DB, _ = strconv.Atoi(get(env, "0", "REDIS_DB"))
	if strings.HasPrefix(host, "/") { // unix socket
		t.Addr = host
	}
	return t
}

// readQueues counts the jobs of every queue under the prefix. It only sends
// SCAN, LLEN and ZCARD.
func readQueues(ctx context.Context, t redisTarget, only []string, limit int) ([]queueInfo, error) {
	c, err := resp.Dial(ctx, t.Addr, false, 3*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err := c.Auth(t.User, t.Pass); err != nil {
		return nil, err
	}
	if t.DB != 0 {
		if _, err := c.Do("SELECT", strconv.Itoa(t.DB)); err != nil {
			return nil, err
		}
	}
	base := t.Prefix + "queues:"
	names := map[string]bool{}
	cursor := "0"
	for i := 0; i < 50; i++ {
		v, err := c.Do("SCAN", cursor, "MATCH", escapeGlob(base)+"*", "COUNT", "500")
		if err != nil {
			return nil, err
		}
		arr, _ := v.([]any)
		if len(arr) != 2 {
			break
		}
		cursor = resp.AsString(arr[0])
		keys, _ := arr[1].([]any)
		for _, k := range keys {
			n := strings.TrimPrefix(resp.AsString(k), base)
			for _, suf := range []string{":delayed", ":reserved", ":notify"} {
				n = strings.TrimSuffix(n, suf)
			}
			if n != "" {
				names[n] = true
			}
		}
		if cursor == "0" {
			break
		}
	}
	list := make([]string, 0, len(names))
	for n := range names {
		if len(only) == 0 || contains(only, n) {
			list = append(list, n)
		}
	}
	sort.Strings(list)
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]queueInfo, 0, len(list))
	for _, n := range list {
		q := queueInfo{Name: n}
		if v, err := c.Do("LLEN", base+n); err == nil {
			q.Ready = resp.AsInt(v)
		}
		if v, err := c.Do("ZCARD", base+n+":delayed"); err == nil {
			q.Delayed = resp.AsInt(v)
		}
		if v, err := c.Do("ZCARD", base+n+":reserved"); err == nil {
			q.Reserved = resp.AsInt(v)
		}
		out = append(out, q)
	}
	return out, nil
}

func escapeGlob(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`, `]`, `\]`)
	return r.Replace(s)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func describeRedis(t redisTarget, err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "NOAUTH"), strings.Contains(s, "WRONGPASS"), strings.Contains(s, "invalid password"):
		return fmt.Sprintf("redis at %s refused the password from .env (set modules.laravel.redis_password)", t.Addr)
	case strings.Contains(s, "connection refused"), strings.Contains(s, "no such host"), strings.Contains(s, "i/o timeout"):
		return fmt.Sprintf("cannot reach redis at %s (from REDIS_HOST); if the name only exists inside Docker, set modules.laravel.redis_addr", t.Addr)
	}
	return s
}
