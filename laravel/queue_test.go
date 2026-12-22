package bridgelaravel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/queue"
)

// What the test jobs did; tests that use them don't run in parallel.
var (
	ran        atomic.Int32
	failedRuns atomic.Int32
	unblock    = make(chan struct{})
)

// testJob does what Mode says: ok, fail, release (itself for 30s), slow
// (runs until its context ends) or stuck (ignores its context).
type testJob struct {
	Mode string `json:"mode"`
}

func (testJob) JobName() string { return "test.job" }

func (j testJob) JobOptions() queue.Options {
	o := queue.Options{Tries: 2, Backoff: []time.Duration{5 * time.Second}}
	if j.Mode == "short" {
		o.Timeout = 500 * time.Millisecond
	}
	return o
}

func (j testJob) Handle(ctx context.Context) error {
	ran.Add(1)
	switch j.Mode {
	case "fail":
		return errors.New("the job broke")
	case "release":
		return queue.Release(30 * time.Second)
	case "stuck":
		<-unblock
	case "slow", "short":
		// Stops when told to, as a job should.
		<-ctx.Done()
		return ctx.Err()
	case "wrapped":
		<-ctx.Done()
		return fmt.Errorf("fetching the feed: %w", ctx.Err())
	}
	return nil
}

func (testJob) Failed(ctx context.Context, err error) error {
	failedRuns.Add(1)
	return nil
}

// uniqueJob is a testJob that ignores duplicate dispatches until it is done.
type uniqueJob struct{ testJob }

func (uniqueJob) JobName() string { return "test.unique" }

func (uniqueJob) JobOptions() queue.Options { return queue.Options{Tries: 2, UniqueFor: time.Hour} }

func resetJobs() {
	ran.Store(0)
	failedRuns.Store(0)
}

// recorder is a queue driver that keeps what is pushed to it: the
// application's sqs connection in these tests, so dispatching makes the
// payload the platform would deliver.
type recorder struct {
	mu     sync.Mutex
	pushed [][]byte
}

func (d *recorder) Push(_ context.Context, _ string, payload []byte, _ time.Duration) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pushed = append(d.pushed, payload)
	return nil
}

func (d *recorder) Reserve(context.Context, []string) (queue.Reserved, error) { return nil, nil }

func (d *recorder) Clear(context.Context, string) (int64, error) { return 0, nil }

// queueApp is an application on the platform with the test job, whose sqs
// connection keeps what it is sent.
func queueApp(t *testing.T, vars map[string]string) (*testApp, *recorder) {
	t.Helper()
	onPlatform(t)
	resetJobs()
	sent := &recorder{}
	all := map[string]string{
		"SQS_PREFIX": "https://sqs.eu-west-3.amazonaws.com/123456789012",
		"SQS_SUFFIX": "-production",
	}
	for k, v := range vars {
		all[k] = v
	}
	options := laravelOptions()
	options.Jobs = []any{testJob{}, uniqueJob{}}
	options.QueueConnections = map[string]queue.Connection{"sqs": {Driver: sent, Queue: "default"}}
	if all["DATABASE_URL"] != "" {
		options.Drivers = []db.Driver{sqlite.Driver}
		options.Migrations = []db.Migration{{Name: "0001_01_01_000002_create_jobs_table", Run: queue.CreateTables}}
	}
	return newApp(t, all, options), sent
}

// dispatch dispatches job with the framework's own API, and returns the
// SQS message body the framework's driver would send for it.
func dispatch(t *testing.T, app *testApp, sent *recorder, job any) string {
	t.Helper()
	if _, err := queue.Dispatch(app.Context(t.Context()), job); err != nil {
		t.Fatal(err)
	}
	sent.mu.Lock()
	defer sent.mu.Unlock()
	return envelopeOf(string(sent.pushed[len(sent.pushed)-1]))
}

func envelopeOf(payload string) string {
	body, _ := json.Marshal(map[string]any{"payload": payload})
	return string(body)
}

type record struct {
	MessageID string `json:"message_id"`
	Body      string `json:"body"`
	Queue     string `json:"queue,omitempty"`
	Attempts  int    `json:"attempts,omitempty"`
}

// deliver posts records as the platform does, with options, and returns
// the outcomes.
func deliver(t *testing.T, app *testApp, options map[string]any, records ...record) []outcome {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"source": "sqs", "records": records, "options": options})
	res := app.do(http.MethodPost, "/__ske/queue", string(body), internal())
	if res.Code != http.StatusOK {
		t.Fatalf("queue: %d %s", res.Code, res.Body)
	}
	var answer struct {
		Processed int       `json:"processed"`
		Outcomes  []outcome `json:"outcomes"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &answer); err != nil {
		t.Fatalf("queue answer %s: %v", res.Body, err)
	}
	if answer.Processed != len(answer.Outcomes) || len(answer.Outcomes) != len(records) {
		t.Fatalf("queue answer: %s", res.Body)
	}
	return answer.Outcomes
}

func TestSQSBecomesTheDefaultConnection(t *testing.T) {
	t.Run("with queues", func(t *testing.T) {
		app, _ := queueApp(t, map[string]string{"DATABASE_URL": "sqlite::memory:"})
		if got := queue.From(app.Context(t.Context())).DefaultConnection(); got != "sqs" {
			t.Fatalf("default connection %q, want sqs", got)
		}
	})
	t.Run("the platform's setting wins", func(t *testing.T) {
		t.Setenv("QUEUE_CONNECTION", "sync")
		app, _ := queueApp(t, map[string]string{"QUEUE_CONNECTION": "sync"})
		if got := queue.From(app.Context(t.Context())).DefaultConnection(); got != "sync" {
			t.Fatalf("default connection %q, want sync", got)
		}
	})
	t.Run("a local .env setting does not", func(t *testing.T) {
		app, _ := queueApp(t, map[string]string{"QUEUE_CONNECTION": "database"})
		if got := queue.From(app.Context(t.Context())).DefaultConnection(); got != "sqs" {
			t.Fatalf("default connection %q, want sqs", got)
		}
	})
	t.Run("off the platform", func(t *testing.T) {
		app := newApp(t, map[string]string{"SQS_PREFIX": "https://sqs.eu-west-3.amazonaws.com/123456789012"}, laravelOptions())
		if got := queue.From(app.Context(t.Context())).DefaultConnection(); got != "sync" {
			t.Fatalf("default connection %q, want sync", got)
		}
	})
	t.Run("without queues", func(t *testing.T) {
		app := newApp(t, nil, laravelOptions())
		if got := queue.From(app.Context(t.Context())).DefaultConnection(); got != "sync" {
			t.Fatalf("default connection %q, want sync", got)
		}
	})
}

func TestDeliveredJobRunsOnceAndIsDeleted(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "ok"})

	got := deliver(t, app, map[string]any{"timeout": 60}, record{MessageID: "m1", Body: body, Attempts: 1})
	if !got[0].Deleted || got[0].MessageID != "m1" || got[0].Attempts != 1 || ran.Load() != 1 {
		t.Fatalf("outcome %+v, ran %d", got[0], ran.Load())
	}
}

func TestFailedJobIsReleasedForItsBackoffWhileTriesAreLeft(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "fail"})

	got := deliver(t, app, nil, record{MessageID: "m1", Body: body, Attempts: 1})[0]
	if !got.Released || got.ReleaseDelay == nil || *got.ReleaseDelay != 5 || got.Failed || failedRuns.Load() != 0 {
		t.Fatalf("outcome %+v, Failed ran %d times", got, failedRuns.Load())
	}
}

func TestJobReleasingItselfIsReleasedForItsDelay(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "release"})

	got := deliver(t, app, nil, record{MessageID: "m1", Body: body, Attempts: 1})[0]
	if !got.Released || got.ReleaseDelay == nil || *got.ReleaseDelay != 30 {
		t.Fatalf("outcome %+v", got)
	}
}

func TestJobFailingForGoodWithoutAFailedJobsStoreIsADeadLetter(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "fail"})

	got := deliver(t, app, nil, record{MessageID: "m1", Body: body, Attempts: 2})[0]
	if !got.Failed || !got.DeadLetter || got.Error == nil || !strings.Contains(*got.Error, "the job broke") || failedRuns.Load() != 1 {
		t.Fatalf("outcome %+v, Failed ran %d times", got, failedRuns.Load())
	}
}

func TestJobFailingForGoodIsRecordedByTheFramework(t *testing.T) {
	app, sent := queueApp(t, map[string]string{"DATABASE_URL": "sqlite://" + filepath.Join(t.TempDir(), "app.sqlite")})
	if err := app.Call(t.Context(), console.New(strings.NewReader(""), io.Discard, io.Discard), "migrate", "--force"); err != nil {
		t.Fatal(err)
	}
	body := dispatch(t, app, sent, testJob{Mode: "fail"})

	got := deliver(t, app, nil, record{MessageID: "m1", Body: body, Queue: "default-production", Attempts: 2})[0]
	if !got.Failed || got.DeadLetter || failedRuns.Load() != 1 {
		t.Fatalf("outcome %+v, Failed ran %d times", got, failedRuns.Load())
	}
	failed, err := queue.From(app.Context(t.Context())).Failed().All(app.Context(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 1 || failed[0].Connection != "sqs" || failed[0].Queue != "default" || !strings.Contains(failed[0].Error, "the job broke") {
		t.Fatalf("failed jobs: %+v", failed)
	}
}

func TestDeliveryPastTheJobsTriesFailsWithoutRunning(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "ok"})

	got := deliver(t, app, nil, record{MessageID: "m1", Body: body, Attempts: 3})[0]
	if !got.Failed || ran.Load() != 0 {
		t.Fatalf("outcome %+v, ran %d", got, ran.Load())
	}
}

func TestUnreadableMessagesFail(t *testing.T) {
	app, _ := queueApp(t, nil)
	got := deliver(t, app, nil,
		record{MessageID: "m1", Body: "not json", Attempts: 1},
		record{MessageID: "m2", Body: `{"payload":"{\"job\":\"no.such.job\",\"id\":\"x\"}"}`, Attempts: 1},
	)
	for _, o := range got {
		if !o.Failed || o.Error == nil {
			t.Fatalf("outcome %+v", o)
		}
	}
}

func TestPlainPayloadBodyIsAccepted(t *testing.T) {
	app, sent := queueApp(t, nil)
	var env struct{ Payload string }
	_ = json.Unmarshal([]byte(dispatch(t, app, sent, testJob{Mode: "ok"})), &env)

	got := deliver(t, app, nil, record{MessageID: "m1", Body: env.Payload, Attempts: 1})[0]
	if !got.Deleted || ran.Load() != 1 {
		t.Fatalf("outcome %+v, ran %d", got, ran.Load())
	}
}

func TestCachedPayloadIsReadFromTheCache(t *testing.T) {
	app, sent := queueApp(t, nil)
	var env struct{ Payload string }
	_ = json.Unmarshal([]byte(dispatch(t, app, sent, testJob{Mode: "ok"})), &env)
	ctx := app.Context(t.Context())
	if err := cache.Put(ctx, "laravel:sqs-payloads:KEY", env.Payload, time.Hour); err != nil {
		t.Fatal(err)
	}

	got := deliver(t, app, nil,
		record{MessageID: "m1", Body: `{"payload":"laravel:sqs-payloads:KEY","cached":true}`, Attempts: 1},
		record{MessageID: "m2", Body: `{"payload":"laravel:sqs-payloads:GONE","cached":true}`, Attempts: 1},
	)
	if !got[0].Deleted || ran.Load() != 1 {
		t.Fatalf("cached payload: %+v, ran %d", got[0], ran.Load())
	}
	if !got[1].Failed {
		t.Fatalf("missing cached payload: %+v", got[1])
	}
}

// fakeSQS is an SQS endpoint that keeps the requests it gets.
type fakeSQS struct {
	url   string
	mu    sync.Mutex
	calls []map[string]any
}

func newFakeSQS(t *testing.T) *fakeSQS {
	f := &fakeSQS{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		in["action"] = r.Header.Get("X-Amz-Target")
		f.mu.Lock()
		f.calls = append(f.calls, in)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	f.url = server.URL
	return f
}

// earlyApp is a queue app whose sqs connection sends to f.
func earlyApp(t *testing.T, f *fakeSQS) (*testApp, *recorder) {
	return queueApp(t, map[string]string{
		"AWS_ENDPOINT_URL_SQS": f.url, "AWS_DEFAULT_REGION": "eu-west-3",
		"AWS_ACCESS_KEY_ID": "AKID", "AWS_SECRET_ACCESS_KEY": "secret",
	})
}

func TestEarlyDeliveryIsSentAgainForTheRestOfItsDelay(t *testing.T) {
	f := newFakeSQS(t)
	app, sent := earlyApp(t, f)
	var env struct{ Payload string }
	_ = json.Unmarshal([]byte(dispatch(t, app, sent, testJob{Mode: "ok"})), &env)
	due := time.Now().Add(20 * time.Minute).Unix()
	body, _ := json.Marshal(map[string]any{"payload": env.Payload, "available_at": due})

	got := deliver(t, app, nil, record{MessageID: "m1", Body: string(body), Queue: "default-production", Attempts: 1})[0]
	if !got.Deleted || ran.Load() != 0 {
		t.Fatalf("outcome %+v, ran %d", got, ran.Load())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	if len(calls) != 1 || calls[0]["action"] != "AmazonSQS.SendMessage" ||
		calls[0]["QueueUrl"] != "https://sqs.eu-west-3.amazonaws.com/123456789012/default-production" {
		t.Fatalf("SQS calls: %+v", calls)
	}
	// The rest of the delay is more than SQS's 15 minutes, so it goes as
	// one more hop with the same due time.
	var sentBody struct {
		Payload     string `json:"payload"`
		AvailableAt int64  `json:"available_at"`
	}
	_ = json.Unmarshal([]byte(calls[0]["MessageBody"].(string)), &sentBody)
	if calls[0]["DelaySeconds"] != float64(900) || sentBody.Payload != env.Payload || sentBody.AvailableAt < due-1 || sentBody.AvailableAt > due+1 {
		t.Fatalf("sent %+v, body %+v", calls[0], sentBody)
	}
}

func TestEarlyCachedDeliveryIsSentAgainAndItsOldKeyForgotten(t *testing.T) {
	f := newFakeSQS(t)
	app, sent := earlyApp(t, f)
	var env struct{ Payload string }
	_ = json.Unmarshal([]byte(dispatch(t, app, sent, testJob{Mode: "ok"})), &env)
	ctx := app.Context(t.Context())
	if err := cache.Put(ctx, "laravel:sqs-payloads:OLD", env.Payload, time.Hour); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"payload": "laravel:sqs-payloads:OLD", "cached": true, "available_at": time.Now().Add(5 * time.Minute).Unix()})

	got := deliver(t, app, nil, record{MessageID: "m1", Body: string(body), Attempts: 1})[0]
	if !got.Deleted || ran.Load() != 0 {
		t.Fatalf("outcome %+v, ran %d", got, ran.Load())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var sentBody struct{ Payload string }
	if len(f.calls) == 1 {
		_ = json.Unmarshal([]byte(f.calls[0]["MessageBody"].(string)), &sentBody)
	}
	if len(f.calls) != 1 || sentBody.Payload != env.Payload {
		t.Fatalf("SQS calls: %+v", f.calls)
	}
	if ok, _ := cache.Has(ctx, "laravel:sqs-payloads:OLD"); ok {
		t.Fatal("the old payload is still in the cache")
	}
}

func TestBatchOutOfTimeReleasesTheRestKeepingTries(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "ok"})

	got := deliver(t, app, map[string]any{"deadline_ms": time.Now().Add(-time.Second).UnixMilli()}, record{MessageID: "m1", Body: body, Attempts: 1})[0]
	if !got.Released || !got.KeepsTries || got.ReleaseDelay != nil || ran.Load() != 0 {
		t.Fatalf("outcome %+v, ran %d", got, ran.Load())
	}
}

func TestJobCutShortByTheBatchIsReleasedKeepingItsTries(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "slow"})

	// Its last try, and far less time than its own 60s timeout.
	got := deliver(t, app, map[string]any{"deadline_ms": time.Now().Add(2 * time.Second).UnixMilli()}, record{MessageID: "m1", Body: body, Attempts: 2})[0]
	if !got.Released || !got.KeepsTries || got.Failed || ran.Load() != 1 || failedRuns.Load() != 0 {
		t.Fatalf("outcome %+v, ran %d, Failed ran %d times", got, ran.Load(), failedRuns.Load())
	}
}

func TestJobStoppingWithAWrappedContextErrorIsReleasedToo(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "wrapped"})

	got := deliver(t, app, map[string]any{"deadline_ms": time.Now().Add(2 * time.Second).UnixMilli()}, record{MessageID: "m1", Body: body, Attempts: 2})[0]
	if !got.Released || !got.KeepsTries || failedRuns.Load() != 0 {
		t.Fatalf("outcome %+v, Failed ran %d times", got, failedRuns.Load())
	}
}

func TestJobsOwnTimeoutStillFailsTheAttempt(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "short"})

	// Its own 500ms timeout ends it long before the batch's cutoff.
	got := deliver(t, app, map[string]any{"deadline_ms": time.Now().Add(20 * time.Second).UnixMilli()}, record{MessageID: "m1", Body: body, Attempts: 2})[0]
	if !got.Failed || got.Released || failedRuns.Load() != 1 {
		t.Fatalf("outcome %+v, Failed ran %d times", got, failedRuns.Load())
	}
}

func TestJobIgnoringItsDeadlineEndsTheProcessUnanswered(t *testing.T) {
	app, sent := queueApp(t, nil)
	body := dispatch(t, app, sent, testJob{Mode: "stuck"})
	t.Cleanup(func() { close(unblock) })

	payload, _ := json.Marshal(map[string]any{
		"records": []record{{MessageID: "m1", Body: body, Attempts: 1}},
		"options": map[string]any{"deadline_ms": time.Now().Add(2 * time.Second).UnixMilli()},
	})
	res := app.do(http.MethodPost, "/__ske/queue", string(payload), internal())
	if !app.exited.Load() {
		t.Fatalf("the process was not ended; answered %d %s", res.Code, res.Body)
	}
	if strings.Contains(res.Body.String(), "outcomes") {
		t.Fatalf("a batch was answered: %s", res.Body)
	}
	var critical map[string]any
	for line := range strings.Lines(app.logs.String()) {
		if strings.Contains(line, "still running") {
			_ = json.Unmarshal([]byte(line), &critical)
		}
	}
	ctx, _ := critical["context"].(map[string]any)
	if critical["level_name"] != "CRITICAL" || ctx["job"] != "test.job" || ctx["job_id"] == nil || ctx["job_id"] == "" {
		t.Fatalf("the critical line doesn't name the job: %q", app.logs.String())
	}
}

var _ laravel.Package = (*Package)(nil)

func TestUniqueJobHoldsItsLockUntilItIsDone(t *testing.T) {
	// pushes dispatches the job again and says whether it was sent.
	pushes := func(app *testApp, sent *recorder, mode string) bool {
		before := len(sent.pushed)
		if _, err := queue.Dispatch(app.Context(t.Context()), uniqueJob{testJob{Mode: mode}}); err != nil {
			t.Fatal(err)
		}
		return len(sent.pushed) > before
	}
	for _, tc := range []struct {
		name, mode string
		attempts   int
		free       bool
	}{
		{"succeeded", "ok", 1, true},
		{"failed for good", "fail", 2, true},
		{"failed with tries left", "fail", 1, false},
		{"released", "release", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, sent := queueApp(t, nil)
			body := dispatch(t, app, sent, uniqueJob{testJob{Mode: tc.mode}})
			if pushes(app, sent, tc.mode) {
				t.Fatal("a duplicate was sent while the job was queued")
			}
			deliver(t, app, map[string]any{"timeout": 60}, record{MessageID: "m-1", Body: body, Attempts: tc.attempts})
			if ran.Load() != 1 {
				t.Fatalf("ran %d times, want 1", ran.Load())
			}
			if got := pushes(app, sent, tc.mode); got != tc.free {
				t.Fatalf("sent again after the job %s: %v, want %v", tc.name, got, tc.free)
			}
		})
	}
}

func TestUniqueJobStoppedAtTheDeadlineKeepsItsLock(t *testing.T) {
	app, sent := queueApp(t, nil)
	job := uniqueJob{testJob{Mode: "slow"}}
	body := dispatch(t, app, sent, job)
	got := deliver(t, app, map[string]any{"timeout": 1}, record{MessageID: "m-1", Body: body, Attempts: 1})[0]
	if !got.Released || !got.KeepsTries {
		t.Fatalf("outcome %+v, want released keeping its tries", got)
	}
	if _, err := queue.Dispatch(app.Context(t.Context()), job); err != nil {
		t.Fatal(err)
	}
	if len(sent.pushed) != 1 {
		t.Fatalf("%d messages sent, want the first only", len(sent.pushed))
	}
}

// The framework limits how long a request body may stall. A batch larger
// than its ordinary body limit, whose job outlasts that time, still runs to
// the batch's own deadline over a real connection.
func TestLongJobAndLargeBatchOutlastTheFrameworksBodyLimits(t *testing.T) {
	app, sent := queueApp(t, map[string]string{"SERVER_BODY_TIMEOUT": "1"})
	server := httptest.NewServer(app)
	defer server.Close()
	body, _ := json.Marshal(map[string]any{
		"records": []record{{MessageID: "m-1", Body: dispatch(t, app, sent, testJob{Mode: "slow"}), Attempts: 1}},
		"options": map[string]any{"timeout": 5},
		"padding": strings.Repeat("x", 5<<20),
	})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/__ske/queue", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = internal()
	started := time.Now()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got queueAnswer
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("queue: %d, %v", res.StatusCode, err)
	}
	if took := time.Since(started); took < 2*time.Second {
		t.Fatalf("the job was stopped after %s, before the batch's deadline", took)
	}
	if len(got.Outcomes) != 1 || !got.Outcomes[0].Released || !got.Outcomes[0].KeepsTries {
		t.Fatalf("outcomes %+v, want released keeping its tries", got.Outcomes)
	}
}

func TestBatchOverTheQueueRoutesLimitIsRefused(t *testing.T) {
	app, _ := queueApp(t, nil)
	res := app.do(http.MethodPost, "/__ske/queue", `{"padding":"`+strings.Repeat("x", maxBatchBytes)+`"}`, internal())
	if res.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("queue: %d, want 413", res.Code)
	}
}
