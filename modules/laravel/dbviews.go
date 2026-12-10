package laravel

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

const (
	idFailed   = "laravel.failed"
	idRequests = "laravel.requests"
	idQueries  = "laravel.queries"
	idJobs     = "laravel.jobs"
	idSchedule = "laravel.schedule"
	idMail     = "laravel.mail"
	idMigr     = "laravel.migrations"
	idSessions = "laravel.sessions"
	idBatches  = "laravel.batches"

	dbRetry       = 30 * time.Second
	dbDefaultEach = 5 * time.Second
	queryWindow   = 400 // newest query entries folded into the "slowest queries" table
)

var dbWidgets = []string{idFailed, idRequests, idQueries, idJobs, idMail, idMigr, idSessions, idBatches}

func (p *poller) wantDB() bool { return p.want(dbWidgets...) || p.dbQueue(p.cur) }

// dbQueue reports whether the queue widgets come from the database tables.
func (p *poller) dbQueue(pr *project) bool {
	return pr != nil && p.want(idQueues, idQueue) && p.cfg.String("queue_connection", get(pr.env, "sync", "QUEUE_CONNECTION")) == "database"
}

// database returns the open connection, or nil with a message when there is none.
func (p *poller) database(ctx context.Context, pr *project) (appDB, string) {
	if pr.db != nil {
		return pr.db, ""
	}
	if !pr.dbTried.IsZero() && time.Since(pr.dbTried) < dbRetry {
		return nil, pr.dbErr
	}
	pr.dbTried = time.Now()
	dsn, shown, err := dbDSN(pr.env, func(k string) string { return p.cfg.String(k, "") })
	if err == nil {
		var db appDB
		if db, err = openDB(dsn); err == nil {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, err = db.HasTable(cctx, p.cfg.String("telescope_table", "telescope_entries")) // a cheap round trip that proves the login works
			cancel()
			if err == nil {
				pr.db, pr.dbErr = db, ""
				return db, ""
			}
			_ = db.Close()
			err = fmt.Errorf("%s: %w", shown, err)
		}
	}
	pr.dbErr = "database: " + describeDBErr(err)
	return nil, pr.dbErr
}

// describeDBErr keeps the message short and free of credentials.
func describeDBErr(err error) string {
	s := err.Error()
	if i := strings.Index(s, "Error 1045"); i >= 0 {
		return "access denied (check DB_USERNAME / DB_PASSWORD)"
	}
	return oneLine(s, 140)
}

func (p *poller) hint(id, msg string) {
	p.emit(id, module.TableData{Columns: []module.Column{{Title: "INFO"}}, Rows: [][]module.Cell{{{Text: msg}}}})
}

// readDB refreshes everything that comes from the application's database.
func (p *poller) readDB(ctx context.Context, pr *project) {
	each := max(p.cfg.Duration("db_interval", dbDefaultEach), time.Second)
	if !pr.dbLast.IsZero() && time.Since(pr.dbLast) < each {
		return
	}
	pr.dbLast = time.Now()
	db, why := p.database(ctx, pr)
	if db == nil {
		for _, id := range append([]string{idQueues}, dbWidgets...) {
			if id != idQueues || p.dbQueue(pr) {
				p.hint(id, why)
			}
		}
		p.setDBProblem(pr, why)
		return
	}
	p.setDBProblem(pr, "")
	now := p.rt.Services.Clock().Now()

	if p.dbQueue(pr) {
		qs, err := db.JobQueues(ctx, p.cfg.String("jobs_table", "jobs"), now)
		if err != nil {
			if noTable(err) {
				p.hint(idQueues, "QUEUE_CONNECTION is database but there is no jobs table here (php artisan queue:table, then migrate)")
			} else {
				p.hint(idQueues, "jobs table: "+describeDBErr(err))
			}
		} else {
			p.emitQueueRows(qs, pr.workers > 0)
		}
	}
	if p.show[idFailed] || p.show[idApp] {
		total, rows, err := db.FailedJobs(ctx, p.cfg.String("failed_table", "failed_jobs"), max(p.cfg.Int("failed_limit", 15), 1))
		switch {
		case err != nil:
			pr.failedTotal = -1
			if noTable(err) {
				p.hint(idFailed, "This app does not keep failed jobs in the database (no failed_jobs table)")
			} else {
				p.hint(idFailed, "failed_jobs table: "+describeDBErr(err))
			}
		default:
			pr.failedTotal = total
			p.emit(idFailed, failedTable(rows, p.loc, now))
		}
	}
	if p.show[idMigr] || p.show[idApp] {
		p.readMigrations(ctx, db, pr)
	}
	if p.show[idSessions] {
		p.readSessions(ctx, db, now)
	}
	if p.show[idBatches] {
		bs, err := db.Batches(ctx, p.cfg.String("batches_table", "job_batches"), max(p.cfg.Int("batches_limit", 10), 1))
		if err != nil {
			if noTable(err) {
				p.hint(idBatches, "No job batches here (no job_batches table: the app does not use Bus::batch)")
			} else {
				p.hint(idBatches, "job_batches table: "+describeDBErr(err))
			}
		} else {
			p.emit(idBatches, batchesTable(bs, now))
		}
	}
	if !p.want(idRequests, idQueries, idJobs, idSchedule, idMail) {
		return
	}
	table := p.cfg.String("telescope_table", "telescope_entries")
	if !pr.hasTele && time.Since(pr.teleChecked) > dbRetry {
		pr.teleChecked = time.Now()
		pr.hasTele, _ = db.HasTable(ctx, table)
	}
	if !pr.hasTele {
		for _, id := range []string{idRequests, idQueries, idJobs, idMail} {
			p.hint(id, "Laravel Telescope is not installed here (no "+table+" table)")
		}
		return
	}
	limit := max(p.cfg.Int("telescope_limit", 15), 1)
	if p.show[idRequests] {
		p.telescope(ctx, db, table, "request", limit, idRequests, func(es []teleEntry) module.WidgetData { return requestsTable(es, p.loc, now) })
	}
	if p.show[idQueries] {
		p.telescope(ctx, db, table, "query", queryWindow, idQueries, func(es []teleEntry) module.WidgetData { return queriesTable(es, limit) })
	}
	if p.show[idJobs] {
		p.telescope(ctx, db, table, "job", limit, idJobs, func(es []teleEntry) module.WidgetData { return jobsTable(es, p.loc, now) })
	}
	if p.show[idSchedule] {
		if es, err := db.Telescope(ctx, table, "schedule", 200); err == nil {
			pr.teleSched = es
			p.emitSchedule(pr, now)
		}
	}
	if p.show[idMail] {
		p.telescope(ctx, db, table, "mail", limit, idMail, func(es []teleEntry) module.WidgetData { return mailTable(es, p.loc, now) })
	}
}

func (p *poller) telescope(ctx context.Context, db appDB, table, typ string, limit int, id string, render func([]teleEntry) module.WidgetData) {
	es, err := db.Telescope(ctx, table, typ, limit)
	if err != nil {
		p.hint(id, "telescope: "+describeDBErr(err))
		return
	}
	p.emit(id, render(es))
}

// setDBProblem reports a database that cannot be reached once, and recovery.
func (p *poller) setDBProblem(pr *project, msg string) {
	if msg == pr.dbReported {
		return
	}
	pr.dbReported = msg
	if msg != "" {
		p.rt.Emit.Status(module.ModuleStatus{State: module.Warn, Message: msg})
	} else {
		p.rt.Emit.Status(module.ModuleStatus{State: module.OK, Message: "ok"})
	}
}

func cols(titles ...string) []module.Column {
	out := make([]module.Column, len(titles))
	for i, t := range titles {
		out[i] = module.Column{Title: t}
		if strings.HasPrefix(t, ">") { // right aligned
			out[i] = module.Column{Title: t[1:], Align: module.AlignRight}
		}
	}
	return out
}

func cell(s string) module.Cell { return module.Cell{Text: s} }

func sevCell(s string, sev module.Severity) module.Cell { return module.Cell{Text: s, Severity: sev} }

func shortClass(s string) string {
	if i := strings.LastIndex(s, `\`); i >= 0 {
		return s[i+1:]
	}
	return s
}

func failedTable(rows []failedJob, loc *time.Location, now time.Time) module.TableData {
	tb := module.TableData{Columns: cols("FAILED", "QUEUE", "JOB", "ERROR")}
	for _, f := range rows {
		tb.Rows = append(tb.Rows, []module.Cell{cell(clock(f.FailedAt, loc, now)), cell(f.Queue), cell(shortClass(f.Job)), sevCell(oneLine(f.Exception, 160), module.SevError)})
	}
	if len(rows) == 0 {
		tb.Rows = [][]module.Cell{{cell(""), cell(""), cell("no failed jobs"), cell("")}}
	}
	return tb
}

func requestsTable(es []teleEntry, loc *time.Location, now time.Time) module.TableData {
	tb := module.TableData{Columns: cols("TIME", "METHOD", "URI", ">STATUS", ">MS")}
	for _, e := range es {
		c := e.Content
		status := int(num(c, "response_status"))
		ms := num(c, "duration")
		sev, msSev := module.SevNone, module.SevNone
		switch {
		case status >= 500:
			sev = module.SevError
		case status >= 400:
			sev = module.SevWarn
		}
		if ms >= 1000 {
			msSev = module.SevWarn
		}
		tb.Rows = append(tb.Rows, []module.Cell{cell(clock(e.Created, loc, now)), cell(str(c, "method")), cell(oneLine(str(c, "uri"), 90)),
			sevCell(strconv.Itoa(status), sev), sevCell(strconv.FormatFloat(ms, 'f', 0, 64), msSev)})
	}
	return tb
}

// queriesTable folds the newest queries by their hash and shows the ones that
// cost the most time in total.
func queriesTable(es []teleEntry, limit int) module.TableData {
	type agg struct {
		sql            string
		count          int
		total, longest float64
	}
	by := map[string]*agg{}
	var order []*agg
	for _, e := range es {
		key := str(e.Content, "hash")
		if key == "" {
			key = str(e.Content, "sql")
		}
		a := by[key]
		if a == nil {
			a = &agg{sql: str(e.Content, "sql")}
			by[key] = a
			order = append(order, a)
		}
		t := num(e.Content, "time")
		a.count++
		a.total += t
		a.longest = max(a.longest, t)
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].total > order[j].total })
	tb := module.TableData{Columns: cols(">TOTAL ms", ">COUNT", ">MAX ms", "SQL")}
	for i, a := range order {
		if i >= limit {
			break
		}
		sev := module.SevNone
		if a.longest >= 1000 {
			sev = module.SevWarn
		}
		tb.Rows = append(tb.Rows, []module.Cell{cell(strconv.FormatFloat(a.total, 'f', 0, 64)), cell(strconv.Itoa(a.count)),
			sevCell(strconv.FormatFloat(a.longest, 'f', 0, 64), sev), cell(oneLine(a.sql, 140))})
	}
	return tb
}

func jobsTable(es []teleEntry, loc *time.Location, now time.Time) module.TableData {
	tb := module.TableData{Columns: cols("TIME", "STATUS", "QUEUE", "JOB")}
	for _, e := range es {
		c := e.Content
		sev := module.SevNone
		if str(c, "status") == "failed" {
			sev = module.SevError
		}
		tb.Rows = append(tb.Rows, []module.Cell{cell(clock(e.Created, loc, now)), sevCell(str(c, "status"), sev), cell(str(c, "queue")), cell(shortClass(str(c, "name")))})
	}
	return tb
}

func mailTable(es []teleEntry, loc *time.Location, now time.Time) module.TableData {
	tb := module.TableData{Columns: cols("TIME", "TO", "SUBJECT", "MAILABLE")}
	for _, e := range es {
		c := e.Content
		tb.Rows = append(tb.Rows, []module.Cell{cell(clock(e.Created, loc, now)), cell(oneLine(addresses(c["to"]), 40)), cell(oneLine(str(c, "subject"), 70)), cell(shortClass(str(c, "mailable")))})
	}
	return tb
}

// addresses flattens Telescope's recipients: a list of strings or a map of
// address -> name.
func addresses(v any) string {
	var out []string
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	case map[string]any:
		for k := range t {
			out = append(out, k)
		}
		sort.Strings(out)
	case string:
		out = append(out, t)
	}
	return strings.Join(out, ", ")
}

func (p *poller) emitSchedule(pr *project, now time.Time) {
	p.emit(idSchedule, scheduleTable(pr.tasks, pr.teleSched, pr.hasTele, p.loc, now))
}

// readMigrations compares database/migrations with the rows of the migrations
// table: pending ones first, then those that ran, newest first. Laravel does
// not record when a migration ran, only its batch; the date shown is the one
// in the file name (when the migration was written).
func (p *poller) readMigrations(ctx context.Context, db appDB, pr *project) {
	ran, err := db.Migrations(ctx, p.cfg.String("migrations_table", "migrations"))
	if err != nil {
		pr.pending = -1
		if noTable(err) {
			p.hint(idMigr, "No migrations table: this database has not been migrated")
		} else {
			p.hint(idMigr, "migrations table: "+describeDBErr(err))
		}
		return
	}
	names := make([]string, len(ran))
	var last int64
	for i, r := range ran {
		names[i] = r.Name
		last = max(last, r.Batch)
	}
	pending := pendingMigrations(pr.dir, names)
	pr.pending, pr.batchNo = len(pending), last
	p.emit(idMigr, migrationsTable(pending, ran, max(p.cfg.Int("migrations_limit", 25), 1)))
}

// migrationsTable lists pending migrations (they run in this order), then the
// ones that ran, newest first, up to limit rows.
func migrationsTable(pending []string, ran []migRow, limit int) module.TableData {
	tb := module.TableData{Columns: cols("MIGRATION", "STATE", ">BATCH", "WRITTEN")}
	for _, m := range pending {
		tb.Rows = append(tb.Rows, []module.Cell{cell(m), sevCell("pending", module.SevWarn), cell(""), cell(migrationDate(m))})
	}
	for i, r := range ran {
		if len(tb.Rows) >= limit {
			tb.Rows = append(tb.Rows, []module.Cell{cell(fmt.Sprintf("… and %d older", len(ran)-i)), cell(""), cell(""), cell("")})
			break
		}
		tb.Rows = append(tb.Rows, []module.Cell{cell(r.Name), sevCell("ran", module.SevOK), cell(strconv.FormatInt(r.Batch, 10)), cell(migrationDate(r.Name))})
	}
	if len(tb.Rows) == 0 {
		tb.Rows = [][]module.Cell{{cell("no migrations"), cell(""), cell(""), cell("")}}
	}
	return tb
}

// migrationDate is the YYYY-MM-DD at the start of a migration's name.
func migrationDate(name string) string {
	if len(name) >= 10 && name[4] == '_' && name[7] == '_' {
		return name[:4] + "-" + name[5:7] + "-" + name[8:10]
	}
	return ""
}

// pendingMigrations lists the files in database/migrations the database has not run.
func pendingMigrations(dir string, ran []string) []string {
	done := make(map[string]bool, len(ran))
	for _, r := range ran {
		done[r] = true
	}
	files, _ := filepath.Glob(filepath.Join(dir, "database", "migrations", "*.php"))
	sort.Strings(files)
	var out []string
	for _, f := range files {
		n := strings.TrimSuffix(filepath.Base(f), ".php")
		if !done[n] {
			out = append(out, n)
		}
	}
	return out
}

func (p *poller) readSessions(ctx context.Context, db appDB, now time.Time) {
	driver := get(p.cur.env, "", "SESSION_DRIVER")
	win := max(p.cfg.Duration("session_active", 5*time.Minute), time.Minute)
	note := func(msg string) {
		p.emit(idSessions, module.StatData{Items: []module.KV{{Key: "note", Value: msg}}})
	}
	if driver != "" && driver != "database" && driver != "file" {
		note(fmt.Sprintf("Sessions are kept in %q, not in the database or in files; they cannot be counted from here", driver))
		return
	}
	if driver != "file" {
		st, err := db.Sessions(ctx, p.cfg.String("session_table", "sessions"), now.Add(-win).Unix())
		switch {
		case err == nil:
			p.emit(idSessions, module.StatData{Items: []module.KV{
				{Key: "active (" + win.String() + ")", Value: strconv.FormatInt(st.Active, 10)},
				{Key: "logged in", Value: strconv.FormatInt(st.Users, 10)},
				{Key: "guests", Value: strconv.FormatInt(max(st.Active-st.Users, 0), 10)},
				{Key: "stored", Value: strconv.FormatInt(st.Total, 10)},
			}})
			return
		case !noTable(err):
			note("sessions table: " + describeDBErr(err))
			return
		case driver == "database":
			note("SESSION_DRIVER=database but there is no sessions table (php artisan session:table, then migrate)")
			return
		}
		// no driver named and no table: Laravel's older default is files
	}
	active, total, ok := fileSessions(filepath.Join(p.cur.dir, "storage", "framework", "sessions"), now.Add(-win))
	if !ok {
		note("Sessions are not stored in the database or in storage/framework/sessions (SESSION_DRIVER is " + map[bool]string{true: "unset", false: driver}[driver == ""] + ")")
		return
	}
	p.emit(idSessions, module.StatData{Items: []module.KV{
		{Key: "active (" + win.String() + ")", Value: strconv.Itoa(active)},
		{Key: "stored", Value: strconv.Itoa(total)},
		{Key: "note", Value: "file sessions: logged-in users cannot be told apart"},
	}})
}

// fileSessions counts the session files (SESSION_DRIVER=file): one per
// visitor, its modification time is the last activity.
func fileSessions(dir string, since time.Time) (active, total int, ok bool) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, false
	}
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		total++
		if fi, err := e.Info(); err == nil && fi.ModTime().After(since) {
			active++
		}
	}
	return active, total, total > 0
}

func batchesTable(bs []batch, now time.Time) module.TableData {
	tb := module.TableData{Columns: cols("BATCH", ">DONE", ">FAILED", "STATE", ">STARTED")}
	for _, b := range bs {
		state, sev := "running", module.SevNone
		switch {
		case b.Cancelled:
			state, sev = "cancelled", module.SevWarn
		case b.Finished && b.Failed > 0:
			state, sev = "finished with failures", module.SevError
		case b.Finished:
			state = "finished"
		}
		done := b.Total - b.Pending
		pct := 0
		if b.Total > 0 {
			pct = int(done * 100 / b.Total)
		}
		failSev := module.SevNone
		if b.Failed > 0 {
			failSev = module.SevError
		}
		tb.Rows = append(tb.Rows, []module.Cell{cell(oneLine(b.Name, 50)), cell(fmt.Sprintf("%d/%d %d%%", done, b.Total, pct)),
			sevCell(strconv.FormatInt(b.Failed, 10), failSev), sevCell(state, sev), cell(shortAgo(now.Sub(time.Unix(b.Created, 0))))})
	}
	return tb
}
