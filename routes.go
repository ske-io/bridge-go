package bridge

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
)

// The platform's internal routes.
const (
	// Prefix is where Handler is mounted.
	Prefix = "/__ske/"

	healthPath     = "/__ske/health"
	queuePath      = "/__ske/queue"
	internalHeader = "X-Ske-Internal"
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
//     outcome per message (see [Jobs]). It answers only on the platform, and
//     only requests carrying the platform's internal header; anything else
//     gets 404, as does every other path under the prefix.
//
// The platform runs commands and the scheduler as processes, so neither has
// a route.
func Handler(opts ...Option) http.Handler {
	o := newOptions(opts)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case healthPath:
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				writeJSON(w, r, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
				return
			}
			writeJSON(w, r, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
		// A missing or wrong marker is answered as though the route did not
		// exist, as the platform answers it: a caller learns nothing about
		// it. Off the platform nothing strips the marker from outside
		// requests, so the queue is closed there.
		if !OnPlatform() || !isInternal(r) {
			writeJSON(w, r, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		if r.URL.Path == queuePath {
			if r.Method != http.MethodPost {
				writeJSON(w, r, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
				return
			}
			if id := r.Header.Get(requestIDHeader); id != "" && RequestIDFrom(r.Context()) == "" {
				r = r.WithContext(withRequestID(r.Context(), id))
			}
			o.serveQueue(w, r)
			return
		}
		writeJSON(w, r, http.StatusNotFound, map[string]string{"error": "not found"})
	})
}

// isInternal reports whether r carries the header only the platform's own
// requests do. The container's entry process strips it from every request
// that arrives from outside and refuses outside requests for the prefix, so
// this is the second of two locks: it holds if the application is ever
// fronted by something else.
func isInternal(r *http.Request) bool {
	values := r.Header.Values(internalHeader)
	return len(values) == 1 && safeEqual(values[0], "true")
}

// safeEqual compares two strings in constant time.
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
// wants it in one call: on the platform, requests for [Prefix] are answered
// by [Handler] before next (its router and middleware) sees them, and every
// other request goes through [RequestID], [Forwarded] and [Maintenance] to
// next. Off the platform it returns next unchanged.
//
//	http.ListenAndServe(":"+os.Getenv("PORT"), bridge.Wrap(mux, bridge.WithJobs(jobs)))
func Wrap(next http.Handler, opts ...Option) http.Handler {
	if !OnPlatform() {
		return next
	}
	internalRoutes := RequestID()(Handler(opts...))
	app := RequestID()(Forwarded()(Maintenance(opts...)(next)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isInternalPath(r.URL.Path) {
			internalRoutes.ServeHTTP(w, r)
			return
		}
		app.ServeHTTP(w, r)
	})
}
