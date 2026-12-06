package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"testing"
)

// quiet discards the bridge's own records in tests that do not read them.
var quiet = slog.New(slog.DiscardHandler)

const jobID = "0d6c8f5e-2b1a-4c3d-8e9f-a1b2c3d4e5f6"

// rec is one delivered record whose body is a job message.
func rec(messageID, job string, payload any, attempts int) map[string]any {
	body, _ := json.Marshal(map[string]any{"job": job, "payload": payload, "id": jobID})
	r := map[string]any{"message_id": messageID, "body": string(body), "queue": "q"}
	if attempts != 0 {
		r["attempts"] = attempts
	}
	return r
}

func batchBody(records []map[string]any, opts map[string]any) string {
	b := map[string]any{"source": "sqs", "records": records}
	if opts != nil {
		b["options"] = opts
	}
	out, _ := json.Marshal(b)
	return string(out)
}

// answer is the queue route's JSON answer, decoded generically so the exact
// field set and its nulls are checked.
type answer struct {
	Processed int              `json:"processed"`
	Outcomes  []map[string]any `json:"outcomes"`
}

func deliver(t *testing.T, jobs *Jobs, body string) answer {
	t.Helper()
	res, raw := do(t, Handler(WithJobs(jobs), WithLogger(quiet)), "POST", "/__ske/queue", body, internal)
	if res.StatusCode != 200 {
		t.Fatalf("status %d: %s", res.StatusCode, raw)
	}
	var a answer
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatalf("answer %s: %v", raw, err)
	}
	if a.Processed != len(a.Outcomes) {
		t.Fatalf("processed %d for %d outcomes", a.Processed, len(a.Outcomes))
	}
	return a
}

// outcome is the full outcome expected, with the defaults filled in.
func outcome(messageID string, fields map[string]any) map[string]any {
	o := map[string]any{
		"message_id": messageID, "deleted": false, "released": false, "release_delay": nil,
		"failed": false, "dead_letter": false, "attempts": float64(1), "error": nil,
	}
	for k, v := range fields {
		o[k] = v
	}
	return o
}

func define(t *testing.T, jobs *Jobs, name string, fn JobFunc) {
	t.Helper()
	if err := jobs.Define(name, fn); err != nil {
		t.Fatal(err)
	}
}

func TestADoneJobIsDeletedAndGetsItsPayloadIDNameAndAttempt(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	var seen Job
	var payload struct {
		User int      `json:"user"`
		Tags []string `json:"tags"`
	}
	define(t, jobs, "ok", func(ctx context.Context, job Job) error {
		seen = job
		return job.Decode(&payload)
	})

	a := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "ok", map[string]any{"user": 7, "tags": []string{"a"}}, 2)}, map[string]any{"tries": 3}))

	want := []map[string]any{outcome("m1", map[string]any{"deleted": true, "attempts": float64(2)})}
	if !reflect.DeepEqual(a.Outcomes, want) {
		t.Fatalf("outcomes %v", a.Outcomes)
	}
	if seen.ID != jobID || seen.Name != "ok" || seen.Attempts != 2 || payload.User != 7 || payload.Tags[0] != "a" {
		t.Fatalf("job %+v payload %+v", seen, payload)
	}
}

func TestAttemptsDefaultToOne(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "ok", func(context.Context, Job) error { return nil })
	a := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "ok", nil, 0), rec("m2", "ok", nil, 0)}, nil))
	for _, o := range a.Outcomes {
		if o["attempts"] != float64(1) {
			t.Fatalf("attempts %v", o["attempts"])
		}
	}
	b := deliver(t, jobs, `{"records":[{"message_id":"m","body":`+mustQuote(rec("m", "ok", nil, 0)["body"].(string))+`,"attempts":0}]}`)
	if b.Outcomes[0]["attempts"] != float64(1) {
		t.Fatalf("attempts %v", b.Outcomes[0]["attempts"])
	}
}

func mustQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestAFailingJobIsReleasedWhileTriesAreLeftThenFailedAsADeadLetter(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "throws", func(context.Context, Job) error { return errors.New("boom") })
	one := func(attempts int, opts map[string]any) map[string]any {
		return deliver(t, jobs, batchBody([]map[string]any{rec("m1", "throws", map[string]any{}, attempts)}, opts)).Outcomes[0]
	}

	cases := []struct {
		name     string
		attempts int
		opts     map[string]any
		want     map[string]any
	}{
		{"first try", 1, map[string]any{"tries": 3, "backoff": 30},
			outcome("m1", map[string]any{"released": true, "release_delay": float64(30), "error": "boom"})},
		{"no backoff means no delay", 2, map[string]any{"tries": 3},
			outcome("m1", map[string]any{"released": true, "release_delay": float64(0), "attempts": float64(2), "error": "boom"})},
		{"last try", 3, map[string]any{"tries": 3, "backoff": 30},
			outcome("m1", map[string]any{"failed": true, "dead_letter": true, "attempts": float64(3), "error": "boom"})},
		{"tries default to 1", 1, map[string]any{"backoff": 9},
			outcome("m1", map[string]any{"failed": true, "dead_letter": true, "error": "boom"})},
		{"backoff is capped at the longest release", 1, map[string]any{"tries": 2, "backoff": 99999},
			outcome("m1", map[string]any{"released": true, "release_delay": float64(43200), "error": "boom"})},
		{"options of the wrong type count as unset", 1, map[string]any{"tries": "3", "backoff": -1},
			outcome("m1", map[string]any{"failed": true, "dead_letter": true, "error": "boom"})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := one(c.attempts, c.opts); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v\nwant %v", got, c.want)
			}
		})
	}
}

func TestAPanickingJobFailsLikeAnError(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "panics", func(context.Context, Job) error { panic("kaput") })
	got := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "panics", 1, 1)}, map[string]any{"tries": 2, "backoff": 1})).Outcomes[0]
	if got["released"] != true || got["error"] != "panic: kaput" {
		t.Fatalf("outcome %v", got)
	}
}

func TestADeliveryPastItsTriesFailsWithoutRunning(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	ran := false
	define(t, jobs, "past", func(context.Context, Job) error { ran = true; return nil })
	got := deliver(t, jobs, batchBody([]map[string]any{rec("m1", "past", 1, 4)}, map[string]any{"tries": 3})).Outcomes[0]
	if ran || got["failed"] != true || got["dead_letter"] != true || got["attempts"] != float64(4) {
		t.Fatalf("ran=%v outcome %v", ran, got)
	}
}

func TestAMessageThatIsNotAKnownJobFailsAtOnce(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "known", func(context.Context, Job) error { t.Error("ran"); return nil })
	bodies := []any{
		"not json",
		"[]",
		`{"payload":{},"id":"` + jobID + `"}`,
		`{"job":"","payload":{},"id":"` + jobID + `"}`,
		`{"job":7,"payload":{},"id":"` + jobID + `"}`,
		`{"job":"known","id":"` + jobID + `"}`,
		`{"job":"known","payload":{},"id":"not-a-uuid"}`,
		`{"job":"known","payload":{}}`,
		`{"job":"missing","payload":{},"id":"` + jobID + `"}`,
		42, // not text at all
	}
	records := make([]map[string]any, len(bodies))
	for i, b := range bodies {
		records[i] = map[string]any{"message_id": string(rune('a' + i)), "body": b, "attempts": 1}
	}
	a := deliver(t, jobs, batchBody(records, map[string]any{"tries": 5}))
	if len(a.Outcomes) != len(bodies) {
		t.Fatalf("%d outcomes", len(a.Outcomes))
	}
	for i, o := range a.Outcomes {
		if o["message_id"] != string(rune('a'+i)) || o["failed"] != true || o["dead_letter"] != true || o["deleted"] != false || o["released"] != false {
			t.Errorf("%v: %v", bodies[i], o)
		}
		if _, ok := o["error"].(string); !ok {
			t.Errorf("%v: no error", bodies[i])
		}
	}
}

func TestEveryRecordOfABatchGetsOneOutcomeInOrder(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	define(t, jobs, "ok", func(context.Context, Job) error { return nil })
	define(t, jobs, "bad", func(context.Context, Job) error { return errors.New("bad") })
	a := deliver(t, jobs, batchBody([]map[string]any{rec("a", "ok", 1, 1), rec("b", "bad", 2, 1), rec("c", "ok", 3, 1)}, map[string]any{"tries": 2, "backoff": 4}))
	var got [][]any
	for _, o := range a.Outcomes {
		got = append(got, []any{o["message_id"], o["deleted"], o["released"], o["failed"]})
	}
	want := [][]any{{"a", true, false, false}, {"b", false, true, false}, {"c", true, false, false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}
