package bridge

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Schedule is the application's scheduled entries. No timer runs in the
// application: once a minute the platform runs the environment's scheduler
// command, which calls [RunSchedule] to run the entries due that minute and
// exits.
type Schedule struct {
	mu      sync.Mutex
	entries []entry
}

type entry struct {
	name              string
	expression        string
	cron              cron
	zone              string
	location          *time.Location
	evenInMaintenance bool
	task              func(context.Context) error
}

// EntryOption configures one scheduled entry.
type EntryOption func(*entry)

// InZone reads the entry's expression in the IANA time zone name, in place
// of the process's own (UTC on the platform unless TZ is set).
func InZone(name string) EntryOption {
	return func(e *entry) { e.zone = name }
}

// EvenInMaintenance runs the entry while the app is in maintenance mode too.
func EvenInMaintenance() EntryOption {
	return func(e *entry) { e.evenInMaintenance = true }
}

// NewSchedule returns an empty schedule.
func NewSchedule() *Schedule {
	return &Schedule{}
}

// Add adds the entry name, running task in the minutes the cron expression
// matches. It fails when the name is empty or taken, the expression cannot
// be read or the time zone is unknown, so a mistake shows when the app
// starts rather than when the entry should have run.
//
// The expression has five fields (minute, hour, day of month, month, day of
// week) or six with seconds first. Fields take *, numbers, ranges (1-5),
// steps (*/15) and lists, and month and day names (jan, mon-fri); @hourly,
// @daily, @weekly, @monthly, @yearly and the like work too. When both day
// fields are set, a day matching either is due, as in classic cron.
func (s *Schedule) Add(name, expression string, task func(ctx context.Context) error, opts ...EntryOption) error {
	if name == "" {
		return errors.New("bridge: a scheduled entry needs a name")
	}
	if task == nil {
		return fmt.Errorf("bridge: scheduled entry %q needs a task", name)
	}
	c, err := parseCron(expression)
	if err != nil {
		return fmt.Errorf("bridge: scheduled entry %q: %w", name, err)
	}
	e := entry{name: name, expression: strings.TrimSpace(expression), cron: c, location: time.Local, task: task}
	for _, opt := range opts {
		if opt != nil {
			opt(&e)
		}
	}
	if e.zone != "" {
		if e.location, err = time.LoadLocation(e.zone); err != nil {
			return fmt.Errorf("bridge: scheduled entry %q: %w", name, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.entries {
		if other.name == name {
			return fmt.Errorf("bridge: a scheduled entry named %q is already defined", name)
		}
	}
	s.entries = append(s.entries, e)
	return nil
}

// localJobsWait is how long, off the platform, a run waits for the jobs its
// entries dispatched.
const localJobsWait = time.Minute

var rfc3339 = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[Tt ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[Zz]|[+-]\d{2}:\d{2})$`)

// RunSchedule runs the entries of s due in this minute, one after the other
// in this goroutine, each awaited, and returns an error naming every entry
// that failed (a failing entry does not stop the others). The application
// calls it from its scheduler command and exits non-zero on an error:
//
//	if len(os.Args) > 1 && os.Args[1] == "schedule" {
//		if err := bridge.RunSchedule(ctx, schedule, bridge.WithJobs(jobs)); err != nil {
//			os.Exit(1)
//		}
//		return
//	}
//
// The minute is the one the platform scheduled the run for, which it
// passes as SKE_SCHEDULED_AT (an RFC 3339 time), so a run that starts late
// or is retried runs that minute's entries; without it the clock decides.
// Nothing is remembered between runs: a tick the platform delivers twice
// runs its entries twice, so an entry that must never run twice guards
// itself. While the app is in maintenance mode, an entry runs only when it
// is marked [EvenInMaintenance].
//
// Off the platform, Dispatch runs jobs in this process; given the jobs with
// [WithJobs], the run waits for those its entries dispatched (and those
// they dispatch in turn), at most a minute, and a job that fails, finishes
// late or would start after the wait fails the run.
func RunSchedule(ctx context.Context, s *Schedule, opts ...Option) error {
	if s == nil {
		return errors.New("bridge: RunSchedule needs a schedule")
	}
	o := newOptions(opts)
	log := o.log()
	local := !OnPlatform() && o.jobs != nil && o.jobs.startLocal()

	minute := scheduledMinute(ctx, o)
	paused := MaintenanceActive()

	s.mu.Lock()
	entries := append([]entry(nil), s.entries...)
	s.mu.Unlock()

	var failures []error
	var secondLevel []string
	ranAny := false
	for _, e := range entries {
		if !e.cron.due(minute, e.location) {
			continue
		}
		ranAny = true
		if paused && !e.evenInMaintenance {
			log.InfoContext(ctx, "Skipped "+e.name+": maintenance mode is on")
			continue
		}
		if e.cron.secondLevel {
			secondLevel = append(secondLevel, fmt.Sprintf("%s (%s)", e.name, e.expression))
		}
		started := time.Now()
		if err := runTask(ctx, e.task); err != nil {
			log.ErrorContext(ctx, "Scheduled entry "+e.name+" failed", ExceptionKey, err)
			failures = append(failures, fmt.Errorf("scheduled entry %s: %w", e.name, err))
			continue
		}
		log.InfoContext(ctx, fmt.Sprintf("Ran %s in %dms", e.name, time.Since(started).Milliseconds()))
	}

	// One line for the run, however many entries: the same warning every
	// minute for each would drown the log.
	if len(secondLevel) > 0 {
		log.WarnContext(ctx, fmt.Sprintf("%d scheduled entries run more than once a minute, but the schedule runs once a minute; each ran once this minute: %s",
			len(secondLevel), strings.Join(secondLevel, ", ")))
	}
	if !ranAny {
		log.DebugContext(ctx, "Nothing is due")
	}

	if local {
		r := o.jobs.settleLocal(localJobsWait)
		for _, job := range r.unfinished {
			failures = append(failures, fmt.Errorf("job %s was not run: it was still pending %s after the schedule ran", job, localJobsWait))
		}
		for _, job := range r.late {
			failures = append(failures, fmt.Errorf("job %s finished after the %s wait for the schedule's jobs", job, localJobsWait))
		}
		for _, job := range r.failed {
			failures = append(failures, fmt.Errorf("job %s dispatched by the schedule failed", job))
		}
	}
	return errors.Join(failures...)
}

// scheduledMinute is the minute this run is for.
func scheduledMinute(ctx context.Context, o *options) time.Time {
	at := time.Now()
	if value := strings.TrimSpace(getenv("SKE_SCHEDULED_AT")); value != "" {
		parsed, err := time.Parse(time.RFC3339Nano, strings.Replace(strings.Replace(value, " ", "T", 1), "t", "T", 1))
		if rfc3339.MatchString(value) && err == nil {
			at = parsed
		} else {
			o.log().WarnContext(ctx, fmt.Sprintf("SKE_SCHEDULED_AT %q is not an RFC 3339 time with an offset; using the clock", value))
		}
	}
	return at.Truncate(time.Minute)
}

// runTask runs task, turning a panic into an error.
func runTask(ctx context.Context, task func(context.Context) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	return task(ctx)
}
