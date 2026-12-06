package bridge

import (
	"context"
	"fmt"
	"time"
)

// Jobs dispatched off the platform run in this process. A long-running app
// logs a failed one and forgets it. RunSchedule opens a session first: the
// jobs dispatched while it is open are waited for before the command exits,
// so none is dropped by the exit, and their failures fail the run.

type localJob struct {
	label  string
	runsAt time.Time
}

type localSession struct {
	pending  map[string]localJob
	failed   []string
	late     []string
	deadline time.Time
	changed  chan struct{}
}

// localResult is how a session's jobs went.
type localResult struct {
	failed, late, unfinished []string
}

func (j *Jobs) runLocally(ctx context.Context, fn JobFunc, job Job, delay time.Duration) {
	label := fmt.Sprintf("%s [%s]", job.Name, job.ID)
	j.mu.Lock()
	session := j.session
	if session != nil {
		session.pending[job.ID] = localJob{label: label, runsAt: time.Now().Add(delay)}
	}
	j.mu.Unlock()

	go func() {
		if delay > 0 {
			time.Sleep(delay)
		}
		err := callRecovered(func() error { return fn(ctx, job) })
		if err != nil {
			j.logger.ErrorContext(ctx, "A job failed", "job", job.Name, "job_id", job.ID, ExceptionKey, err)
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		if session == nil || j.session != session {
			return
		}
		if err != nil {
			session.failed = append(session.failed, label)
		}
		if !session.deadline.IsZero() && time.Now().After(session.deadline) {
			session.late = append(session.late, label)
		}
		delete(session.pending, job.ID)
		select {
		case session.changed <- struct{}{}:
		default:
		}
	}()
}

// startLocal opens a session; it reports false when one is open already.
func (j *Jobs) startLocal() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.session != nil {
		return false
	}
	j.session = &localSession{pending: map[string]localJob{}, changed: make(chan struct{}, 1)}
	return true
}

// settleLocal waits, at most wait, for the open session's jobs, and closes
// it. A job due to start after the wait would end is reported unfinished at
// once, as is one still running when the wait ends.
func (j *Jobs) settleLocal(wait time.Duration) localResult {
	j.mu.Lock()
	session := j.session
	if session == nil {
		j.mu.Unlock()
		return localResult{}
	}
	session.deadline = time.Now().Add(wait)
	j.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		j.mu.Lock()
		waiting := 0
		for _, job := range session.pending {
			if !job.runsAt.After(session.deadline) {
				waiting++
			}
		}
		j.mu.Unlock()
		if waiting == 0 {
			break
		}
		select {
		case <-session.changed:
			continue
		case <-timer.C:
		}
		break
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	r := localResult{failed: session.failed, late: session.late}
	for _, job := range session.pending {
		r.unfinished = append(r.unfinished, job.label)
	}
	j.session = nil
	return r
}
