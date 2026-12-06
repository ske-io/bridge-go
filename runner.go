package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// How the queue route runs a batch.
//
// The platform posts a batch of records and the queue's settings. Each
// record is run once, in order, and gets exactly one outcome:
//
//   - An unreadable body, or one naming a job this process does not define,
//     fails at once: running it again cannot help.
//   - A delivery already past tries (the total attempts allowed, 1 when
//     unset) fails without running.
//   - The handler returned nil: deleted.
//   - The handler returned an error, panicked or ran out of time: released
//     after backoff seconds while tries are left, else failed.
//   - The batch's time ran out before the job started, or earlier work in
//     the batch left it short of its full time and it ran out (see
//     cutByBatch): released at once, keeping its tries.
//
// Time: each job has timeout seconds less a margin (5 seconds, or half the
// timeout when that is less) for reporting outcomes. The batch has one
// deadline as well: the platform's deadline_ms less the same kind of margin,
// or else the job time counted from when the batch's request arrived. A
// job's limit is the earlier of the two.
//
// Stopping a job: when it runs out of time its context is cancelled, and the
// handler has a short grace to return. A handler that returns late counts
// as out of time, never done. Go cannot stop a goroutine from outside, so a
// handler still running when the grace ends is abandoned: it is logged as
// CRITICAL, the batch goes on, and the job's outcome is the timeout's
// (released or failed, never deleted), so the message is not acknowledged
// while the handler may still act. Such a handler may still be running when
// the message is delivered again; a handler must return when its context is
// done.
const (
	// margin is the most kept back from a timeout or deadline for answering.
	margin = 5 * time.Second
	// grace is how long past its limit a job is waited for, at most.
	grace = time.Second
	// maxCutSlack is the most of a job's full time that earlier work in its
	// batch may take with the job still owning a timeout.
	maxCutSlack = time.Second
	// maxReleaseDelay is SQS's longest visibility timeout, in seconds.
	maxReleaseDelay = 43200
)

// jobTime is how long a job may run on a queue with the given timeout.
func jobTime(timeoutSeconds int) time.Duration {
	return time.Duration(max(1, timeoutSeconds-min(5, timeoutSeconds/2))) * time.Second
}

// cutByBatch reports whether the batch's deadline, left away as a job
// starts, cuts the job short of its full time because earlier work in the
// batch used that time up. A job's full time is what it gets as the batch's
// first: its own limit, or the whole batch when that is shorter (on the
// platform it is, a little). A later job is cut only when the time before
// it took more than a tenth of its full time, a second at most; less than
// that is the bridge's own work between records.
func cutByBatch(left, own, whole time.Duration) bool {
	full := min(own, whole)
	return left < full-min(maxCutSlack, max(full, 0)/10)
}

type policy struct {
	tries   int
	backoff int
	job     time.Duration
	cutoff  time.Time
	end     time.Time
	whole   time.Duration
}

func (o *options) runBatch(ctx context.Context, records []json.RawMessage, rawOptions json.RawMessage, received time.Time) []queueOutcome {
	var opts map[string]json.RawMessage
	_ = json.Unmarshal(rawOptions, &opts)

	timeout := positiveInt(opts["timeout"], 60)
	p := policy{
		tries:   positiveInt(opts["tries"], 1),
		backoff: min(nonNegativeInt(opts["backoff"], 0), maxReleaseDelay),
		job:     jobTime(timeout),
	}
	if deadlineMs := positiveInt(opts["deadline_ms"], 0); deadlineMs > 0 {
		deadline := time.UnixMilli(int64(deadlineMs))
		p.cutoff = deadline.Add(-min(margin, max(deadline.Sub(received), 0)/2))
		p.end = deadline
	} else {
		p.cutoff = received.Add(p.job)
		p.end = received.Add(time.Duration(timeout) * time.Second)
	}
	p.whole = p.cutoff.Sub(received)

	outcomes := make([]queueOutcome, 0, len(records))
	for _, record := range records {
		outcomes = append(outcomes, o.runOne(ctx, record, p))
	}
	return outcomes
}

func (o *options) runOne(ctx context.Context, raw json.RawMessage, p policy) queueOutcome {
	var record map[string]json.RawMessage
	_ = json.Unmarshal(raw, &record)
	messageID := text(record["message_id"])
	attempts := positiveInt(record["attempts"], 1)
	log := o.log()

	msg, err := decodeMessage(record["body"])
	if err != nil {
		log.ErrorContext(ctx, fmt.Sprintf("Message %s is not a job: %s", messageID, err))
		return failed(messageID, attempts, "unreadable message: "+err.Error())
	}
	fn, ok := o.jobs.handler(msg.Job)
	if !ok {
		log.ErrorContext(ctx, fmt.Sprintf("Message %s names job %s, which is not defined", messageID, msg.Job))
		return failed(messageID, attempts, fmt.Sprintf("job %q is not defined", msg.Job))
	}
	if attempts > p.tries {
		return failed(messageID, attempts, fmt.Sprintf("delivered %d times, more than the %d tries allowed", attempts, p.tries))
	}

	started := time.Now()
	left := p.cutoff.Sub(started)
	if left <= 0 {
		return releasedForTime(messageID, attempts, "not started: the batch's time ran out")
	}
	cut := cutByBatch(left, p.job, p.whole)
	limit := min(left, p.job)
	stopAt := started.Add(limit)
	label := fmt.Sprintf("Job %s [%s]", msg.Job, msg.ID)

	jobCtx, cancel := context.WithDeadline(ctx, stopAt)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runHandler(jobCtx, fn, Job{ID: msg.ID, Name: msg.Job, Attempts: attempts, Payload: msg.Payload})
	}()

	var jobErr error
	timedOut := false
	select {
	case jobErr = <-done:
		// A handler that ignores its context can return past its limit:
		// whatever it returned, it is out of time, and never acknowledged.
		timedOut = time.Now().After(stopAt)
	case <-jobCtx.Done():
		timedOut = true
		wait := max(0, min(grace, time.Until(p.end)/2))
		select {
		case jobErr = <-done:
		case <-time.After(wait):
			log.Log(ctx, LevelCritical, fmt.Sprintf("%s is still running %dms past its time limit; it is abandoned and its message is not acknowledged", label, wait.Milliseconds()))
		}
	}

	if !timedOut {
		if jobErr == nil {
			return deleted(messageID, attempts)
		}
		log.ErrorContext(ctx, label+" failed", ExceptionKey, jobErr)
		return o.retryOrFail(messageID, attempts, p, jobErr.Error())
	}
	if jobErr != nil && jobErr != context.DeadlineExceeded {
		log.ErrorContext(ctx, label+" failed after it ran out of time", ExceptionKey, jobErr)
	}
	if cut {
		log.WarnContext(ctx, label+" was stopped at the batch's deadline; it runs again in a later delivery")
		return releasedForTime(messageID, attempts, "stopped at the batch's deadline")
	}
	return o.retryOrFail(messageID, attempts, p, fmt.Sprintf("%s ran past its %s time limit", label, limit.Round(time.Second)))
}

func (o *options) retryOrFail(messageID string, attempts int, p policy, reason string) queueOutcome {
	if attempts < p.tries {
		return released(messageID, attempts, p.backoff, reason)
	}
	return failed(messageID, attempts, reason)
}

// runHandler runs fn, turning a panic into an error: a panic in a job's
// goroutine would otherwise end the whole process.
func runHandler(ctx context.Context, fn JobFunc, job Job) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	return fn(ctx, job)
}

// positiveInt reads a JSON whole number above zero, or def.
func positiveInt(raw json.RawMessage, def int) int {
	n, ok := wholeNumber(raw)
	if !ok || n <= 0 {
		return def
	}
	return n
}

// nonNegativeInt reads a JSON whole number from zero, or def.
func nonNegativeInt(raw json.RawMessage, def int) int {
	n, ok := wholeNumber(raw)
	if !ok || n < 0 {
		return def
	}
	return n
}

func wholeNumber(raw json.RawMessage) (int, bool) {
	var n json.Number
	if len(raw) == 0 || raw[0] == '"' || json.Unmarshal(raw, &n) != nil {
		return 0, false
	}
	i, err := strconv.ParseInt(n.String(), 10, 64)
	if err != nil {
		f, ferr := n.Float64()
		if ferr != nil || f != float64(int64(f)) {
			return 0, false
		}
		i = int64(f)
	}
	return int(i), true
}

// text is a JSON string's value, or the JSON as written for anything else
// ("" when absent or null).
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	return string(raw)
}
