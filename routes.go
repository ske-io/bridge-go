package bridge

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"os"
)

// The platform's internal routes.
const (
	// Prefix is where Handler is mounted.
	Prefix = "/__ske/"

	healthPath          = "/__ske/health"
	queuePath           = "/__ske/queue"
	internalHeader      = "X-Ske-Internal"
	internalTokenHeader = "X-Ske-Internal-Token"
)

// Handler answers the platform's internal routes. Mount it on [Prefix],
// ahead of the application's own middleware (authentication, CSRF
// protection, host checks), which has nothing to say about a request the
// platform built for itself:
//
//   - GET and HEAD /__ske/health answer 200 {"status":"ok"}: the readiness
//     route the platform probes before it sends traffic. It is the one route
//     outside traffic may reach.
//   - POST /__ske/queue runs the jobs the platform delivers and reports one
//     outcome per message (see [Jobs]). It answers only requests carrying
//     the platform's internal header and the token the platform gives the
//     application in SKE_INTERNAL_TOKEN; anything else gets 404, as does
//     every other path under the prefix.
//
// The platform runs commands and the scheduler as processes, so neither has
// a route. Off the platform the handler still answers health, and answers
// 404 to the queue and everything else under the prefix: nothing strips the
// internal headers from outside requests there.
func Handler(opts ...HandlerOption) http.Handler {
	return newHandlerConfig(opts).handler()
}

func (c *handlerConfig) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == healthPath {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				writeJSON(w, r, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
				return
			}
			writeJSON(w, r, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
		// A missing or wrong marker or token is answered as though the route did not
		// exist, as the platform answers it: a caller learns nothing about
		// it. Off the platform the queue does not exist at all.
		if !OnPlatform() || !isInternal(r) || r.URL.Path != queuePath {
			writeJSON(w, r, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		if r.Method != http.MethodPost {
			writeJSON(w, r, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		if id := r.Header.Get(requestIDHeader); id != "" && RequestIDFrom(r.Context()) == "" {
			r = r.WithContext(withRequestID(r.Context(), id))
		}
		c.serveQueue(w, r)
	})
}

// isInternal reports whether r is one of the platform's own requests: it
// carries the internal header, once, set to "true", and the internal token
// header, once, equal to SKE_INTERNAL_TOKEN. The marker alone is a public
// value; the token is random per container start and known only to the
// platform's entry process and the application, so the queue stays closed
// even where nothing strips the marker from outside requests (the
// application moved to another host with the platform's settings copied).
// The environment is read per request; without a token nothing is
// internal, as a missing token must never match an empty header.
func isInternal(r *http.Request) bool {
	marker, ok := singleHeader(r, internalHeader)
	if !ok || !safeEqual(marker, "true") {
		return false
	}
	expected := os.Getenv("SKE_INTERNAL_TOKEN")
	if expected == "" {
		return false
	}
	given, ok := singleHeader(r, internalTokenHeader)
	return ok && safeEqual(given, expected)
}

// singleHeader is the value of a header sent exactly once.
func singleHeader(r *http.Request, name string) (string, bool) {
	values := r.Header.Values(name)
	if len(values) != 1 {
		return "", false
	}
	return values[0], true
}

// safeEqual compares a secret in constant time.
func safeEqual(given, expected string) bool {
	return subtle.ConstantTimeCompare([]byte(given), []byte(expected)) == 1
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		status, body = http.StatusInternalServerError, []byte(`{"error":"the answer could not be encoded"}`)
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// Wrap is the whole bridge around an application's handler, for an app that
// wants it in one call, or whose router runs global middleware before any
// mounted handler: requests for [Prefix] are answered by [Handler] before
// next (the router and its middleware) sees them, and every other request
// goes through [RequestID], [Forwarded] and [Maintenance] to next. Off the
// platform requests for [Prefix] still reach Handler, which answers health
// there, and every other request goes to next unchanged.
//
//	http.ListenAndServe(":"+os.Getenv("PORT"), bridge.Wrap(router, bridge.WithJobs(jobs)))
func Wrap(next http.Handler, opts ...WrapOption) http.Handler {
	if !OnPlatform() {
		internalRoutes := Handler()
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isInternalPath(r.URL.Path) {
				internalRoutes.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	var c wrapConfig
	c.handler.exit = exitProcess
	for _, opt := range opts {
		if opt != nil {
			opt.applyWrap(&c)
		}
	}
	c.handler.logger = bridgeLogger(c.handler.logger)
	c.maintenance.logger = bridgeLogger(c.maintenance.logger)

	internalRoutes := RequestID()(c.handler.handler())
	app := RequestID()(Forwarded()(c.maintenance.middleware(next)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isInternalPath(r.URL.Path) {
			internalRoutes.ServeHTTP(w, r)
			return
		}
		app.ServeHTTP(w, r)
	})
}
