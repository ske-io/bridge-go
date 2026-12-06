package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// sent is one message the fake queue was given.
type sent struct {
	url   string
	body  string
	delay time.Duration
}

// fakeQueue stands in for SQS.
type fakeQueue struct {
	mu   sync.Mutex
	sent []sent
	err  error
}

func (f *fakeQueue) SendMessage(_ context.Context, url, body string, delay time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, sent{url, body, delay})
	return nil
}

func sqsEnv(t *testing.T, queues string) {
	t.Helper()
	t.Setenv("SQS_PREFIX", "https://sqs.ca-central-1.amazonaws.com/123456789012/")
	t.Setenv("SQS_SUFFIX", "-production")
	t.Setenv("SQS_QUEUE", "")
	t.Setenv("SQS_QUEUES", queues)
	t.Setenv("SKE_QUEUE_SYNC", "")
}

func TestDefiningAJobNeedsANameAHandlerAndANewName(t *testing.T) {
	jobs := NewJobs()
	noop := func(context.Context, Job) error { return nil }
	if err := jobs.Define("", noop); err == nil {
		t.Error("an empty name was taken")
	}
	if err := jobs.Define("x", nil); err == nil {
		t.Error("a nil handler was taken")
	}
	if err := jobs.Define("x", noop); err != nil {
		t.Fatal(err)
	}
	if err := jobs.Define("x", noop); err == nil {
		t.Error("a name was defined twice")
	}
}

func TestOnThePlatformDispatchSendsTheJobToTheEnvironmentsQueue(t *testing.T) {
	onPlatform(t)
	sqsEnv(t, "default,emails")
	q := &fakeQueue{}
	jobs := NewJobs(WithSender(q))
	define(t, jobs, "welcome", func(context.Context, Job) error { t.Error("ran here"); return nil })

	id, err := jobs.Dispatch(context.Background(), "welcome", map[string]int{"user": 7})
	if err != nil {
		t.Fatal(err)
	}
	if !isUUID(id) || id[14] != '4' {
		t.Fatalf("id %q is not a UUID v4", id)
	}
	if _, err := jobs.Dispatch(context.Background(), "welcome", nil, OnQueue("emails"), Delay(30*time.Second)); err != nil {
		t.Fatal(err)
	}

	if len(q.sent) != 2 {
		t.Fatalf("sent %v", q.sent)
	}
	if q.sent[0].url != "https://sqs.ca-central-1.amazonaws.com/123456789012/default-production" || q.sent[0].delay != 0 {
		t.Fatalf("first %+v", q.sent[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(q.sent[0].body), &body); err != nil {
		t.Fatal(err)
	}
	if body["job"] != "welcome" || body["id"] != id || body["payload"].(map[string]any)["user"] != float64(7) || len(body) != 3 {
		t.Fatalf("body %s", q.sent[0].body)
	}
	if q.sent[1].url != "https://sqs.ca-central-1.amazonaws.com/123456789012/emails-production" || q.sent[1].delay != 30*time.Second || !strings.Contains(q.sent[1].body, `"payload":null`) {
		t.Fatalf("second %+v", q.sent[1])
	}
}

func TestTheDefaultQueueIsSQSQueue(t *testing.T) {
	onPlatform(t)
	sqsEnv(t, "")
	t.Setenv("SQS_QUEUE", "jobs")
	q := &fakeQueue{}
	jobs := NewJobs(WithSender(q))
	define(t, jobs, "a", func(context.Context, Job) error { return nil })
	if _, err := jobs.Dispatch(context.Background(), "a", 1); err != nil {
		t.Fatal(err)
	}
	if q.sent[0].url != "https://sqs.ca-central-1.amazonaws.com/123456789012/jobs-production" {
		t.Fatalf("url %s", q.sent[0].url)
	}
}

func TestDispatchRefusesWhatCannotBeSent(t *testing.T) {
	onPlatform(t)
	sqsEnv(t, "default")
	q := &fakeQueue{}
	jobs := NewJobs(WithSender(q))
	define(t, jobs, "a", func(context.Context, Job) error { return nil })
	ctx := context.Background()

	for name, dispatch := range map[string]func() error{
		"an undefined job":           func() error { _, err := jobs.Dispatch(ctx, "nope", 1); return err },
		"a queue not listed":         func() error { _, err := jobs.Dispatch(ctx, "a", 1, OnQueue("other")); return err },
		"a delay past 900s":          func() error { _, err := jobs.Dispatch(ctx, "a", 1, Delay(901*time.Second)); return err },
		"a negative delay":           func() error { _, err := jobs.Dispatch(ctx, "a", 1, Delay(-time.Second)); return err },
		"a part-second delay":        func() error { _, err := jobs.Dispatch(ctx, "a", 1, Delay(1500*time.Millisecond)); return err },
		"a payload that is not JSON": func() error { _, err := jobs.Dispatch(ctx, "a", make(chan int)); return err },
	} {
		if dispatch() == nil {
			t.Errorf("%s was dispatched", name)
		}
	}
	if len(q.sent) != 0 {
		t.Fatalf("sent %v", q.sent)
	}

	t.Setenv("SQS_PREFIX", "")
	if _, err := jobs.Dispatch(ctx, "a", 1); err == nil {
		t.Error("dispatched with no SQS_PREFIX")
	}
	t.Setenv("SQS_PREFIX", "https://sqs/1")
	q.err = errors.New("throttled")
	if _, err := jobs.Dispatch(ctx, "a", 1); err == nil || !strings.Contains(err.Error(), "throttled") {
		t.Errorf("a refused send: %v", err)
	}
}

func TestOffThePlatformWithQueueSyncTheJobRunsBeforeDispatchReturns(t *testing.T) {
	offPlatform(t)
	t.Setenv("SKE_QUEUE_SYNC", "1")
	jobs := NewJobs()
	var got Job
	define(t, jobs, "a", func(_ context.Context, job Job) error { got = job; return nil })
	define(t, jobs, "fails", func(context.Context, Job) error { return errors.New("nope") })

	id, err := jobs.Dispatch(context.Background(), "a", map[string]any{"at": time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != id || got.Name != "a" || got.Attempts != 1 || string(got.Payload) != `{"at":"2026-01-02T03:04:05Z"}` {
		t.Fatalf("job %+v", got)
	}
	if _, err := jobs.Dispatch(context.Background(), "fails", nil); err == nil || err.Error() != "nope" {
		t.Fatalf("error %v", err)
	}
}

func TestOffThePlatformDispatchRunsTheJobInThisProcessLater(t *testing.T) {
	offPlatform(t)
	t.Setenv("SKE_QUEUE_SYNC", "")
	jobs := NewJobs(WithSender(&fakeQueue{err: errors.New("must not be used")}))
	ran := make(chan Job, 1)
	block := make(chan struct{})
	define(t, jobs, "a", func(_ context.Context, job Job) error { <-block; ran <- job; return nil })

	id, err := jobs.Dispatch(context.Background(), "a", 7)
	if err != nil {
		t.Fatal(err)
	}
	close(block) // dispatch returned before the job finished
	select {
	case job := <-ran:
		if job.ID != id || string(job.Payload) != "7" {
			t.Fatalf("job %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the job did not run")
	}
}

func TestAJobThatFailsOffThePlatformIsLoggedToTheJobsLogger(t *testing.T) {
	offPlatform(t)
	t.Setenv("SKE_QUEUE_SYNC", "")
	var logs syncBuffer
	jobs := NewJobs(WithLogger(slog.New(NewLogHandler(&logs, nil))))
	define(t, jobs, "fails", func(context.Context, Job) error { panic("kaput") })
	if _, err := jobs.Dispatch(context.Background(), "fails", nil); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); !strings.Contains(logs.String(), "kaput"); {
		if time.Now().After(deadline) {
			t.Fatalf("logs %q", logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(logs.String(), `"channel":"bridge"`) || !strings.Contains(logs.String(), `"job":"fails"`) {
		t.Fatalf("logs %s", logs.String())
	}
}
