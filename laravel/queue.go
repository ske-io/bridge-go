package bridgelaravel

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/queue"
	"go.laravel.com/queue/sqsqueue"
	"go.laravel.com/web"
	"go.ske.io/bridge"
)

// How the queue route runs a batch.
//
// Each record runs once, in order, through the framework's own worker
// (queue.Worker.Process), as queue:work runs a job it reserved: the job's
// Tries, Backoff, Timeout, middleware, chains, batches and Failed hooks all
// apply, and the worker records a job failing for good in failed_jobs. The
// worker's decision becomes the record's outcome: deleted, released after
// its delay, or failed. The platform carries it out; the bridge never
// settles a delivered message itself.
//
// Time: the batch stops at its cutoff, the platform's deadline_ms less a
// margin for answering (5 seconds, or half the time left when that is
// less), or else timeout seconds from the request's arrival less the same
// margin. A record not started by then is released at once, keeping its
// tries. A running job's context ends at the cutoff, or at its own Timeout
// when that is sooner. Its own Timeout makes a failed attempt, as with
// queue:work. The cutoff releases it, without its Failed hooks, when it
// stops with an error wrapping its context's; a job that returns an error
// of its own after the cutoff fails as that error says. A job released
// this way keeps its tries: the platform sends it again as a new message
// carrying the attempts made so far.
//
// A job that ignores its context and is still running a short grace past
// the cutoff ends the process: one CRITICAL line names it, and nothing of
// the batch is answered. The platform sees the invocation fail and delivers
// the batch again. Go can't stop a goroutine from outside, and answering
// would let the platform acknowledge a message whose job can still act.
const (
	answerMargin = 5 * time.Second
	// stopGrace is how long past the cutoff a job is waited for, at most.
	// Twice the root package's: here it also covers the worker settling
	// the job, such as writing failed_jobs and running Failed hooks.
	stopGrace = 2 * time.Second
	// maxSQSDelay is the longest SQS delays a message.
	maxSQSDelay = 15 * time.Minute
)

func (p *Package) serveQueue(r *web.Request) *web.Response {
	received := time.Now()
	// The framework's own body limit is made for forms (2 MiB); a batch of
	// large messages is over it.
	limits := r.Limits()
	limits.Body = maxBatchBytes + 1
	r.SetLimits(limits)
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBatchBytes+1))
	switch {
	case err != nil:
		return answer(http.StatusBadRequest, map[string]string{"error": "the queue payload could not be read"})
	case len(body) > maxBatchBytes:
		return answer(http.StatusRequestEntityTooLarge, map[string]string{"error": "the queue payload is too large"})
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
		return answer(http.StatusBadRequest, map[string]string{"error": "the queue payload is not a JSON object"})
	}
	var records []json.RawMessage
	_ = json.Unmarshal(payload["records"], &records)
	var options map[string]json.RawMessage
	_ = json.Unmarshal(payload["options"], &options)

	b, err := p.newBatch(r.Context(), options, received)
	if err != nil {
		p.logger().ErrorContext(r.Context(), "The queue route can't run jobs", bridge.ExceptionKey, err)
		return answer(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	outcomes, answered := b.run(r.Context(), records)
	if !answered {
		return answer(http.StatusServiceUnavailable, map[string]string{"error": "the batch was not answered"})
	}
	return answer(http.StatusOK, queueAnswer{Processed: len(outcomes), Outcomes: outcomes})
}

// batch is one queue request's run.
type batch struct {
	p          *Package
	log        *slog.Logger
	worker     *queue.Worker
	connection config.QueueConnection
	// deadLetter says a job failing for good has no failed_jobs record.
	deadLetter bool
	// cutoff is when the batch stops starting jobs and stops running ones;
	// end is when the platform ends the invocation.
	cutoff, end time.Time
}

func (p *Package) newBatch(ctx context.Context, options map[string]json.RawMessage, received time.Time) (*batch, error) {
	cfg := config.From(ctx)
	name := "sqs"
	if c, ok := cfg.Queue.Connections[cfg.Queue.Default]; ok && c.Driver == "sqs" {
		name = cfg.Queue.Default
	}
	jobs := queue.From(ctx)
	worker, err := jobs.Worker(name)
	if err != nil {
		return nil, err
	}
	b := &batch{p: p, log: p.logger(), worker: worker, connection: cfg.Queue.Connections[name], deadLetter: jobs.Failed() == nil}
	if deadline := positiveInt(options["deadline_ms"], 0); deadline > 0 {
		b.end = time.UnixMilli(int64(deadline))
		b.cutoff = b.end.Add(-min(answerMargin, max(b.end.Sub(received), 0)/2))
	} else {
		timeout := time.Duration(positiveInt(options["timeout"], 60)) * time.Second
		b.end = received.Add(timeout)
		b.cutoff = b.end.Add(-min(answerMargin, timeout/2))
	}
	return b, nil
}

// run runs the batch; answered is false when nothing may be answered.
func (b *batch) run(ctx context.Context, records []json.RawMessage) (outcomes []outcome, answered bool) {
	outcomes = make([]outcome, 0, len(records))
	for _, raw := range records {
		// The platform gave up on the request: nothing can be answered,
		// so start nothing more. The batch is delivered again.
		if ctx.Err() != nil {
			return nil, false
		}
		o, ok := b.runOne(ctx, raw)
		if !ok {
			return nil, false
		}
		outcomes = append(outcomes, o)
	}
	return outcomes, true
}

func (b *batch) runOne(ctx context.Context, raw json.RawMessage) (outcome, bool) {
	var record map[string]json.RawMessage
	_ = json.Unmarshal(raw, &record)
	id := jsonString(record["message_id"])
	attempts := positiveInt(record["attempts"], 1)
	log := b.log.With("message_id", id)

	if !time.Now().Before(b.cutoff) {
		return releasedForTime(id, attempts, "not started: the batch's time ran out"), true
	}
	e := readEnvelope(jsonString(record["body"]))
	queueName := b.queueName(jsonString(record["queue"]))
	// As the driver does: a job not yet due goes back before anything
	// reads its payload.
	if wait := e.early(time.Now()); wait > 0 {
		if o, sent := b.sendAgain(ctx, log, id, attempts, queueName, e, wait); sent {
			return o, true
		}
	}
	payload, _, err := e.payload(ctx, b.connection)
	if err != nil {
		log.ErrorContext(ctx, "A delivered job's payload couldn't be read from the cache", bridge.ExceptionKey, err)
		return released(id, attempts, 0), true
	}
	log = withJob(log, payload)

	d := &delivery{queue: queueName, payload: payload, attempts: attempts}
	// The batch's cutoff ends the job's context with a release as its
	// cause: the worker turns a job that stops with its context's error
	// into that cause, so a job cut short by the batch is put back,
	// without its Failed hooks or a failed_jobs record. Its own Timeout
	// still ends it as a failed attempt.
	cut := queue.Release(0)
	jobCtx, cancel := context.WithDeadlineCause(ctx, b.cutoff, cut)
	defer cancel()
	type result struct {
		processed queue.Processed
		err       error
	}
	done := make(chan result, 1)
	go func() {
		processed, err := b.worker.Process(jobCtx, d)
		done <- result{processed, err}
	}()

	var res result
	select {
	case res = <-done:
	case <-jobCtx.Done():
		grace := max(0, min(stopGrace, time.Until(b.end)/2))
		select {
		case res = <-done:
		case <-time.After(grace):
			// Deferred, so the process ends even when the logger fails.
			defer b.p.exit()
			log.Log(ctx, bridge.LevelCritical, "A job is still running past the batch's deadline; ending the process so the platform delivers the batch again",
				"over_ms", grace.Milliseconds())
			return outcome{}, false
		}
	}
	if res.err != nil {
		// Settling never fails here (the platform settles), so this is the
		// worker's own trouble: deliver the message again.
		log.ErrorContext(ctx, "A delivered job couldn't be run", bridge.ExceptionKey, res.err)
		return released(id, attempts, 0), true
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.released && d.delay == 0 && context.Cause(jobCtx) == cut && res.processed.Outcome == queue.Released:
		log.WarnContext(ctx, "A job was stopped at the batch's deadline; it runs again in a later delivery")
		return releasedForTime(id, attempts, "stopped at the batch's deadline"), true
	case d.released:
		o := released(id, attempts, d.releaseSeconds())
		if res.processed.Err != nil {
			reason := res.processed.Err.Error()
			o.Error = &reason
		}
		return o, true
	case res.processed.Outcome == queue.Failed:
		reason := "the job failed"
		if res.processed.Err != nil {
			reason = res.processed.Err.Error()
		}
		return failed(id, attempts, reason, b.deadLetter), true
	default:
		return deleted(id, attempts), true
	}
}

// sendAgain sends a job delayed past SQS's 15 minutes that arrived before
// it is due again, for the rest of its delay, through the framework's own
// driver, and has the platform delete the delivered copy. The new message
// is sent before the old one goes, so the job is never lost. Should that
// fail, the delivered copy is released for the next hop, at most 15
// minutes, and sent again then.
//
// The driver takes a payload, not an envelope, so a payload kept in the
// cache is read and handed over whole: the driver keeps it in the cache
// again, under a new key, and the old key is forgotten. A cached payload
// already gone from the cache can't be sent; handled is false, and the
// worker fails the job as unreadable now rather than when it is due.
func (b *batch) sendAgain(ctx context.Context, log *slog.Logger, id string, attempts int, queueName string, e envelope, wait time.Duration) (o outcome, handled bool) {
	retry := released(id, attempts, int(min(wait, maxSQSDelay)/time.Second))
	payload, found, err := e.payload(ctx, b.connection)
	switch {
	case err != nil:
		log.ErrorContext(ctx, "A delayed job's payload couldn't be read from the cache", bridge.ExceptionKey, err)
		return retry, true
	case !found:
		return outcome{}, false
	}
	driver := sqsqueue.New(b.connection.SQS, sqsqueue.Options{Logger: log, Cache: overflowCache(ctx, b.connection)})
	if err := driver.Push(ctx, queueName, payload, wait); err != nil {
		log.ErrorContext(ctx, "A delayed job that arrived early couldn't be sent again for the rest of its delay", bridge.ExceptionKey, err)
		return retry, true
	}
	if e.Cached {
		if err := overflowCache(ctx, b.connection).Forget(ctx, *e.Payload); err != nil {
			log.WarnContext(ctx, "A delayed job's old payload couldn't be removed from the cache", "key", *e.Payload, bridge.ExceptionKey, err)
		}
	}
	return deleted(id, attempts), true
}

// withJob adds the job's name and id to log under the framework's own
// keys, so lines written outside the job's run, such as a job past its
// deadline, still name it. A payload that doesn't decode adds nothing: the
// worker reports it.
func withJob(log *slog.Logger, payload []byte) *slog.Logger {
	var job struct {
		Job string `json:"job"`
		ID  string `json:"id"`
	}
	if json.Unmarshal(payload, &job) != nil || job.Job == "" {
		return log
	}
	return log.With("job", job.Job, "job_id", job.ID)
}

// queueName is the queue's name as the application dispatches to it: the
// platform's name for it less SQS_SUFFIX, or the connection's queue when
// the platform does not say.
func (b *batch) queueName(platform string) string {
	if platform == "" {
		return b.connection.Queue
	}
	suffix := b.connection.SQS.Suffix
	if base, ok := strings.CutSuffix(platform, ".fifo"); ok {
		return strings.TrimSuffix(base, suffix) + ".fifo"
	}
	return strings.TrimSuffix(platform, suffix)
}
