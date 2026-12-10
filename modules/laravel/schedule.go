package laravel

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// task is one entry of the application's scheduler, read from the PHP source.
type task struct {
	Name  string // command, class or "closure"
	When  string // "daily at 03:00", "cron */5 * * * *"
	Flags []string
}

var (
	scheduleFiles = []string{"app/Console/Kernel.php", "routes/console.php"}

	blockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	lineComment  = regexp.MustCompile(`(?m)^\s*(//|#).*$`)
	startRe      = regexp.MustCompile(`(?:\$schedule\s*->|Schedule\s*::)\s*(\w+)\s*\(`)
	callRe       = regexp.MustCompile(`->\s*(\w+)\s*\(([^()]*(?:\([^()]*\)[^()]*)*)\)`)
	argClassRe   = regexp.MustCompile(`([\w\\]+)::class`)
	argStrRe     = regexp.MustCompile(`^\s*(?:'([^']*)'|"([^"]*)")`)
	newRe        = regexp.MustCompile(`new\s+([\w\\]+)`)

	whenRe = regexp.MustCompile(`^(every\w*|hourly\w*|daily\w*|twice\w*|weekly\w*|monthly\w*|quarterly\w*|yearly\w*|cron|weekdays|weekends|` +
		`sundays|mondays|tuesdays|wednesdays|thursdays|fridays|saturdays|days|at|between|unlessBetween|timezone|lastDayOfMonth)$`)
	flagNames = map[string]string{"withoutOverlapping": "no overlap", "onOneServer": "one server", "runInBackground": "background",
		"evenInMaintenanceMode": "in maintenance"}
)

// readSchedule extracts the scheduled tasks from Kernel.php and routes/console.php.
// It is a best-effort reading of the source, not a PHP parser: tasks built in
// loops or from config are not found.
func readSchedule(dir string) []task {
	var out []task
	for _, f := range scheduleFiles {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			continue
		}
		out = append(out, parseSchedule(string(b))...)
	}
	return out
}

func parseSchedule(src string) []task {
	src = blockComment.ReplaceAllString(src, "")
	src = lineComment.ReplaceAllString(src, "")
	var out []task
	for _, loc := range startRe.FindAllStringSubmatchIndex(src, -1) {
		kind := src[loc[2]:loc[3]]
		end := argsEnd(src, loc[1])
		if end < 0 {
			continue
		}
		args := src[loc[1]:end]
		chain := src[end+1 : stmtEnd(src, end+1)]
		t := task{}
		switch kind {
		case "command", "exec":
			t.Name = firstArg(args)
		case "job":
			t.Name = firstArg(args)
			if n := newRe.FindStringSubmatch(args); n != nil {
				t.Name = shortClass(n[1])
			}
		case "call":
			t.Name = "closure"
		default:
			continue // Schedule::macro(), ::useCache() ...
		}
		var when []string
		for _, c := range callRe.FindAllStringSubmatch(chain, -1) {
			name := c[1]
			if name == "name" || name == "description" {
				if t.Name == "closure" {
					t.Name = "closure: " + firstArg(c[2])
				}
				continue
			}
			if whenRe.MatchString(name) {
				when = append(when, words(name, c[2]))
			} else if f, ok := flagNames[name]; ok {
				t.Flags = append(t.Flags, f)
			}
		}
		if t.Name == "" {
			t.Name = strings.TrimSpace(oneLine(args, 60))
		}
		t.When = strings.Join(when, " ")
		if t.When == "" {
			t.When = "every minute"
		}
		out = append(out, t)
	}
	return out
}

// firstArg is the first argument as text: a string, or Foo::class as Foo.
func firstArg(args string) string {
	if m := argStrRe.FindStringSubmatch(args); m != nil {
		return m[1] + m[2]
	}
	if m := argClassRe.FindStringSubmatch(args); m != nil {
		return shortClass(m[1])
	}
	return strings.TrimSpace(args)
}

// words turns dailyAt('03:00') into "daily at 03:00".
func words(method, args string) string {
	var b strings.Builder
	for i, r := range method {
		if i > 0 && unicode.IsUpper(r) {
			b.WriteByte(' ')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	s := b.String()
	args = strings.TrimSpace(strings.NewReplacer("'", "", `"`, "").Replace(args))
	if args != "" {
		s += " " + args
	}
	return s
}

// schedulerSeen says what runs the scheduler: a schedule:work process, or a
// cron entry for schedule:run. Entries of other users and containers are invisible.
func schedulerSeen(dir string, workers []workerGroup) string {
	for _, w := range workers {
		if strings.Contains(w.Command, "schedule:work") {
			return "schedule:work"
		}
	}
	files := []string{"/etc/crontab"}
	for _, pat := range []string{"/etc/cron.d/*", "/var/spool/cron/crontabs/*", "/var/spool/cron/*"} {
		m, _ := filepath.Glob(pat)
		files = append(files, m...)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			if !strings.HasPrefix(l, "#") && strings.Contains(l, "schedule:run") && strings.Contains(l, dir) {
				return "cron (" + f + ")"
			}
		}
	}
	return ""
}

// scheduleTable lists the tasks; entries Telescope recorded say when each ran last.
func scheduleTable(tasks []task, runs []teleEntry, withRuns bool, loc *time.Location, now time.Time) module.TableData {
	cs := []string{"COMMAND", "WHEN", "FLAGS"}
	if withRuns {
		cs = append(cs, "LAST RAN")
	}
	tb := module.TableData{Columns: cols(cs...)}
	seen := map[int]bool{}
	last := func(name string) string {
		for i, e := range runs { // newest first
			if c := str(e.Content, "command"); c != "" && (strings.HasSuffix(c, name) || strings.Contains(c, name+" ") || c == name) {
				seen[i] = true
				return clock(e.Created, loc, now)
			}
		}
		return "never seen"
	}
	row := func(name, when, flags, ran string) []module.Cell {
		r := []module.Cell{cell(oneLine(name, 80)), cell(when), cell(flags)}
		if withRuns {
			r = append(r, cell(ran))
		}
		return r
	}
	for _, t := range tasks {
		ran := ""
		if withRuns {
			ran = last(t.Name)
		}
		tb.Rows = append(tb.Rows, row(t.Name, t.When, strings.Join(t.Flags, ", "), ran))
	}
	for i, e := range runs { // ran, but not in the source (built dynamically)
		if c := str(e.Content, "command"); withRuns && !seen[i] && !hasRow(tb.Rows, c) {
			tb.Rows = append(tb.Rows, row(c, str(e.Content, "expression"), "", clock(e.Created, loc, now)))
		}
	}
	if len(tb.Rows) == 0 {
		tb.Rows = [][]module.Cell{row("no scheduled tasks found in app/Console/Kernel.php or routes/console.php", "", "", "")}
	}
	return tb
}

func hasRow(rows [][]module.Cell, name string) bool {
	for _, r := range rows {
		if len(r) > 0 && r[0].Text == oneLine(name, 80) {
			return true
		}
	}
	return false
}

// argsEnd returns the index of the ")" that closes a call whose arguments
// start at i, skipping quoted strings; -1 when unbalanced.
func argsEnd(src string, i int) int {
	depth := 1
	for ; i < len(src); i++ {
		switch c := src[i]; c {
		case '\'', '"':
			for i++; i < len(src) && src[i] != c; i++ {
				if src[i] == '\\' {
					i++
				}
			}
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// stmtEnd returns the index of the ";" that ends the statement, ignoring
// those inside brackets, braces or strings (a closure body).
func stmtEnd(src string, i int) int {
	depth := 0
	for ; i < len(src); i++ {
		switch c := src[i]; c {
		case '\'', '"':
			for i++; i < len(src) && src[i] != c; i++ {
				if src[i] == '\\' {
					i++
				}
			}
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth--
		case ';':
			if depth <= 0 {
				return i
			}
		}
	}
	return len(src)
}
