package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// db is what the module needs from a PostgreSQL server. The real one talks SQL
// over one connection; tests use a fake. Everything here only reads.
type db interface {
	// Settings is pg_settings for the names asked: name -> setting.
	Settings(ctx context.Context, names ...string) (map[string]string, error)
	// Uptime is the time since the postmaster started.
	Uptime(ctx context.Context) (time.Duration, error)
	// Sessions counts client backends by state.
	Sessions(ctx context.Context) (sessionCounts, error)
	// Activity lists client backends that are doing something (or, with idle,
	// every one), this connection excluded.
	Activity(ctx context.Context, idle bool) ([]backend, error)
	// Databases is pg_stat_database with sizes.
	Databases(ctx context.Context) ([]dbStat, error)
	// Locks lists sessions waiting for a lock and who blocks them.
	Locks(ctx context.Context) ([]lockWait, error)
	// Statements is the statements that took the most total time
	// (pg_stat_statements).
	Statements(ctx context.Context, limit int) ([]statement, error)
	// Tables lists the biggest tables of the connected database.
	Tables(ctx context.Context, limit int) ([]tableStat, error)
	// Replication describes this server's role and its replicas or lag.
	Replication(ctx context.Context) (replication, error)
	Close() error
}

type sessionCounts struct {
	Total, Active, IdleInTx, Idle, Unknown int64
}

type backend struct {
	PID     int64
	User    string
	DB      string
	App     string
	State   string
	Wait    string // wait_event_type:wait_event
	Secs    float64
	Query   string
	Hidden  bool // the server hid the text: not pg_read_all_stats
	Blocked bool
}

type dbStat struct {
	Name                        string
	Backends                    int64
	Commit, Rollback            int64
	BlksRead, BlksHit           int64
	Conflicts, TempFiles, TempB int64
	Deadlocks                   int64
	Size                        int64 // -1: no CONNECT privilege
}

type lockWait struct {
	WaitingPID    int64
	WaitingUser   string
	WaitingQuery  string
	WaitSecs      float64
	BlockingPID   int64
	BlockingUser  string
	BlockingQuery string
	BlockingState string
}

type statement struct {
	Query     string // normalised by the server: literals are $1, $2
	Calls     int64
	TotalMs   float64
	MeanMs    float64
	Rows      int64
	Hit, Read int64 // shared blocks
}

type tableStat struct {
	Schema, Table    string
	Live, Dead       int64
	SeqScan, IdxScan int64
	Size             int64
	LastVacuum       time.Time
}

type replication struct {
	Recovery  bool
	LagSecs   float64 // replica: time since the last replayed transaction; -1 unknown
	Replicas  []replica
	ReplicaOK bool // the role may see pg_stat_replication details
}

type replica struct {
	Addr, State, Sync string
	LagBytes          int64
}

// ---- the real thing ----

type pgDB struct{ c *pgx.Conn }

// openPG connects with one session that cannot write: read-only transactions,
// a statement timeout and a name that stacktop's own queries can be told from.
func openPG(ctx context.Context, c conn) (db, error) {
	cfg, err := pgx.ParseConfig(c.DSN)
	if err != nil {
		return nil, err
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["application_name"] = "stacktop"
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.RuntimeParams["statement_timeout"] = strconv.Itoa(int(queryTimeout / time.Millisecond))
	cfg.RuntimeParams["idle_in_transaction_session_timeout"] = "10000"
	if cfg.ConnectTimeout == 0 {
		cfg.ConnectTimeout = 3 * time.Second
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &pgDB{c: conn}, nil
}

func (p *pgDB) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return p.c.Close(ctx)
}

// clientBackend selects client sessions. A role without pg_read_all_stats sees
// the sessions of other roles with most columns NULL, backend_type included,
// so those are recognised by having a user and a database: background
// processes have no database.
const clientBackend = `(backend_type = 'client backend' OR (backend_type IS NULL AND datname IS NOT NULL AND usename IS NOT NULL))`

const (
	qSettings = `SELECT name, coalesce(setting, '') FROM pg_settings WHERE name = ANY($1)`
	qUptime   = `SELECT extract(epoch FROM now() - pg_postmaster_start_time())::float8`
	qSessions = `SELECT count(*),
		count(*) FILTER (WHERE state = 'active'),
		count(*) FILTER (WHERE state LIKE 'idle in transaction%'),
		count(*) FILTER (WHERE state = 'idle'),
		count(*) FILTER (WHERE state IS NULL)
		FROM pg_stat_activity WHERE ` + clientBackend
	qActivity = `SELECT pid, coalesce(usename, ''), coalesce(datname, ''), coalesce(application_name, ''), coalesce(state, ''),
		coalesce(wait_event_type || ':' || wait_event, ''),
		coalesce(extract(epoch FROM now() - CASE WHEN state = 'active' THEN query_start ELSE state_change END), 0)::float8,
		left(coalesce(query, ''), 2000)
		FROM pg_stat_activity
		WHERE ` + clientBackend + ` AND pid <> pg_backend_pid()
		AND ($1 OR state IS DISTINCT FROM 'idle')
		ORDER BY 7 DESC LIMIT 200`
	// pg_database_size needs CONNECT: template0 has none for ordinary roles.
	qDatabases = `SELECT d.datname, s.numbackends, s.xact_commit, s.xact_rollback, s.blks_read, s.blks_hit,
		s.conflicts, s.temp_files, s.temp_bytes, s.deadlocks,
		CASE WHEN has_database_privilege(d.oid, 'CONNECT') THEN pg_database_size(d.oid) ELSE -1 END
		FROM pg_stat_database s JOIN pg_database d ON d.oid = s.datid`
	qLocks = `SELECT waiting.pid, coalesce(waiting.usename, ''), left(coalesce(waiting.query, ''), 500),
		coalesce(extract(epoch FROM now() - waiting.query_start), 0)::float8,
		holder.pid, coalesce(holder.usename, ''), left(coalesce(holder.query, ''), 500), coalesce(holder.state, '')
		FROM pg_stat_activity waiting
		CROSS JOIN LATERAL unnest(pg_blocking_pids(waiting.pid)) AS b(pid)
		JOIN pg_stat_activity holder ON holder.pid = b.pid
		ORDER BY 4 DESC LIMIT 50`
	qStatements = `SELECT left(query, 1000), calls, total_exec_time, mean_exec_time, rows, shared_blks_hit, shared_blks_read
		FROM pg_stat_statements WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
		ORDER BY total_exec_time DESC LIMIT $1`
	qTables = `SELECT schemaname, relname, coalesce(n_live_tup, 0), coalesce(n_dead_tup, 0),
		coalesce(seq_scan, 0), coalesce(idx_scan, 0), pg_total_relation_size(relid),
		coalesce(greatest(last_autovacuum, last_vacuum), 'epoch'::timestamptz)
		FROM pg_stat_user_tables ORDER BY pg_total_relation_size(relid) DESC LIMIT $1`
	qRecovery  = `SELECT pg_is_in_recovery()`
	qReplayLag = `SELECT coalesce(extract(epoch FROM now() - pg_last_xact_replay_timestamp()), -1)::float8`
	qReplicas  = `SELECT coalesce(client_addr::text, ''), coalesce(state, ''), coalesce(sync_state, ''),
		coalesce(pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn), -1)::bigint
		FROM pg_stat_replication ORDER BY 1`
)

func (p *pgDB) Settings(ctx context.Context, names ...string) (map[string]string, error) {
	rows, err := p.c.Query(ctx, qSettings, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (p *pgDB) Uptime(ctx context.Context) (time.Duration, error) {
	var s float64
	if err := p.c.QueryRow(ctx, qUptime).Scan(&s); err != nil {
		return 0, err
	}
	return time.Duration(s * float64(time.Second)), nil
}

func (p *pgDB) Sessions(ctx context.Context) (sessionCounts, error) {
	var s sessionCounts
	err := p.c.QueryRow(ctx, qSessions).Scan(&s.Total, &s.Active, &s.IdleInTx, &s.Idle, &s.Unknown)
	return s, err
}

func (p *pgDB) Activity(ctx context.Context, idle bool) ([]backend, error) {
	rows, err := p.c.Query(ctx, qActivity, idle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []backend
	for rows.Next() {
		var b backend
		if err := rows.Scan(&b.PID, &b.User, &b.DB, &b.App, &b.State, &b.Wait, &b.Secs, &b.Query); err != nil {
			return nil, err
		}
		b.Hidden = b.Query == "<insufficient privilege>"
		out = append(out, b)
	}
	return out, rows.Err()
}

func (p *pgDB) Databases(ctx context.Context) ([]dbStat, error) {
	rows, err := p.c.Query(ctx, qDatabases)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dbStat
	for rows.Next() {
		var d dbStat
		if err := rows.Scan(&d.Name, &d.Backends, &d.Commit, &d.Rollback, &d.BlksRead, &d.BlksHit,
			&d.Conflicts, &d.TempFiles, &d.TempB, &d.Deadlocks, &d.Size); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (p *pgDB) Locks(ctx context.Context) ([]lockWait, error) {
	rows, err := p.c.Query(ctx, qLocks)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []lockWait
	for rows.Next() {
		var l lockWait
		if err := rows.Scan(&l.WaitingPID, &l.WaitingUser, &l.WaitingQuery, &l.WaitSecs,
			&l.BlockingPID, &l.BlockingUser, &l.BlockingQuery, &l.BlockingState); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (p *pgDB) Statements(ctx context.Context, limit int) ([]statement, error) {
	rows, err := p.c.Query(ctx, qStatements, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []statement
	for rows.Next() {
		var s statement
		if err := rows.Scan(&s.Query, &s.Calls, &s.TotalMs, &s.MeanMs, &s.Rows, &s.Hit, &s.Read); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *pgDB) Tables(ctx context.Context, limit int) ([]tableStat, error) {
	rows, err := p.c.Query(ctx, qTables, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []tableStat
	for rows.Next() {
		var t tableStat
		var vac time.Time
		if err := rows.Scan(&t.Schema, &t.Table, &t.Live, &t.Dead, &t.SeqScan, &t.IdxScan, &t.Size, &vac); err != nil {
			return nil, err
		}
		if vac.Unix() > 0 {
			t.LastVacuum = vac
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *pgDB) Replication(ctx context.Context) (replication, error) {
	r := replication{LagSecs: -1}
	if err := p.c.QueryRow(ctx, qRecovery).Scan(&r.Recovery); err != nil {
		return r, err
	}
	if r.Recovery {
		return r, p.c.QueryRow(ctx, qReplayLag).Scan(&r.LagSecs)
	}
	rows, err := p.c.Query(ctx, qReplicas)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var x replica
		if err := rows.Scan(&x.Addr, &x.State, &x.Sync, &x.LagBytes); err != nil {
			return r, err
		}
		r.Replicas = append(r.Replicas, x)
	}
	return r, rows.Err()
}

// ---- errors ----

// sqlState returns the SQLSTATE of a server error, or "".
func sqlState(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

// ---- connection ----

// conn describes how to reach the server.
type conn struct {
	DSN     string // as pgx wants it ("" lets PG* variables, ~/.pgpass and the default socket decide)
	Display string // the same without secrets, for messages
}

func quote(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

// buildConn makes a keyword/value DSN from the pieces the config gave; pieces
// it did not give stay unset so pgx falls back to PGHOST, PGUSER, ~/.pgpass
// and the default socket, exactly like psql.
func buildConn(host, port, user, password, dbname, sslmode string) conn {
	var kv, shown []string
	add := func(k, v string, secret bool) {
		if v == "" {
			return
		}
		kv = append(kv, k+"="+quote(v))
		if secret {
			v = "…"
		}
		shown = append(shown, k+"="+v)
	}
	add("host", host, false)
	add("port", port, false)
	add("user", user, false)
	add("password", password, true)
	add("dbname", dbname, false)
	add("sslmode", sslmode, false)
	d := strings.Join(shown, " ")
	if d == "" {
		d = "defaults (PG* variables, ~/.pgpass, local socket)"
	}
	return conn{DSN: strings.Join(kv, " "), Display: d}
}

// verNum turns server_version_num (150004) into major 15.
func verMajor(num string) int {
	n, _ := strconv.Atoi(num)
	return n / 10000
}

func fmtErr(err error) string {
	if st := sqlState(err); st != "" {
		return fmt.Sprintf("%v (SQLSTATE %s)", err, st)
	}
	return err.Error()
}
