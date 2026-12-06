package bridge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// Jobs is the application's background jobs: a handler for each name, and
// Dispatch to run one later. Make one with [NewJobs], define every job
// before serving, and give it to [Handler] and [RunSchedule] with
// [WithJobs]. Its methods are safe for concurrent use.
//
// On the platform Dispatch sends the job to the environment's SQS queue and
// the platform delivers it back to the application's queue route, which
// runs the handler; no worker process runs. Off the platform Dispatch runs
// the handler in this process, in a goroutine, after the delay; with
// SKE_QUEUE_SYNC=1 it runs it before Dispatch returns, for tests.
type Jobs struct {
	sender Sender
	logger *slog.Logger

	mu       sync.Mutex
	handlers map[string]JobFunc
	session  *localSession
}

// JobFunc runs one job. It should return once ctx is done: on the platform
// ctx ends when the job runs out of time.
type JobFunc func(ctx context.Context, job Job) error

// Sender sends one job message to a queue, to be delivered after delay (a
// whole number of seconds): SQS on the platform. Tests can pass their own
// with [WithSender].
type Sender interface {
	SendMessage(ctx context.Context, queueURL, body string, delay time.Duration) error
}

// WithSender replaces the SQS sender Dispatch uses on the platform.
func WithSender(s Sender) NewJobsOption {
	return senderOption{s}
}

type senderOption struct{ sender Sender }

func (o senderOption) applyJobs(j *Jobs) { j.sender = o.sender }

// NewJobs returns an empty set of jobs. [WithLogger] sets where a job run
// off the platform reports its failure.
func NewJobs(opts ...NewJobsOption) *Jobs {
	j := &Jobs{handlers: map[string]JobFunc{}}
	for _, opt := range opts {
		if opt != nil {
			opt.applyJobs(j)
		}
	}
	if j.sender == nil {
		j.sender = &sqsSender{}
	}
	j.logger = bridgeLogger(j.logger)
	return j
}

// Define adds the job name. It is an error to define a name twice: a
// delivered message names its job, and must find exactly one handler.
func (j *Jobs) Define(name string, fn JobFunc) error {
	if name == "" {
		return errors.New("bridge: a job needs a name")
	}
	if fn == nil {
		return fmt.Errorf("bridge: job %q needs a handler", name)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.handlers[name]; ok {
		return fmt.Errorf("bridge: a job named %q is already defined", name)
	}
	j.handlers[name] = fn
	return nil
}

// handler is the job name's handler, if it is defined.
func (j *Jobs) handler(name string) (JobFunc, bool) {
	if j == nil {
		return nil, false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	fn, ok := j.handlers[name]
	return fn, ok
}

// maxDelay is SQS's longest delivery delay.
const maxDelay = 900 * time.Second

// DispatchOption configures one Dispatch.
type DispatchOption func(*dispatch)

type dispatch struct {
	delay time.Duration
	queue string
}

// Delay runs the job after d, a whole number of seconds up to 15 minutes.
func Delay(d time.Duration) DispatchOption {
	return func(o *dispatch) { o.delay = d }
}

// OnQueue sends the job to the environment's queue named name, in place of
// the default one.
func OnQueue(name string) DispatchOption {
	return func(o *dispatch) { o.queue = name }
}

// Dispatch runs the job name with payload later, and returns the job's id
// once it is queued. payload travels as JSON, so the handler gets a JSON
// copy of it in every case, on the platform and off it alike. It fails when
// the job is not defined, the payload is not JSON, the delay is out of range
// or the queue refuses the message.
//
// On the platform the queue is OnQueue's name, else SQS_QUEUE, else
// "default", and must be one SQS_QUEUES lists; its URL is
// SQS_PREFIX/<name>SQS_SUFFIX. The region is AWS_REGION, else
// AWS_DEFAULT_REGION, and credentials come from the AWS SDK's default
// chain: on the platform, the function's role.
func (j *Jobs) Dispatch(ctx context.Context, name string, payload any, opts ...DispatchOption) (string, error) {
	fn, ok := j.handler(name)
	if !ok {
		return "", fmt.Errorf("bridge: no job named %q is defined", name)
	}
	var d dispatch
	for _, opt := range opts {
		if opt != nil {
			opt(&d)
		}
	}
	if d.delay < 0 || d.delay > maxDelay || d.delay%time.Second != 0 {
		return "", fmt.Errorf("bridge: a job's delay is a whole number of seconds from 0 to 900, not %s", d.delay)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("bridge: the payload of job %q is not JSON: %w", name, err)
	}
	id := newUUID()

	if OnPlatform() {
		queue, err := queueName(d.queue)
		if err != nil {
			return "", err
		}
		url, err := queueURL(queue)
		if err != nil {
			return "", err
		}
		body, err := json.Marshal(message{Job: name, Payload: data, ID: id})
		if err != nil {
			return "", err
		}
		if err := j.sender.SendMessage(ctx, url, string(body), d.delay); err != nil {
			return "", fmt.Errorf("bridge: job %q could not be queued: %w", name, err)
		}
		return id, nil
	}

	job := Job{ID: id, Name: name, Attempts: 1, Payload: data}
	if os.Getenv("SKE_QUEUE_SYNC") == "1" {
		return id, callRecovered(func() error { return fn(ctx, job) })
	}
	j.runLocally(context.WithoutCancel(ctx), fn, job, d.delay)
	return id, nil
}

// queueName is the queue a job goes to: the default one when none is given.
func queueName(requested string) (string, error) {
	name := requested
	if name == "" {
		name = os.Getenv("SQS_QUEUE")
	}
	if name == "" {
		name = "default"
	}
	var known []string
	for _, q := range strings.Split(os.Getenv("SQS_QUEUES"), ",") {
		if q = strings.TrimSpace(q); q != "" {
			known = append(known, q)
		}
	}
	if len(known) == 0 {
		return name, nil
	}
	for _, q := range known {
		if q == name {
			return name, nil
		}
	}
	return "", fmt.Errorf("bridge: the environment has no queue named %q; its queues are %s", name, strings.Join(known, ", "))
}

func queueURL(name string) (string, error) {
	prefix := strings.TrimRight(os.Getenv("SQS_PREFIX"), "/")
	if prefix == "" {
		return "", errors.New("bridge: SQS_PREFIX is not set, so there is no queue to send the job to")
	}
	return prefix + "/" + name + os.Getenv("SQS_SUFFIX"), nil
}

// newUUID is a random (version 4) UUID.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
