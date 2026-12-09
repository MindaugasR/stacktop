package mysql

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"os/user"
	"strings"
	"time"

	gosql "github.com/go-sql-driver/mysql"
)

// db is what the module needs from a MySQL/MariaDB server. The real one talks
// SQL; tests use a fake. Everything here only reads.
type db interface {
	// Status is SHOW GLOBAL STATUS.
	Status(ctx context.Context) (map[string]string, error)
	// Variables is SHOW GLOBAL VARIABLES for the names asked.
	Variables(ctx context.Context, names ...string) (map[string]string, error)
	// Processlist lists the running threads, except this connection.
	Processlist(ctx context.Context) ([]thread, error)
	// Digests is the statements that took the most total time, from
	// performance_schema.
	Digests(ctx context.Context, limit int) ([]digest, error)
	Close() error
}

type thread struct {
	ID      int64
	User    string
	Host    string
	DB      string
	Command string
	Time    int64 // seconds in the current state
	State   string
	Info    string // the SQL
}

type digest struct {
	Schema    string
	Text      string // normalised by the server: literals are already "?"
	Count     uint64
	TotalPs   uint64 // picoseconds
	Examined  uint64
	RowsSent  uint64
	FirstSeen time.Time
}

// conn describes how to reach the server.
type conn struct {
	DSN     string // as the driver wants it
	Display string // the same without secrets, for messages
}

// credentials are what a connection is built from.
type credentials struct {
	User, Password, Socket, Host string
}

// buildConn makes a DSN from credentials: a unix socket when there is one,
// else host:port. The password never reaches Display.
func buildConn(c credentials) conn {
	cfg := gosql.NewConfig()
	cfg.User, cfg.Passwd = c.User, c.Password
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 3*time.Second, 6*time.Second, 3*time.Second
	switch {
	case c.Socket != "":
		cfg.Net, cfg.Addr = "unix", c.Socket
	default:
		host := c.Host
		if host == "" {
			host = "127.0.0.1:3306"
		}
		if _, _, err := net.SplitHostPort(host); err != nil {
			host = net.JoinHostPort(host, "3306")
		}
		cfg.Net, cfg.Addr = "tcp", host
	}
	return conn{DSN: cfg.FormatDSN(), Display: display(cfg)}
}

func display(cfg *gosql.Config) string {
	user := cfg.User
	if user == "" {
		user = "(no user)"
	}
	return fmt.Sprintf("%s@%s", user, cfg.Addr)
}

// parseCnf reads the [client] section of a my.cnf style file.
func parseCnf(data []byte) credentials {
	var c credentials
	var port string
	in := false
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if strings.HasPrefix(line, "[") {
			in = strings.EqualFold(strings.Trim(line, "[] \t"), "client")
			continue
		}
		if !in {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		switch k {
		case "user":
			c.User = v
		case "password", "pass":
			c.Password = v
		case "socket":
			c.Socket = v
		case "host":
			c.Host = v
		case "port":
			port = v
		}
	}
	if port != "" && c.Host != "" && !strings.Contains(c.Host, ":") {
		c.Host += ":" + port
	}
	return c
}

// ---- the real thing ----

type sqlDB struct{ d *sql.DB }

func openSQL(c conn) (db, error) {
	d, err := sql.Open("mysql", c.DSN)
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	d.SetConnMaxLifetime(5 * time.Minute)
	return &sqlDB{d: d}, nil
}

func (s *sqlDB) Close() error { return s.d.Close() }

func (s *sqlDB) Status(ctx context.Context) (map[string]string, error) {
	return s.pairs(ctx, "SHOW GLOBAL STATUS")
}

func (s *sqlDB) Variables(ctx context.Context, names ...string) (map[string]string, error) {
	q := "SHOW GLOBAL VARIABLES"
	if len(names) > 0 {
		q += " WHERE Variable_name IN ('" + strings.Join(names, "','") + "')" // names are ours, not user input
	}
	return s.pairs(ctx, q)
}

func (s *sqlDB) pairs(ctx context.Context, q string) (map[string]string, error) {
	rows, err := s.d.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k string
		var v sql.NullString
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v.String
	}
	return out, rows.Err()
}

func (s *sqlDB) Processlist(ctx context.Context) ([]thread, error) {
	rows, err := s.d.QueryContext(ctx, "SELECT ID, USER, HOST, DB, COMMAND, TIME, STATE, INFO FROM information_schema.PROCESSLIST WHERE ID <> CONNECTION_ID() AND COMMAND NOT IN ('Sleep','Daemon') ORDER BY TIME DESC LIMIT 200")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []thread
	for rows.Next() {
		var t thread
		var db, state, info sql.NullString
		if err := rows.Scan(&t.ID, &t.User, &t.Host, &db, &t.Command, &t.Time, &state, &info); err != nil {
			return nil, err
		}
		t.DB, t.State, t.Info = db.String, state.String, info.String
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *sqlDB) Digests(ctx context.Context, limit int) ([]digest, error) {
	rows, err := s.d.QueryContext(ctx, fmt.Sprintf("SELECT SCHEMA_NAME, DIGEST_TEXT, COUNT_STAR, SUM_TIMER_WAIT, SUM_ROWS_EXAMINED, SUM_ROWS_SENT FROM performance_schema.events_statements_summary_by_digest WHERE DIGEST_TEXT IS NOT NULL ORDER BY SUM_TIMER_WAIT DESC LIMIT %d", limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []digest
	for rows.Next() {
		var d digest
		var schema, text sql.NullString
		if err := rows.Scan(&schema, &text, &d.Count, &d.TotalPs, &d.Examined, &d.RowsSent); err != nil {
			return nil, err
		}
		d.Schema, d.Text = schema.String, text.String
		out = append(out, d)
	}
	return out, rows.Err()
}

func readFile(p string) ([]byte, error) { return os.ReadFile(p) }

func currentUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}
