package bridge

import (
	"log/slog"
	"net/http"
	"os"
)

// Each constructor takes its own option type, so an option that does not
// apply to it does not compile. Options that apply to several constructors
// (WithLogger, WithJobs, the maintenance page) satisfy each of their
// interfaces.

// HandlerOption configures [Handler].
type HandlerOption interface{ applyHandler(*handlerConfig) }

// MaintenanceOption configures [Maintenance].
type MaintenanceOption interface{ applyMaintenance(*maintenanceConfig) }

// RunScheduleOption configures [RunSchedule].
type RunScheduleOption interface{ applySchedule(*scheduleConfig) }

// NewJobsOption configures [NewJobs].
type NewJobsOption interface{ applyJobs(*Jobs) }

// WrapOption configures [Wrap], which takes the options of [Handler] and
// [Maintenance].
type WrapOption interface{ applyWrap(*wrapConfig) }

type handlerConfig struct {
	jobs   *Jobs
	logger *slog.Logger
	// exit ends the process; it never returns outside tests.
	exit func()
}

type maintenanceConfig struct {
	logger   *slog.Logger
	pageFile string
	pageFunc func(*http.Request) ([]byte, error)
}

type scheduleConfig struct {
	jobs   *Jobs
	logger *slog.Logger
}

type wrapConfig struct {
	handler     handlerConfig
	maintenance maintenanceConfig
}

// LoggerOption is [WithLogger]'s option, taken by every constructor.
type LoggerOption interface {
	HandlerOption
	MaintenanceOption
	RunScheduleOption
	NewJobsOption
	WrapOption
}

// WithLogger sets the logger the bridge writes its own records to, on the
// "bridge" channel. By default that is [LogHandler] on the platform, so the
// records are JSON whether or not the app set slog's default logger, and
// slog's default logger off it.
func WithLogger(logger *slog.Logger) LoggerOption {
	return loggerOption{logger}
}

type loggerOption struct{ logger *slog.Logger }

func (o loggerOption) applyHandler(c *handlerConfig)         { c.logger = o.logger }
func (o loggerOption) applyMaintenance(c *maintenanceConfig) { c.logger = o.logger }
func (o loggerOption) applySchedule(c *scheduleConfig)       { c.logger = o.logger }
func (o loggerOption) applyJobs(j *Jobs)                     { j.logger = o.logger }
func (o loggerOption) applyWrap(c *wrapConfig) {
	c.handler.logger = o.logger
	c.maintenance.logger = o.logger
}

// JobsOption is [WithJobs]'s option.
type JobsOption interface {
	HandlerOption
	RunScheduleOption
	WrapOption
}

// WithJobs gives the bridge the application's jobs: [Handler] runs the
// delivered ones, and [RunSchedule] waits, off the platform, for the jobs
// its entries dispatched.
func WithJobs(jobs *Jobs) JobsOption {
	return jobsOption{jobs}
}

type jobsOption struct{ jobs *Jobs }

func (o jobsOption) applyHandler(c *handlerConfig)   { c.jobs = o.jobs }
func (o jobsOption) applySchedule(c *scheduleConfig) { c.jobs = o.jobs }
func (o jobsOption) applyWrap(c *wrapConfig)         { c.handler.jobs = o.jobs }

// PageOption is the option of [WithMaintenancePage] and
// [WithMaintenancePageFunc].
type PageOption interface {
	MaintenanceOption
	WrapOption
}

type pageOption struct {
	file   string
	render func(*http.Request) ([]byte, error)
}

func (o pageOption) applyMaintenance(c *maintenanceConfig) {
	c.pageFile, c.pageFunc = o.file, o.render
}
func (o pageOption) applyWrap(c *wrapConfig) { o.applyMaintenance(&c.maintenance) }

// exitProcess ends the process at once, deferred functions and all: see
// the runner's "Stopping a job".
func exitProcess() { os.Exit(1) }

// bridgeLogger is the logger for the bridge's own records.
func bridgeLogger(logger *slog.Logger) *slog.Logger {
	if logger == nil {
		if OnPlatform() {
			logger = slog.New(LogHandler(nil))
		} else {
			logger = slog.Default()
		}
	}
	return logger.With(ChannelKey, "bridge")
}

func newHandlerConfig(opts []HandlerOption) *handlerConfig {
	c := &handlerConfig{exit: exitProcess}
	for _, opt := range opts {
		if opt != nil {
			opt.applyHandler(c)
		}
	}
	c.logger = bridgeLogger(c.logger)
	return c
}

func newMaintenanceConfig(opts []MaintenanceOption) *maintenanceConfig {
	c := &maintenanceConfig{}
	for _, opt := range opts {
		if opt != nil {
			opt.applyMaintenance(c)
		}
	}
	c.logger = bridgeLogger(c.logger)
	return c
}

func newScheduleConfig(opts []RunScheduleOption) *scheduleConfig {
	c := &scheduleConfig{}
	for _, opt := range opts {
		if opt != nil {
			opt.applySchedule(c)
		}
	}
	c.logger = bridgeLogger(c.logger)
	return c
}

// OnPlatform reports whether this process runs on the platform rather than
// on a developer's machine: the platform sets SKE_PROJECT_TYPE and
// SKE_ENVIRONMENT on every function. Off the platform the package changes
// nothing: [Handler] answers nothing, the middleware return the app's
// handler unchanged, logs stay plain text, [MailTransport] reports no
// service and Dispatch runs jobs in this process.
func OnPlatform() bool {
	return os.Getenv("SKE_PROJECT_TYPE") != "" || os.Getenv("SKE_ENVIRONMENT") != ""
}
