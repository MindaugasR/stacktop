package mysql

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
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
	// SlowTable reads mysql.slow_log (log_output=TABLE): entries after the given
	// start_time as the server printed it, or the last hour when "".
	SlowTable(ctx context.Context, after string) ([]slowRow, error)
	// ErrorTable reads performance_schema.error_log (MySQL 8.0.22+): entries
	// after the given timestamp, or the latest few when "".
	ErrorTable(ctx context.Context, after string) ([]errRow, error)
	// Replication is SHOW REPLICA STATUS as column -> value; empty when this
	// server is not a replica.
	Replication(ctx context.Context) (map[string]string, error)
	// Locks lists transactions waiting for a row lock and who blocks them.
	Locks(ctx context.Context) ([]lockWait, error)
	// Sizes lists the biggest tables.
	Sizes(ctx context.Context, limit int) ([]tableSize, error)
	// History lists the statements each connection finished recently (the last
	// few per connection, from performance_schema), this connection excluded.
	History(ctx context.Context) ([]histRow, error)
	// TrackedMemory is the memory the server accounts for (performance_schema).
	TrackedMemory(ctx context.Context) (uint64, error)
	Close() error
}

type slowRow struct {
	Start     string // as printed by the server, used as the paging cursor
	UserHost  string
	DB        string
	QuerySecs float64
	Sent      int64
	Examined  int64
	SQL       string
}

type errRow struct {
	Logged    string
	Prio      string // System, Error, Warning, Note
	Subsystem string
	Data      string
}

// histRow is one finished statement.
type histRow struct {
	Thread   int64 // performance_schema thread id
	Event    int64 // grows per thread
	PID      int64 // processlist id
	User     string
	Schema   string
	SQL      string
	Ps       uint64 // duration in picoseconds
	Sent     int64
	Examined int64
	Errno    int64 // 0 when the statement succeeded
	ErrText  string
}

// errHistoryOff means the consumer that keeps this history is disabled.
var errHistoryOff = errors.New("events_statements_history consumer is disabled")

type lockWait struct {
	AgeSecs       int64
	WaitingPID    int64
	WaitingQuery  string
	BlockingPID   int64
	BlockingQuery string
}

type tableSize struct {
	Schema, Table string
	Rows          int64
	Data, Index   int64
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
	cfg.ConnectionAttributes = "program_name:stacktop" // lets the history leave stacktop's own statements out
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
	rows, err := s.d.QueryContext(ctx, fmt.Sprintf("SELECT SCHEMA_NAME, DIGEST_TEXT, COUNT_STAR, SUM_TIMER_WAIT, SUM_ROWS_EXAMINED, SUM_ROWS_SENT FROM performance_schema.events_statements_summary_by_digest WHERE DIGEST_TEXT IS NOT NULL AND DIGEST_TEXT NOT LIKE 'SHOW GLOBAL %%' AND DIGEST_TEXT NOT LIKE '%%performance_schema%%' AND DIGEST_TEXT NOT LIKE '%%information_schema%%' AND DIGEST_TEXT NOT LIKE '%%slow_log%%' AND DIGEST_TEXT NOT LIKE 'SELECT @@%%' ORDER BY SUM_TIMER_WAIT DESC LIMIT %d", limit))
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

func (s *sqlDB) SlowTable(ctx context.Context, after string) ([]slowRow, error) {
	q := "SELECT CAST(start_time AS CHAR), user_host, db, TIME_TO_SEC(query_time) + MICROSECOND(query_time)/1000000, rows_sent, rows_examined, CAST(sql_text AS CHAR) FROM mysql.slow_log WHERE "
	var args []any
	if after == "" {
		q += "start_time > NOW() - INTERVAL 1 HOUR"
	} else {
		q += "start_time > ?"
		args = append(args, after)
	}
	rows, err := s.d.QueryContext(ctx, q+" ORDER BY start_time DESC LIMIT 100", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []slowRow
	for rows.Next() {
		var r slowRow
		var db, sqlText sql.NullString
		if err := rows.Scan(&r.Start, &r.UserHost, &db, &r.QuerySecs, &r.Sent, &r.Examined, &sqlText); err != nil {
			return nil, err
		}
		r.DB, r.SQL = db.String, sqlText.String
		out = append(out, r)
	}
	// newest first from the server; callers want oldest first
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

func (s *sqlDB) ErrorTable(ctx context.Context, after string) ([]errRow, error) {
	q := "SELECT CAST(LOGGED AS CHAR), PRIO, SUBSYSTEM, DATA FROM performance_schema.error_log"
	var args []any
	if after != "" {
		q += " WHERE LOGGED > ?"
		args = append(args, after)
	}
	rows, err := s.d.QueryContext(ctx, q+" ORDER BY LOGGED DESC LIMIT 40", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []errRow
	for rows.Next() {
		var r errRow
		if err := rows.Scan(&r.Logged, &r.Prio, &r.Subsystem, &r.Data); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

func (s *sqlDB) Replication(ctx context.Context) (map[string]string, error) {
	m, err := s.statusRow(ctx, "SHOW REPLICA STATUS")
	if err != nil && strings.Contains(err.Error(), "1064") { // before 8.0.22 and MariaDB
		m, err = s.statusRow(ctx, "SHOW SLAVE STATUS")
	}
	return m, err
}

// statusRow runs a statement that returns one wide row and maps column to value.
func (s *sqlDB) statusRow(ctx context.Context, q string) (map[string]string, error) {
	rows, err := s.d.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		return map[string]string{}, rows.Err()
	}
	vals := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(cols))
	for i, c := range cols {
		out[c] = vals[i].String
	}
	return out, rows.Err()
}

// lockQueries: MySQL 8.0 keeps lock waits in performance_schema, 5.7 and
// MariaDB in information_schema. Both are read directly because the sys
// views need more privileges (EXECUTE on sys functions) than anything else here.
var lockQueries = []string{
	`SELECT TIMESTAMPDIFF(SECOND, r.trx_wait_started, NOW()), r.trx_mysql_thread_id, r.trx_query, b.trx_mysql_thread_id, b.trx_query
	 FROM performance_schema.data_lock_waits w
	 JOIN information_schema.innodb_trx r ON r.trx_id = w.REQUESTING_ENGINE_TRANSACTION_ID
	 JOIN information_schema.innodb_trx b ON b.trx_id = w.BLOCKING_ENGINE_TRANSACTION_ID
	 ORDER BY 1 DESC LIMIT 30`,
	`SELECT TIMESTAMPDIFF(SECOND, r.trx_wait_started, NOW()), r.trx_mysql_thread_id, r.trx_query, b.trx_mysql_thread_id, b.trx_query
	 FROM information_schema.innodb_lock_waits w
	 JOIN information_schema.innodb_trx r ON r.trx_id = w.requesting_trx_id
	 JOIN information_schema.innodb_trx b ON b.trx_id = w.blocking_trx_id
	 ORDER BY 1 DESC LIMIT 30`,
}

func (s *sqlDB) Locks(ctx context.Context) ([]lockWait, error) {
	var lastErr error
	for _, q := range lockQueries {
		rows, err := s.d.QueryContext(ctx, q)
		if err != nil {
			lastErr = err
			continue
		}
		defer rows.Close()
		var out []lockWait
		for rows.Next() {
			var l lockWait
			var age sql.NullInt64
			var wq, bq sql.NullString
			if err := rows.Scan(&age, &l.WaitingPID, &wq, &l.BlockingPID, &bq); err != nil {
				return nil, err
			}
			l.AgeSecs, l.WaitingQuery, l.BlockingQuery = age.Int64, wq.String, bq.String
			out = append(out, l)
		}
		return out, rows.Err()
	}
	return nil, lastErr
}

func (s *sqlDB) Sizes(ctx context.Context, limit int) ([]tableSize, error) {
	rows, err := s.d.QueryContext(ctx, fmt.Sprintf("SELECT TABLE_SCHEMA, TABLE_NAME, COALESCE(TABLE_ROWS,0), COALESCE(DATA_LENGTH,0), COALESCE(INDEX_LENGTH,0) FROM information_schema.TABLES WHERE TABLE_SCHEMA NOT IN ('mysql','sys','information_schema','performance_schema') ORDER BY DATA_LENGTH + INDEX_LENGTH DESC LIMIT %d", limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []tableSize
	for rows.Next() {
		var t tableSize
		if err := rows.Scan(&t.Schema, &t.Table, &t.Rows, &t.Data, &t.Index); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *sqlDB) TrackedMemory(ctx context.Context) (uint64, error) {
	var n sql.NullInt64
	err := s.d.QueryRowContext(ctx, "SELECT SUM(CURRENT_NUMBER_OF_BYTES_USED) FROM performance_schema.memory_summary_global_by_event_name").Scan(&n)
	return uint64(max(n.Int64, 0)), err
}

func (s *sqlDB) History(ctx context.Context) ([]histRow, error) {
	var on sql.NullString
	if err := s.d.QueryRowContext(ctx, "SELECT ENABLED FROM performance_schema.setup_consumers WHERE NAME = 'events_statements_history'").Scan(&on); err != nil {
		return nil, err
	}
	if on.String != "YES" {
		return nil, errHistoryOff
	}
	rows, err := s.d.QueryContext(ctx, `SELECT e.THREAD_ID, e.EVENT_ID, t.PROCESSLIST_ID, COALESCE(t.PROCESSLIST_USER, ''), COALESCE(e.CURRENT_SCHEMA, ''),
		COALESCE(e.SQL_TEXT, ''), e.TIMER_WAIT, e.ROWS_SENT, e.ROWS_EXAMINED, COALESCE(e.MYSQL_ERRNO, 0), COALESCE(e.MESSAGE_TEXT, '')
		FROM performance_schema.events_statements_history e
		JOIN performance_schema.threads t ON t.THREAD_ID = e.THREAD_ID
		WHERE e.END_EVENT_ID IS NOT NULL AND e.SQL_TEXT IS NOT NULL AND t.PROCESSLIST_ID IS NOT NULL AND t.PROCESSLIST_ID <> CONNECTION_ID()
		AND NOT EXISTS (SELECT 1 FROM performance_schema.session_connect_attrs a WHERE a.PROCESSLIST_ID = t.PROCESSLIST_ID AND a.ATTR_NAME = 'program_name' AND a.ATTR_VALUE = 'stacktop')
		ORDER BY e.TIMER_END`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []histRow
	for rows.Next() {
		var r histRow
		if err := rows.Scan(&r.Thread, &r.Event, &r.PID, &r.User, &r.Schema, &r.SQL, &r.Ps, &r.Sent, &r.Examined, &r.Errno, &r.ErrText); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
