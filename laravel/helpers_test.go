package bridgelaravel

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// onPlatform sets the variables the platform sets on every function, for
// one test (tests that use it can't run in parallel).
func onPlatform(t *testing.T) {
	t.Helper()
	t.Setenv("SKE_ENVIRONMENT", "production")
	t.Setenv("SKE_INTERNAL_TOKEN", internalToken)
}

// internalToken is the token the platform gives the app for its own
// requests, in tests.
const internalToken = "t0ken-for-the-platforms-own-requests"

// baseEnv is a production application's environment: host checks on,
// everything else in memory.
func baseEnv(vars map[string]string) map[string]string {
	env := map[string]string{
		"APP_ENV":        "production",
		"APP_URL":        "https://shop.example.com",
		"APP_KEY":        crypt.GenerateKey(crypt.AES256CBC),
		"SESSION_DRIVER": "memory",
		"FEATURE_STORE":  "memory",
		"CACHE_STORE":    "memory",
		"LOG_CHANNEL":    "stderr",
	}
	for k, v := range vars {
		env[k] = v
	}
	return env
}

// testApp is an application with the package installed.
type testApp struct {
	*laravel.App
	pkg    *Package
	logs   *syncBuffer
	exited *atomic.Bool
}

// newApp builds an application with the package and options, from vars on
// top of baseEnv. The package's platform log lines go to the returned
// buffer, and its process exit only records that it was asked for.
func newApp(t *testing.T, vars map[string]string, options laravel.Options) *testApp {
	t.Helper()
	return newAppWith(t, vars, options)
}

// newAppWith is newApp with the package made from opts.
func newAppWith(t *testing.T, vars map[string]string, options laravel.Options, opts ...Option) *testApp {
	t.Helper()
	pkg := New(opts...)
	logs := &syncBuffer{}
	pkg.stderr = logs
	exited := &atomic.Bool{}
	pkg.exit = func() { exited.Store(true) }
	options.Env = config.NewEnv(baseEnv(vars))
	options.Packages = append([]laravel.Package{pkg}, options.Packages...)
	app, err := laravel.New(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	return &testApp{App: app, pkg: pkg, logs: logs, exited: exited}
}

// do sends a request the way the platform's entry process forwards it: to
// the loopback address the app listens on.
func (a *testApp) do(method, path string, body string, header http.Header) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Host = "127.0.0.1:8000"
	req.RemoteAddr = "127.0.0.1:41000"
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, req)
	return rec
}

// internal is the headers the platform's own requests carry.
func internal() http.Header {
	return http.Header{"X-Ske-Internal": {"true"}, "X-Ske-Internal-Token": {internalToken}, "Content-Type": {"application/json"}}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// laravelOptions is an application with one page of its own.
func laravelOptions() laravel.Options {
	return laravel.Options{Routes: laravel.Routes{
		Web: func(route *routing.Router, cfg *config.Config) {
			route.Get("/", func(r *web.Request) *web.Response { return web.HTML("home") })
		},
	}}
}
