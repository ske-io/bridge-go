package bridge

import (
	"context"
	"encoding/json"
	"errors"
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
// handler has a short grace to return; its outcome (never an
// acknowledgement) is reported only once it has. A handler that returns late
// counts as out of time, never done. Go cannot stop a goroutine from
// outside, so a handler still running when the grace ends, because it
// ignores its context, is ended the only way it can be: one CRITICAL record
// names it, and the process exits at once, with nothing of the batch
// answered. The platform sees the connection drop, counts the invocation as
// failed and delivers every message of the batch again, and the container,
// its app process gone, is replaced. Settling any of the batch instead
// would let the platform acknowledge a message whose handler can still act.
const (
	// answerMargin is the most kept back from a timeout or deadline for
	// answering.
	answerMargin = 5 * time.Second
	// stopGrace is how long past its limit a job is waited for, at most.
	stopGrace = time.Second
	// maxCutSlack is the most of a job's full time that earlier work in its
	// batch may take with the job still owning a timeout.
	maxCutSlack = time.Second
	// maxReleaseDelay is SQS's longest visibility timeout.
	maxReleaseDelay = 12 * time.Hour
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

// batchPolicy is how one batch's jobs are run.
type batchPolicy struct {
	tries   int
	backoff time.Duration
	// jobLimit is how long each job may run.
	jobLimit time.Duration
	// cutoff is when the batch stops starting jobs and stops running ones.
	cutoff time.Time
	// invocationEnd is when the platform ends the invocation.
	invocationEnd time.Time
	// batchTime is from the batch's arrival to its cutoff.
	batchTime time.Duration
}

// runBatch runs the batch; answered is false when the process is ending and
// nothing may be answered.
func (c *handlerConfig) runBatch(ctx context.Context, records []json.RawMessage, rawOptions json.RawMessage, received time.Time) (outcomes []queueOutcome, answered bool) {
	var opts map[string]json.RawMessage
	_ = json.Unmarshal(rawOptions, &opts)

	timeout := positiveInt(opts["timeout"], 60)
	p := batchPolicy{
		tries:    positiveInt(opts["tries"], 1),
		backoff:  min(time.Duration(nonNegativeInt(opts["backoff"], 0))*time.Second, maxReleaseDelay),
		jobLimit: jobTime(timeout),
	}
	if deadlineMs := positiveInt(opts["deadline_ms"], 0); deadlineMs > 0 {
		deadline := time.UnixMilli(int64(deadlineMs))
		p.cutoff = deadline.Add(-min(answerMargin, max(deadline.Sub(received), 0)/2))
		p.invocationEnd = deadline
	} else {
		p.cutoff = received.Add(p.jobLimit)
		p.invocationEnd = received.Add(time.Duration(timeout) * time.Second)
	}
	p.batchTime = p.cutoff.Sub(received)

	outcomes = make([]queueOutcome, 0, len(records))
	for _, record := range records {
		// The platform gave up on the request (the connection is gone):
		// nothing can be answered, so start nothing more. The batch is
		// delivered again.
		if ctx.Err() != nil {
			return nil, false
		}
		outcome, ok := c.runOne(ctx, record, p)
		if !ok {
			return nil, false
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes, true
}

func (c *handlerConfig) runOne(ctx context.Context, raw json.RawMessage, p batchPolicy) (queueOutcome, bool) {
	var record map[string]json.RawMessage
	_ = json.Unmarshal(raw, &record)
	messageID := jsonString(record["message_id"])
	attempts := positiveInt(record["attempts"], 1)
	log := c.logger.With("message_id", messageID)

	msg, err := decodeMessage(record["body"])
	if err != nil {
		log.ErrorContext(ctx, "A delivered message is not a job", "reason", err.Error())
		return failed(messageID, attempts, "unreadable message: "+err.Error()), true
	}
	log = log.With("job", msg.Job, "job_id", msg.ID)
	fn, ok := c.jobs.handler(msg.Job)
	if !ok {
		log.ErrorContext(ctx, "A delivered message names a job that is not defined")
		return failed(messageID, attempts, fmt.Sprintf("job %q is not defined", msg.Job)), true
	}
	if attempts > p.tries {
		return failed(messageID, attempts, fmt.Sprintf("delivered %d times, more than the %d tries allowed", attempts, p.tries)), true
	}

	started := time.Now()
	left := p.cutoff.Sub(started)
	if left <= 0 {
		return releasedForTime(messageID, attempts, "not started: the batch's time ran out"), true
	}
	cut := cutByBatch(left, p.jobLimit, p.batchTime)
	limit := min(left, p.jobLimit)
	stopAt := started.Add(limit)

	jobCtx, cancel := context.WithDeadline(ctx, stopAt)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		job := Job{ID: msg.ID, Name: msg.Job, Attempts: attempts, Payload: msg.Payload}
		done <- callRecovered(func() error { return fn(jobCtx, job) })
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
		grace := max(0, min(stopGrace, time.Until(p.invocationEnd)/2))
		select {
		case jobErr = <-done:
		case <-time.After(grace):
			// Deferred, so the process ends even when the logger fails.
			defer c.exit()
			log.Log(ctx, LevelCritical, "A job is still running past its time limit; ending the process so the platform delivers the batch again",
				"over_ms", grace.Milliseconds())
			return queueOutcome{}, false
		}
	}

	if !timedOut {
		if jobErr == nil {
			return deleted(messageID, attempts), true
		}
		log.ErrorContext(ctx, "A job failed", ExceptionKey, jobErr)
		return retryOrFail(messageID, attempts, p, jobErr.Error()), true
	}
	if jobErr != nil && !errors.Is(jobErr, context.DeadlineExceeded) {
		log.ErrorContext(ctx, "A job failed after it ran out of time", ExceptionKey, jobErr)
	}
	if cut {
		log.WarnContext(ctx, "A job was stopped at the batch's deadline; it runs again in a later delivery")
		return releasedForTime(messageID, attempts, "stopped at the batch's deadline"), true
	}
	return retryOrFail(messageID, attempts, p, fmt.Sprintf("job %s [%s] ran past its %s time limit", msg.Job, msg.ID, limit.Round(time.Second))), true
}

func retryOrFail(messageID string, attempts int, p batchPolicy, reason string) queueOutcome {
	if attempts < p.tries {
		return released(messageID, attempts, int(p.backoff/time.Second), reason)
	}
	return failed(messageID, attempts, reason)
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

// jsonString is a JSON string's value, or the JSON as written for any other
// value ("" when absent or null).
func jsonString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	return string(raw)
}
