package bridgelaravel

import (
	"context"
	"sync"
	"time"
)

// maxReleaseDelay is SQS's longest visibility timeout.
const maxReleaseDelay = 12 * time.Hour

// delivery is one delivered message as the framework's worker holds it (a
// queue.Reserved). The platform settles the message from the queue route's
// answer, so the worker's decisions are only recorded here: Delete and
// Release say the worker still owns the job, which lets it record a failure
// and run the job's Failed hooks. Renew does nothing: the platform keeps
// the message hidden for the whole batch.
//
// It is not a queue.Failer: with one the worker would skip the
// application's failed_jobs table.
type delivery struct {
	queue    string
	payload  []byte
	attempts int

	mu       sync.Mutex
	released bool
	delay    time.Duration
}

func (d *delivery) Queue() string   { return d.queue }
func (d *delivery) Payload() []byte { return d.payload }
func (d *delivery) Attempts() int   { return d.attempts }

func (d *delivery) Renew(context.Context) (bool, error) { return true, nil }

// Delete holds nothing to record: a job the worker didn't release was
// deleted, or failed for good, which the worker's result says.
func (d *delivery) Delete(context.Context) (bool, error) { return true, nil }

func (d *delivery) Release(_ context.Context, delay time.Duration) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.released, d.delay = true, delay
	return true, nil
}

// releaseSeconds is the release delay in whole seconds, rounded up so a job
// never runs early, and at most SQS's longest.
func (d *delivery) releaseSeconds() int {
	delay := min(max(d.delay, 0), maxReleaseDelay)
	return int((delay + time.Second - 1) / time.Second)
}
