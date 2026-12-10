package laravel

import (
	"strings"
	"testing"
	"time"
)

const kernelSrc = `<?php
class Kernel {
    protected function schedule(Schedule $schedule): void
    {
        // $schedule->command('commented:out')->daily();
        $schedule->command('reports:hourly')->hourly()->withoutOverlapping();
        $schedule->command(PruneOrders::class, ['--days=30'])->dailyAt('03:00')->onOneServer();
        $schedule->job(new App\Jobs\SyncStock)->everyFiveMinutes();
        $schedule->call(function () {
            DB::table('x')->delete();
            Log::info('cleanup; done');
        })->name('cleanup')->weeklyOn(1, '8:00');
        $schedule->exec('node /app/x.js')->cron('*/10 * * * *')->runInBackground();
        $schedule->command('every:minute');
    }
}
`

func TestParseSchedule(t *testing.T) {
	got := parseSchedule(kernelSrc + "\nSchedule::command('queue:prune-batches')->daily();\n")
	want := []struct{ name, when, flags string }{
		{"reports:hourly", "hourly", "no overlap"},
		{"PruneOrders", "daily at 03:00", "one server"},
		{"SyncStock", "every five minutes", ""},
		{"closure: cleanup", "weekly on 1, 8:00", ""},
		{"node /app/x.js", "cron */10 * * * *", "background"},
		{"every:minute", "every minute", ""},
		{"queue:prune-batches", "daily", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("%d tasks: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Name != w.name || got[i].When != w.when || strings.Join(got[i].Flags, ", ") != w.flags {
			t.Errorf("%d: %+v want %+v", i, got[i], w)
		}
	}
}

func TestScheduleTableWithTelescope(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tasks := parseSchedule(kernelSrc)[:2]
	runs := []teleEntry{
		{Created: "2026-12-10 11:00:01", Content: map[string]any{"command": "'/usr/bin/php' 'artisan' reports:hourly", "expression": "0 * * * *"}},
		{Created: "2026-12-10 10:00:00", Content: map[string]any{"command": "legacy:thing", "expression": "0 10 * * *"}},
	}
	tb := scheduleTable(tasks, runs, true, time.UTC, now)
	if len(tb.Columns) != 4 || len(tb.Rows) != 3 || tb.Rows[0][3].Text != "11:00:01" || tb.Rows[1][3].Text != "never seen" || tb.Rows[2][0].Text != "legacy:thing" {
		t.Errorf("%+v", tb.Rows)
	}
	if tb := scheduleTable(tasks, nil, false, time.UTC, now); len(tb.Columns) != 3 {
		t.Errorf("%+v", tb.Columns)
	}
	if tb := scheduleTable(nil, nil, false, time.UTC, now); !strings.Contains(tb.Rows[0][0].Text, "no scheduled tasks") {
		t.Errorf("%+v", tb.Rows)
	}
}

func TestSchedulerSeen(t *testing.T) {
	if got := schedulerSeen("/srv/shop", []workerGroup{{Command: "schedule:work", Count: 1}}); got != "schedule:work" {
		t.Errorf("%q", got)
	}
}
