package bridgelaravel

import (
	"errors"
	"io"
	"os"
	"reflect"

	"go.laravel.com"
	"go.ske.io/bridge"
)

// Package fits a Laravel Go application to the platform. Add the value
// [New] returns to the application's packages:
//
//	laravel.Options{
//		Packages: []laravel.Package{bridgelaravel.New()},
//	}
//
// Register makes the same registrations each time it runs, and keeps no
// state of its own between runs.
type Package struct {
	// stderr is where the platform's log lines go (os.Stderr; a buffer in
	// tests).
	stderr io.Writer
	// exit ends the process when a job runs past its time and ignores its
	// context (exits with status 1; recorded in tests).
	exit func()
	// maintenanceExcept are the paths that keep answering during the
	// platform's maintenance mode.
	maintenanceExcept []string
}

// Option configures the package.
type Option func(*Package)

// WithMaintenanceExcept keeps paths answering while the platform has the
// environment in maintenance mode, such as webhooks/*: patterns as
// [web.Request.Is] takes them, where "*" matches any characters.
func WithMaintenanceExcept(patterns ...string) Option {
	return func(p *Package) { p.maintenanceExcept = append(p.maintenanceExcept, patterns...) }
}

// New returns the package.
func New(opts ...Option) *Package {
	p := &Package{stderr: os.Stderr, exit: func() { os.Exit(1) }}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

// Register registers the platform's internal routes, and on the platform
// fits the application's queue, mail, logs, maintenance mode and proxy
// trust to the platform:
//
//   - Queue: the default connection becomes sqs when SQS_PREFIX is set,
//     unless the platform's environment sets QUEUE_CONNECTION, so jobs
//     dispatched with the framework's own API go to the environment's
//     queues, and the platform delivers them to /__ske/queue, where the
//     framework's worker runs them.
//   - Cache: when the platform gives the environment its own cache key
//     prefix (SKE_CACHE_PREFIX, set on previews and clones), it replaces
//     the cache prefix, even one set with CACHE_PREFIX, since a value copied
//     from the source environment would share its keys.
//   - Mail: an smtp mailer sends through the environment's mail service,
//     which the platform selects with MAIL_MAILER=smtp.
//   - Logs: the application's log records are written to stderr as the
//     platform's JSON lines, with the request id (SKE_LOG_FORMAT=plain
//     keeps the framework's own channels).
//   - Maintenance: while the platform has the environment in maintenance
//     mode, visitors get the application's 503 error page.
//   - Proxies: the platform's entry process, the one proxy hop in front of
//     the application, is trusted for X-Forwarded-* headers.
//   - Hosts: the host checks trust every host the environment answers on
//     (SKE_HOSTS: its own host and custom domains), not only APP_URL's,
//     unless the application or an earlier package set its own hosts.
//
// Off the platform it registers the internal routes only: health answers,
// and the rest of /__ske/ answers 404.
func (p *Package) Register(app *laravel.Registrar) error {
	platform := bridge.OnPlatform()
	hosts, appURL := app.Env().String(hostsVariable, ""), app.Config().App.URL
	app.Middleware(func(m *laravel.Middleware) {
		// First of all: the platform's requests to the internal routes
		// come from a loopback host that host checks refuse, and must not
		// meet CORS, maintenance mode or a route's timeout.
		m.Global.Prepend(internalRoutes{p: p})
		if platform {
			trustPlatformHosts(m, hosts, appURL)
			if bridge.MaintenanceActive() {
				addMaintenance(m, p.maintenanceExcept)
			}
		}
	})
	if !platform {
		return nil
	}
	if err := trustEntryProxy(app); err != nil {
		return err
	}
	useSQS(app)
	useCachePrefix(app)
	if smtp, ok := bridge.MailTransport(); ok {
		app.Mailer("smtp", mailTransport{smtp: smtp})
	}
	p.registerLogs(app)
	return nil
}

// useSQS makes sqs the default queue connection when the environment has
// queues (SQS_PREFIX). A QUEUE_CONNECTION in the process environment (a
// variable or secret set on the platform) still wins; one in a .env file
// does not, since a local setting such as database would leave the
// environment's queues unused.
func useSQS(app *laravel.Registrar) {
	if app.Env().String("SQS_PREFIX", "") == "" || os.Getenv("QUEUE_CONNECTION") != "" {
		return
	}
	if _, ok := app.Config().Queue.Connections["sqs"]; ok {
		app.Config().Queue.Default = "sqs"
	}
}

// useCachePrefix makes the platform's cache key prefix the application's
// when it sets one. It reads SKE_CACHE_PREFIX from the process environment
// (a .env file can't set it), and a CACHE_PREFIX copied from the source
// environment does not win over it.
func useCachePrefix(app *laravel.Registrar) {
	if prefix := os.Getenv("SKE_CACHE_PREFIX"); prefix != "" {
		app.Config().Cache.Prefix = prefix
	}
}

// Laravel Go renamed Middleware.Proxies to TrustedProxies in v0.6.
// Resolve the field at registration, before the middleware callbacks run.
func trustEntryProxy(app *laravel.Registrar) error {
	typ := reflect.TypeFor[laravel.Middleware]()
	field, ok := typ.FieldByName("TrustedProxies")
	if !ok {
		field, ok = typ.FieldByName("Proxies")
	}
	if !ok || len(field.Index) != 1 || field.Type != reflect.TypeFor[[]string]() {
		return errors.New("ske: unsupported Laravel middleware proxy configuration")
	}
	app.Middleware(func(m *laravel.Middleware) {
		proxies := reflect.ValueOf(m).Elem().FieldByIndex(field.Index)
		proxies.Set(reflect.AppendSlice(proxies, reflect.ValueOf([]string{"127.0.0.1", "::1"})))
	})
	return nil
}
