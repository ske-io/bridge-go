package bridge

import (
	"log/slog"
	"net/http"
)

// Option configures [Handler], [Maintenance] and [RunSchedule].
type Option func(*options)

type options struct {
	jobs     *Jobs
	logger   *slog.Logger
	pageFile string
	pageFunc func(*http.Request) ([]byte, error)
}

func newOptions(opts []Option) *options {
	o := &options{}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	return o
}

// WithJobs gives the bridge the application's jobs: [Handler] runs the
// delivered ones, and [RunSchedule] waits, off the platform, for the jobs
// its entries dispatched.
func WithJobs(jobs *Jobs) Option {
	return func(o *options) { o.jobs = jobs }
}

// WithLogger sets the logger the bridge writes its own records to; by
// default slog's default logger, on the "bridge" channel.
func WithLogger(logger *slog.Logger) Option {
	return func(o *options) { o.logger = logger }
}

// log is the bridge's logger.
func (o *options) log() *slog.Logger {
	if o.logger != nil {
		return o.logger
	}
	return slog.Default().With(ChannelKey, "bridge")
}
