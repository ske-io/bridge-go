package bridge

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// waitsForCancel is a job that runs until its context is done.
func waitsForCancel(ctx context.Context, _ Job) error {
	<-ctx.Done()
	return ctx.Err()
}

// busy is a job that takes d whatever its context says, as CPU-bound code
// that never checks it does.
func busy(d time.Duration) JobFunc {
	return func(context.Context, Job) error {
		time.Sleep(d)
		return nil
	}
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func TestAJobPastItsTimeLimitIsCancelledAndFollowsTheTriesPolicy(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "slow", waitsForCancel)

	// A 2s queue timeout leaves the job max(1, 2 - min(5, 1)) = 1s.
	started := time.Now()
	first := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "slow", 1, 1)}, map[string]any{"timeout": 2, "tries": 2, "backoff": 7, "deadline_ms": ms(time.Now().Add(time.Minute))})).Outcomes[0]
	took := time.Since(started)
	if took < 900*time.Millisecond || took > 1900*time.Millisecond {
		t.Fatalf("took %s", took)
	}
	if first["released"] != true || first["release_delay"] != float64(7) || !strings.Contains(first["error"].(string), "time limit") {
		t.Fatalf("first %v", first)
	}
	if _, ok := first["keeps_tries"]; ok {
		t.Fatalf("a counted release says it keeps tries: %v", first)
	}

	last := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "slow", 1, 2)}, map[string]any{"timeout": 2, "tries": 2, "backoff": 7, "deadline_ms": ms(time.Now().Add(time.Minute))})).Outcomes[0]
	if last["deleted"] != false || last["failed"] != true || last["dead_letter"] != true {
		t.Fatalf("last %v", last)
	}
}

func TestAHandlerThatReturnsPastItsLimitIsNeverDeleted(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "blocks", busy(1500*time.Millisecond))
	got := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "blocks", 1, 1)}, map[string]any{"timeout": 2, "tries": 2, "backoff": 7, "deadline_ms": ms(time.Now().Add(time.Minute))})).Outcomes[0]
	if got["deleted"] != false || got["released"] != true || got["release_delay"] != float64(7) {
		t.Fatalf("outcome %v", got)
	}
}

func TestRecordsReachedAfterTheBatchDeadlineAreReleasedUnstartedKeepingTheirTries(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "late", func(context.Context, Job) error { t.Error("ran"); return nil })
	a := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "late", 1, 3), rec("m2", "late", 1, 3)}, map[string]any{"tries": 3, "deadline_ms": ms(time.Now().Add(-time.Second))}))
	for i, o := range a.Outcomes {
		want := outcome([]string{"m1", "m2"}[i], map[string]any{"released": true, "keeps_tries": true, "attempts": float64(3), "error": "not started: the batch's time ran out"})
		if !equalJSON(o, want) {
			t.Fatalf("got %v", o)
		}
	}
}

func TestAFirstJobThatRunsToTheBatchDeadlineOwnsThatTimeout(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "overrun", waitsForCancel)

	// As on the platform: the deadline is the 2s timeout less the platform's
	// own margin, so the batch has 1.8s less 0.9s, just under the job's 1s.
	first := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "overrun", 1, 1)}, map[string]any{"timeout": 2, "tries": 2, "backoff": 7, "deadline_ms": ms(time.Now().Add(1800 * time.Millisecond))})).Outcomes[0]
	if _, keeps := first["keeps_tries"]; first["released"] != true || first["release_delay"] != float64(7) || keeps {
		t.Fatalf("first %v", first)
	}

	// 2s left keeps back 1s, well before the job's own 55s, but nothing else
	// used the time: it fails on its last try.
	started := time.Now()
	last := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "overrun", 1, 1)}, map[string]any{"timeout": 60, "tries": 1, "deadline_ms": ms(time.Now().Add(2 * time.Second))})).Outcomes[0]
	if took := time.Since(started); took < 800*time.Millisecond || took > 1900*time.Millisecond {
		t.Fatalf("took %s", took)
	}
	if last["failed"] != true || last["dead_letter"] != true {
		t.Fatalf("last %v", last)
	}
}

func TestALaterJobCutShortByEarlierWorkIsReleasedKeepingItsTries(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "first", busy(500*time.Millisecond))
	define(t, jobs, "cut", waitsForCancel)

	// 3.6s left keeps back 1.8s: 1.8s for the batch, under the job's own 2s.
	a := deliver(t, jobs, batchBody([]map[string]any{rec("a", "first", 1, 1), rec("b", "cut", 1, 1)}, map[string]any{"timeout": 4, "tries": 1, "deadline_ms": ms(time.Now().Add(3600 * time.Millisecond))}))
	if a.Outcomes[0]["deleted"] != true {
		t.Fatalf("first %v", a.Outcomes[0])
	}
	want := outcome("b", map[string]any{"released": true, "keeps_tries": true, "error": "stopped at the batch's deadline"})
	if !equalJSON(a.Outcomes[1], want) {
		t.Fatalf("cut %v", a.Outcomes[1])
	}
}

func TestALaterJobIsCutOnlyWhenEarlierWorkTookMoreThanTheSlack(t *testing.T) {
	onPlatform(t)
	for _, c := range []struct {
		used time.Duration
		cut  bool
	}{{100 * time.Millisecond, false}, {400 * time.Millisecond, true}} {
		t.Run(c.used.String(), func(t *testing.T) {
			jobs := NewJobs()
			define(t, jobs, "first", busy(c.used))
			define(t, jobs, "second", waitsForCancel)
			// 4s left keeps back 2s: the batch has 2s, its full time, and the
			// slack is a tenth of it, 200ms.
			o := deliver(t, jobs, batchBody([]map[string]any{rec("a", "first", 1, 1), rec("b", "second", 1, 1)}, map[string]any{"timeout": 60, "tries": 1, "deadline_ms": ms(time.Now().Add(4 * time.Second))})).Outcomes[1]
			_, keeps := o["keeps_tries"]
			if c.cut && (o["released"] != true || !keeps || o["release_delay"] != nil) {
				t.Fatalf("not cut: %v", o)
			}
			if !c.cut && (o["failed"] != true || keeps) {
				t.Fatalf("cut: %v", o)
			}
		})
	}
}

func TestWithoutADeadlineTheBatchHasTheTimeoutBudgetFromArrival(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "first", busy(1200*time.Millisecond))
	define(t, jobs, "second", waitsForCancel)
	// A 4s timeout gives the batch 2s from arrival; the first job uses 1.2s.
	a := deliver(t, jobs, batchBody([]map[string]any{rec("a", "first", 1, 1), rec("b", "second", 1, 1)}, map[string]any{"timeout": 4, "tries": 1}))
	if a.Outcomes[0]["deleted"] != true || a.Outcomes[1]["released"] != true || a.Outcomes[1]["keeps_tries"] != true {
		t.Fatalf("outcomes %v", a.Outcomes)
	}
}

// withExit replaces how the handler ends the process.
type withExit func()

func (o withExit) applyHandler(c *handlerConfig) { c.exit = o }

func TestAHandlerStillRunningAfterTheGraceEndsTheProcessWithNothingAnswered(t *testing.T) {
	onPlatform(t)
	var logs syncBuffer
	release := make(chan struct{})
	defer close(release)
	exited := make(chan struct{}, 1)

	jobs := NewJobs()
	finished := false
	define(t, jobs, "finishes", func(context.Context, Job) error { finished = true; return nil })
	define(t, jobs, "stuck", func(context.Context, Job) error { <-release; return nil })
	define(t, jobs, "after", func(context.Context, Job) error { t.Error("a job ran after the process was ending"); return nil })
	h := Handler(WithJobs(jobs), WithLogger(slog.New(NewLogHandler(&logs, nil))), withExit(func() { exited <- struct{}{} }))

	started := time.Now()
	body := batchBody([]map[string]any{rec("a", "finishes", 1, 1), rec("b", "stuck", 1, 1), rec("c", "after", 1, 1)},
		map[string]any{"timeout": 2, "tries": 2, "deadline_ms": ms(time.Now().Add(time.Minute))})
	_, raw := do(t, h, "POST", "/__ske/queue", body, internal)
	took := time.Since(started)

	select {
	case <-exited:
	default:
		t.Fatal("the process was not ended")
	}
	if raw != "" {
		t.Fatalf("the batch was answered: %s", raw)
	}
	// The job's 1s, then the 1s grace.
	if took < 1900*time.Millisecond || took > 2500*time.Millisecond {
		t.Fatalf("ended after %s", took)
	}
	if !finished {
		t.Fatal("the first job did not run")
	}
	line := ""
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, `"level_name":"CRITICAL"`) {
			line = l
		}
	}
	for _, want := range []string{`"job":"stuck"`, `"message_id":"b"`, `"job_id":"` + jobID + `"`, "ending the process", "delivers the batch again"} {
		if !strings.Contains(line, want) {
			t.Fatalf("CRITICAL line %q lacks %s; logs:\n%s", line, want, logs.String())
		}
	}
}

func TestTheCutRuleBoundary(t *testing.T) {
	for _, c := range []struct {
		left, own, whole time.Duration
		cut              bool
	}{
		// Full time is the job's own 10s; the slack is 1s.
		{9000 * time.Millisecond, 10 * time.Second, 20 * time.Second, false},
		{8999 * time.Millisecond, 10 * time.Second, 20 * time.Second, true},
		// On the platform the batch is a little shorter than the job's own limit.
		{54 * time.Second, 55 * time.Second, 54 * time.Second, false},
		{53 * time.Second, 55 * time.Second, 54 * time.Second, false},
		{52999 * time.Millisecond, 55 * time.Second, 54 * time.Second, true},
		// A short batch: a tenth of it.
		{450 * time.Millisecond, 55 * time.Second, 500 * time.Millisecond, false},
		{449 * time.Millisecond, 55 * time.Second, 500 * time.Millisecond, true},
	} {
		if got := cutByBatch(c.left, c.own, c.whole); got != c.cut {
			t.Errorf("cutByBatch(%s, %s, %s) = %v", c.left, c.own, c.whole, got)
		}
	}
}

func TestJobTimeKeepsAMarginForAnswering(t *testing.T) {
	for timeout, want := range map[int]time.Duration{1: time.Second, 2: time.Second, 4: 2 * time.Second, 9: 5 * time.Second, 10: 5 * time.Second, 60: 55 * time.Second} {
		if got := jobTime(timeout); got != want {
			t.Errorf("jobTime(%d) = %s, want %s", timeout, got, want)
		}
	}
}

func equalJSON(got, want map[string]any) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

// syncBuffer is a bytes.Buffer safe to write from the job goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// panickingHandler is a slog handler whose every record panics.
type panickingHandler struct{ slog.Handler }

func (panickingHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (panickingHandler) Handle(context.Context, slog.Record) error { panic("log sink down") }
func (h panickingHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }
func (h panickingHandler) WithGroup(string) slog.Handler           { return h }

func TestAStuckHandlerEndsTheProcessEvenWhenTheLoggerPanics(t *testing.T) {
	onPlatform(t)
	release := make(chan struct{})
	defer close(release)
	exited := make(chan struct{}, 1)
	jobs := NewJobs()
	define(t, jobs, "stuck", func(context.Context, Job) error { <-release; return nil })
	h := Handler(WithJobs(jobs), WithLogger(slog.New(panickingHandler{})), withExit(func() { exited <- struct{}{} }))

	body := batchBody([]map[string]any{rec("a", "stuck", 1, 1)}, map[string]any{"timeout": 2, "deadline_ms": ms(time.Now().Add(time.Minute))})
	func() {
		defer func() { _ = recover() }()
		do(t, h, "POST", "/__ske/queue", body, internal)
	}()
	select {
	case <-exited:
	default:
		t.Fatal("the process was not ended")
	}
}

func TestNoJobStartsOnceTheQueueRequestIsGone(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	ctx, cancel := context.WithCancel(context.Background())
	define(t, jobs, "first", func(context.Context, Job) error { cancel(); return nil })
	define(t, jobs, "second", func(context.Context, Job) error { t.Error("a job started after the request was gone"); return nil })
	h := Handler(WithJobs(jobs), withExit(func() { t.Error("the process was ended") }))

	body := batchBody([]map[string]any{rec("a", "first", 1, 1), rec("b", "second", 1, 1)}, map[string]any{"timeout": 30, "deadline_ms": ms(time.Now().Add(time.Minute))})
	req := httptest.NewRequest("POST", "/__ske/queue", strings.NewReader(body)).WithContext(ctx)
	for k, v := range internal {
		req.Header.Set(k, v)
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Body.Len() != 0 {
		t.Fatalf("answered a request that was gone: %s", res.Body.String())
	}
}
