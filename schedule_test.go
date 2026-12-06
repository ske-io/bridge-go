package bridge

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

func add(t *testing.T, s *Schedule, name, expr string, task func(context.Context) error, opts ...EntryOption) {
	t.Helper()
	if err := s.Add(name, expr, task, opts...); err != nil {
		t.Fatal(err)
	}
}

func scheduledAt(t *testing.T, value string) {
	t.Helper()
	t.Setenv("SKE_SCHEDULED_AT", value)
	t.Setenv("MAINTENANCE_MODE", "")
}

func TestRunScheduleRunsTheEntriesDueInTheScheduledMinuteInOrder(t *testing.T) {
	onPlatform(t)
	// 03:00:42 UTC on a Friday: the minute 03:00 decides.
	scheduledAt(t, "2026-03-06T03:00:42.5Z")
	var ran []string
	task := func(name string) func(context.Context) error {
		return func(context.Context) error { time.Sleep(10 * time.Millisecond); ran = append(ran, name); return nil }
	}
	s := NewSchedule()
	add(t, s, "every-minute", "* * * * *", task("every-minute"))
	add(t, s, "at-three", "0 3 * * *", task("at-three"))
	add(t, s, "at-four", "0 4 * * *", task("at-four"))
	add(t, s, "paris-four", "0 4 * * *", task("paris-four"), InZone("Europe/Paris")) // 04:00 in Paris is 03:00 UTC
	add(t, s, "mondays", "0 3 * * mon", task("mondays"))

	if err := RunSchedule(context.Background(), s, WithLogger(quiet)); err != nil {
		t.Fatal(err)
	}
	if want := []string{"every-minute", "at-three", "paris-four"}; !reflect.DeepEqual(ran, want) {
		t.Fatalf("ran %v", ran)
	}
}

func TestAFailingEntryFailsTheRunWithoutStoppingTheOthers(t *testing.T) {
	onPlatform(t)
	scheduledAt(t, "2026-03-06T03:00:00+01:00")
	var ran []string
	s := NewSchedule()
	add(t, s, "fails", "* * * * *", func(context.Context) error { return errors.New("db down") })
	add(t, s, "panics", "* * * * *", func(context.Context) error { panic("kaput") })
	add(t, s, "fine", "* * * * *", func(context.Context) error { ran = append(ran, "fine"); return nil })

	err := RunSchedule(context.Background(), s, WithLogger(quiet))
	if err == nil || !strings.Contains(err.Error(), "fails") || !strings.Contains(err.Error(), "db down") || !strings.Contains(err.Error(), "panics") {
		t.Fatalf("error %v", err)
	}
	if !reflect.DeepEqual(ran, []string{"fine"}) {
		t.Fatalf("ran %v", ran)
	}
}

func TestEntriesAreSkippedInMaintenanceUnlessMarked(t *testing.T) {
	var ran []string
	s := NewSchedule()
	add(t, s, "normal", "* * * * *", func(context.Context) error { ran = append(ran, "normal"); return nil })
	add(t, s, "anyway", "* * * * *", func(context.Context) error { ran = append(ran, "anyway"); return nil }, EvenInMaintenance())

	onPlatform(t)
	scheduledAt(t, "2026-03-06T03:00:00Z")
	t.Setenv("MAINTENANCE_MODE", "true")
	if err := RunSchedule(context.Background(), s, WithLogger(quiet)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ran, []string{"anyway"}) {
		t.Fatalf("in maintenance ran %v", ran)
	}

	ran = nil
	offPlatform(t)
	if err := RunSchedule(context.Background(), s, WithLogger(quiet)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ran, []string{"normal", "anyway"}) {
		t.Fatalf("off the platform ran %v", ran)
	}
}

func TestWithoutAScheduledTimeTheClockDecides(t *testing.T) {
	onPlatform(t)
	ran := 0
	s := NewSchedule()
	add(t, s, "always", "* * * * *", func(context.Context) error { ran++; return nil })
	for _, v := range []string{"", "yesterday", "2026-03-06T03:00:00"} { // no offset: not RFC 3339
		scheduledAt(t, v)
		if err := RunSchedule(context.Background(), s, WithLogger(quiet)); err != nil {
			t.Fatal(err)
		}
	}
	if ran != 3 {
		t.Fatalf("ran %d times", ran)
	}
}

func TestASecondLevelEntryRunsOnceAMinuteWithAWarning(t *testing.T) {
	onPlatform(t)
	scheduledAt(t, "2026-03-06T03:00:00Z")
	var buf bytes.Buffer
	ran := 0
	s := NewSchedule()
	add(t, s, "fast", "*/10 * * * * *", func(context.Context) error { ran++; return nil })
	if err := RunSchedule(context.Background(), s, WithLogger(slog.New(NewLogHandler(&buf, nil)))); err != nil {
		t.Fatal(err)
	}
	if ran != 1 || !strings.Contains(buf.String(), `"level_name":"WARNING"`) || !strings.Contains(buf.String(), "fast (*/10 * * * * *)") {
		t.Fatalf("ran %d, logs %s", ran, buf.String())
	}
}

func TestAddingAnEntryChecksItAtOnce(t *testing.T) {
	s := NewSchedule()
	noop := func(context.Context) error { return nil }
	add(t, s, "taken", "* * * * *", noop)
	for name, err := range map[string]error{
		"no name":         s.Add("", "* * * * *", noop),
		"no task":         s.Add("x", "* * * * *", nil),
		"a bad cron":      s.Add("x", "61 * * * *", noop),
		"an unknown zone": s.Add("x", "* * * * *", noop, InZone("Mars/Olympus")),
		"a taken name":    s.Add("taken", "* * * * *", noop),
	} {
		if err == nil {
			t.Errorf("%s was added", name)
		}
	}
}

func TestOffThePlatformTheRunWaitsForTheJobsItsEntriesDispatched(t *testing.T) {
	offPlatform(t)
	t.Setenv("SKE_QUEUE_SYNC", "")
	scheduledAt(t, "")
	jobs := NewJobs()
	done := false
	define(t, jobs, "slow", func(context.Context, Job) error { time.Sleep(200 * time.Millisecond); done = true; return nil })
	define(t, jobs, "fails", func(context.Context, Job) error { return errors.New("job broke") })

	s := NewSchedule()
	add(t, s, "dispatches", "* * * * *", func(ctx context.Context) error {
		_, err := jobs.Dispatch(ctx, "slow", nil)
		return err
	})
	if err := RunSchedule(context.Background(), s, WithJobs(jobs), WithLogger(quiet)); err != nil || !done {
		t.Fatalf("err %v, done %v", err, done)
	}

	failing := NewSchedule()
	add(t, failing, "dispatches", "* * * * *", func(ctx context.Context) error {
		_, err := jobs.Dispatch(ctx, "fails", nil)
		return err
	})
	if err := RunSchedule(context.Background(), failing, WithJobs(jobs), WithLogger(quiet)); err == nil || !strings.Contains(err.Error(), "fails [") {
		t.Fatalf("err %v", err)
	}

	late := NewSchedule()
	add(t, late, "dispatches", "* * * * *", func(ctx context.Context) error {
		_, err := jobs.Dispatch(ctx, "slow", nil, Delay(900*time.Second))
		return err
	})
	started := time.Now()
	if err := RunSchedule(context.Background(), late, WithJobs(jobs), WithLogger(quiet)); err == nil || !strings.Contains(err.Error(), "not run") || time.Since(started) > time.Second {
		t.Fatalf("err %v after %s", err, time.Since(started))
	}
}

func TestRunScheduleWithoutAScheduleIsAnError(t *testing.T) {
	if err := RunSchedule(context.Background(), nil); err == nil {
		t.Fatal("no error")
	}
}
