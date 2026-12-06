package bridgelaravel

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"go.laravel.com/web"
	"go.ske.io/bridge"
)

// The platform's internal routes, under bridge.Prefix.
const (
	healthPath     = bridge.Prefix + "health"
	queuePath      = bridge.Prefix + "queue"
	internalHeader = "X-Ske-Internal"
)

// internalRoutes answers the platform's internal routes, as the first
// global middleware: ahead of host checks (the platform's own requests
// arrive with the loopback host), CORS, maintenance mode and the routes'
// timeout (a queue request lasts as long as its jobs).
//
//   - GET and HEAD /__ske/health answer 200 {"status":"ok"}, on the
//     platform or off it: the readiness route the platform probes.
//   - POST /__ske/queue runs the jobs the platform delivers, on the platform
//     and only for requests carrying the platform's internal header.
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

// isInternal reports whether r carries the header only the platform's own
// requests do, once, set to "true". The entry process strips it from
// outside requests; this is the second lock, should the application ever
// be fronted by something else. Compared in constant time, as the bridge
// contract asks.
func isInternal(r *http.Request) bool {
	values := r.Header.Values(internalHeader)
	return len(values) == 1 && subtle.ConstantTimeCompare([]byte(values[0]), []byte("true")) == 1
}

// answer is a JSON answer that no cache keeps.
func answer(status int, v any) *web.Response {
	return web.JSON(v).WithStatus(status).WithHeader("Cache-Control", "no-store")
}
