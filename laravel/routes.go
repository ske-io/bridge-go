package bridgelaravel

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strings"

	"go.laravel.com/web"
	"go.ske.io/bridge"
)

// The platform's internal routes, under bridge.Prefix.
const (
	healthPath          = bridge.Prefix + "health"
	queuePath           = bridge.Prefix + "queue"
	internalHeader      = "X-Ske-Internal"
	internalTokenHeader = "X-Ske-Internal-Token"
)

// internalRoutes answers the platform's internal routes, as the first
// global middleware: ahead of host checks (the platform's own requests
// arrive with the loopback host), CORS, maintenance mode and the routes'
// timeout (a queue request lasts as long as its jobs).
//
//   - GET and HEAD /__ske/health answer 200 {"status":"ok"}, on the
//     platform or off it: the readiness route the platform probes.
//   - POST /__ske/queue runs the jobs the platform delivers, on the platform
//     and only for requests carrying the platform's internal header and the
//     token it gives the application in SKE_INTERNAL_TOKEN.
//   - Anything else under the prefix answers 404, as though it did not
//     exist.
type internalRoutes struct{ p *Package }

func (h internalRoutes) Handle(r *web.Request, next web.Next) *web.Response {
	path := r.URL.Path
	if path != strings.TrimSuffix(bridge.Prefix, "/") && !strings.HasPrefix(path, bridge.Prefix) {
		return next(r)
	}
	if path == healthPath {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return answer(http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
		return answer(http.StatusOK, map[string]string{"status": "ok"})
	}
	if path != queuePath || !bridge.OnPlatform() || !isInternal(r.Request) {
		return answer(http.StatusNotFound, map[string]string{"error": "not found"})
	}
	if r.Method != http.MethodPost {
		return answer(http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
	return h.p.serveQueue(r)
}

// isInternal reports whether r is one of the platform's own requests: it
// carries the internal header, once, set to "true", and the internal token
// header, once, equal to SKE_INTERNAL_TOKEN. The marker alone is a public
// value; the token is random per container start and known only to the
// platform's entry process and the application, so the queue stays closed
// even where nothing strips the marker from outside requests (the
// application moved to another host with the platform's settings copied).
// The environment is read per request; without a token nothing is
// internal, as a missing token must never match an empty header. Compared
// in constant time, as the bridge contract asks.
func isInternal(r *http.Request) bool {
	marker := r.Header.Values(internalHeader)
	if len(marker) != 1 || subtle.ConstantTimeCompare([]byte(marker[0]), []byte("true")) != 1 {
		return false
	}
	expected := os.Getenv("SKE_INTERNAL_TOKEN")
	if expected == "" {
		return false
	}
	given := r.Header.Values(internalTokenHeader)
	return len(given) == 1 && subtle.ConstantTimeCompare([]byte(given[0]), []byte(expected)) == 1
}

// answer is a JSON answer that no cache keeps.
func answer(status int, v any) *web.Response {
	return web.JSON(v).WithStatus(status).WithHeader("Cache-Control", "no-store")
}
