package laravel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	gosql "github.com/go-sql-driver/mysql"
)

// appDB is what the module reads from the application's own database: the
// `jobs` and `failed_jobs` tables of the database queue driver and Laravel
// Telescope's entries. It only ever runs SELECT.
type appDB interface {
	HasTable(ctx context.Context, name string) (bool, error)
	// JobQueues counts the jobs of the database queue per queue.
	JobQueues(ctx context.Context, table string, now time.Time) ([]queueInfo, error)
	// FailedJobs is the number of rows and the newest ones.
	FailedJobs(ctx context.Context, table string, limit int) (int64, []failedJob, error)
	// Telescope returns the newest entries of one type, newest first.
	Telescope(ctx context.Context, table, typ string, limit int) ([]teleEntry, error)
	// Migrations lists the migration names the database has run, and the last batch.
	Migrations(ctx context.Context, table string) ([]string, int64, error)
	// Sessions counts the rows of the sessions table, those active since the
	// given unix time, and the distinct logged-in users among them.
	Sessions(ctx context.Context, table string, since int64) (sessionStats, error)
	// Batches returns the newest job batches.
	Batches(ctx context.Context, table string, limit int) ([]batch, error)
	Close() error
}

type sessionStats struct{ Total, Active, Users int64 }

type batch struct {
	Name           string
	Total, Pending int64
	Failed         int64
	Cancelled      bool
	Finished       bool
	Created        int64 // unix
}

type failedJob struct {
	ID        string
	Queue     string
	Job       string
	Exception string // first line
	FailedAt  string
}

type teleEntry struct {
	Seq     int64
	Created string
	Content map[string]any
}

// openDB is replaced by tests.
var openDB = func(dsn string) (appDB, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	db.SetConnMaxLifetime(time.Minute)
	return &sqlDB{db: db}, nil
}

type sqlDB struct{ db *sql.DB }

func (s *sqlDB) Close() error { return s.db.Close() }

var identRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

// noTable reports MySQL's "table doesn't exist" (error 1146): the app simply
// does not use that feature, which is not a failure.
func noTable(err error) bool {
	var me *gosql.MySQLError
	return errors.As(err, &me) && me.Number == 1146
}

// ident checks a table name taken from the configuration.
func ident(name string) (string, error) {
	if !identRe.MatchString(name) {
		return "", fmt.Errorf("invalid table name %q", name)
	}
	return "`" + name + "`", nil
}

func (s *sqlDB) HasTable(ctx context.Context, name string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", name).Scan(&n)
	return n > 0, err
}

func (s *sqlDB) JobQueues(ctx context.Context, table string, now time.Time) ([]queueInfo, error) {
	t, err := ident(table)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT queue, "+
		"COALESCE(SUM(reserved_at IS NULL AND available_at <= ?), 0), "+
		"COALESCE(SUM(reserved_at IS NULL AND available_at > ?), 0), "+
		"COALESCE(SUM(reserved_at IS NOT NULL), 0) FROM "+t+" GROUP BY queue", now.Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []queueInfo
	for rows.Next() {
		var q queueInfo
		if err := rows.Scan(&q.Name, &q.Ready, &q.Delayed, &q.Reserved); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *sqlDB) FailedJobs(ctx context.Context, table string, limit int) (int64, []failedJob, error) {
	t, err := ident(table)
	if err != nil {
		return 0, nil, err
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+t).Scan(&total); err != nil {
		return 0, nil, err
	}
	// The payload can be huge: only its displayName is pulled out.
	rows, err := s.db.QueryContext(ctx, "SELECT id, queue, COALESCE(JSON_UNQUOTE(JSON_EXTRACT(payload, '$.displayName')), ''), "+
		"LEFT(exception, 600), failed_at FROM "+t+" ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return total, nil, err
	}
	defer rows.Close()
	var out []failedJob
	for rows.Next() {
		var f failedJob
		var exc, at sql.NullString
		if err := rows.Scan(&f.ID, &f.Queue, &f.Job, &exc, &at); err != nil {
			return total, nil, err
		}
		f.Exception, _, _ = strings.Cut(exc.String, "\n")
		f.FailedAt = at.String
		out = append(out, f)
	}
	return total, out, rows.Err()
}

func (s *sqlDB) Telescope(ctx context.Context, table, typ string, limit int) ([]teleEntry, error) {
	t, err := ident(table)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT sequence, created_at, content FROM "+t+" WHERE type = ? ORDER BY sequence DESC LIMIT ?", typ, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []teleEntry
	for rows.Next() {
		var e teleEntry
		var at sql.NullString
		var content string
		if err := rows.Scan(&e.Seq, &at, &content); err != nil {
			return nil, err
		}
		e.Created = at.String
		if json.Unmarshal([]byte(content), &e.Content) != nil {
			continue
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *sqlDB) Migrations(ctx context.Context, table string) ([]string, int64, error) {
	t, err := ident(table)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT migration, batch FROM "+t)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var names []string
	var last int64
	for rows.Next() {
		var n string
		var b int64
		if err := rows.Scan(&n, &b); err != nil {
			return nil, 0, err
		}
		names = append(names, n)
		last = max(last, b)
	}
	return names, last, rows.Err()
}

func (s *sqlDB) Sessions(ctx context.Context, table string, since int64) (sessionStats, error) {
	var st sessionStats
	t, err := ident(table)
	if err != nil {
		return st, err
	}
	err = s.db.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(SUM(last_activity >= ?), 0), "+
		"COUNT(DISTINCT CASE WHEN last_activity >= ? THEN user_id END) FROM "+t, since, since).Scan(&st.Total, &st.Active, &st.Users)
	return st, err
}

func (s *sqlDB) Batches(ctx context.Context, table string, limit int) ([]batch, error) {
	t, err := ident(table)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT name, total_jobs, pending_jobs, failed_jobs, cancelled_at IS NOT NULL, finished_at IS NOT NULL, created_at FROM "+t+" ORDER BY created_at DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []batch
	for rows.Next() {
		var b batch
		if err := rows.Scan(&b.Name, &b.Total, &b.Pending, &b.Failed, &b.Cancelled, &b.Finished, &b.Created); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// dbDSN builds the connection from the project's .env; config keys (db_host,
// db_port, db_socket, db_database, db_username, db_password, db_connection)
// win. Only MySQL and MariaDB are spoken. The second result is the target
// without secrets, for messages.
func dbDSN(env map[string]string, o func(key string) string) (string, string, error) {
	conn := strings.ToLower(get(env, "mysql", "DB_CONNECTION"))
	if v := o("db_connection"); v != "" {
		conn = strings.ToLower(v)
	}
	if conn != "mysql" && conn != "mariadb" {
		return "", "", fmt.Errorf("database connection is %q; only mysql and mariadb are read", conn)
	}
	pick := func(cfg, def string, keys ...string) string {
		if v := o(cfg); v != "" {
			return v
		}
		return get(env, def, keys...)
	}
	cfg := gosql.NewConfig()
	cfg.User = pick("db_username", "root", "DB_USERNAME")
	cfg.Passwd = pick("db_password", "", "DB_PASSWORD")
	cfg.DBName = pick("db_database", "", "DB_DATABASE")
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 3*time.Second, 8*time.Second, 3*time.Second
	cfg.ConnectionAttributes = "program_name:stacktop"
	var shown string
	if sock := pick("db_socket", "", "DB_SOCKET"); sock != "" {
		cfg.Net, cfg.Addr = "unix", sock
		shown = sock
	} else {
		cfg.Net = "tcp"
		cfg.Addr = net.JoinHostPort(pick("db_host", "127.0.0.1", "DB_HOST"), pick("db_port", "3306", "DB_PORT"))
		shown = cfg.Addr
	}
	if cfg.DBName == "" {
		return "", "", errors.New("no DB_DATABASE in .env")
	}
	return cfg.FormatDSN(), shown + "/" + cfg.DBName, nil
}

// ---- helpers for Telescope entries ----

func str(m map[string]any, k string) string {
	switch v := m[k].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

func num(m map[string]any, k string) float64 {
	switch v := m[k].(type) {
	case float64:
		return v
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}

// clock turns a database timestamp into HH:MM:SS (or the date when old).
func clock(ts string, loc *time.Location, now time.Time) string {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", ts, loc)
	if err != nil {
		return ts
	}
	t = t.In(now.Location())
	if now.Sub(t) > 20*time.Hour {
		return t.Format("01-02 15:04")
	}
	return t.Format("15:04:05")
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
