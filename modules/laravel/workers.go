package laravel

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// artisan commands that keep running and matter to an operator.
var longRunning = []string{"queue:work", "queue:listen", "horizon", "horizon:supervisor", "schedule:work", "octane:start", "reverb:start", "pulse:work", "pulse:check"}

type workerGroup struct {
	Command string
	Count   int
	RSS     uint64 // bytes
}

// findWorkers lists running `php artisan <long running command>` processes that
// belong to dir. A process counts when its cwd or its command line points at
// dir; processes whose cwd cannot be read (other users) are matched by command line only.
func findWorkers(procs []module.Process, dir string, pageSize uint64) []workerGroup {
	groups := map[string]*workerGroup{}
	for _, p := range procs {
		if !strings.HasPrefix(p.Comm, "php") {
			continue
		}
		raw, err := os.ReadFile("/proc/" + strconv.Itoa(p.PID) + "/cmdline")
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		cmd, ok := artisanCommand(args)
		if !ok {
			continue
		}
		cwd, _ := os.Readlink("/proc/" + strconv.Itoa(p.PID) + "/cwd")
		if !belongs(cwd, args, dir) {
			continue
		}
		g := groups[cmd]
		if g == nil {
			g = &workerGroup{Command: cmd}
			groups[cmd] = g
		}
		g.Count++
		g.RSS += p.RSSPages * pageSize
	}
	out := make([]workerGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Command < out[j].Command })
	return out
}

// artisanCommand returns the artisan command (with its --queue option, which
// tells workers apart) when args run one of the long-running ones.
func artisanCommand(args []string) (string, bool) {
	for i, a := range args {
		if filepath.Base(a) != "artisan" || i+1 >= len(args) {
			continue
		}
		cmd := args[i+1]
		if !contains(longRunning, cmd) {
			return "", false
		}
		for _, o := range args[i+2:] {
			if q, ok := strings.CutPrefix(o, "--queue="); ok {
				return cmd + " --queue=" + q, true
			}
		}
		return cmd, true
	}
	return "", false
}

func belongs(cwd string, args []string, dir string) bool {
	if cwd != "" && (cwd == dir || strings.HasPrefix(cwd, dir+"/")) {
		return true
	}
	for _, a := range args {
		if strings.HasPrefix(a, dir+"/") {
			return true
		}
	}
	return false
}

func workersTable(gs []workerGroup) module.TableData {
	t := module.TableData{Columns: []module.Column{{Title: "PROCESS"}, {Title: "COUNT", Align: module.AlignRight}, {Title: "MEMORY", Align: module.AlignRight}}}
	for _, g := range gs {
		t.Rows = append(t.Rows, []module.Cell{{Text: g.Command}, {Text: strconv.Itoa(g.Count)}, {Text: module.FormatBytes(float64(g.RSS))}})
	}
	if len(gs) == 0 {
		t.Rows = [][]module.Cell{{{Text: "no artisan workers in this container (they may run in another pod or machine)"}, {}, {}}}
	}
	return t
}

func workerSummary(gs []workerGroup) string {
	if len(gs) == 0 {
		return "none running"
	}
	parts := make([]string, len(gs))
	for i, g := range gs {
		parts[i] = fmt.Sprintf("%s ×%d", g.Command, g.Count)
	}
	return strings.Join(parts, ", ")
}
