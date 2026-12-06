package bridge

import (
	"context"
	"net/http"
)

const requestIDHeader = "X-Request-Id"

type requestIDKey struct{}

func withRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestIDFrom is the id of the request ctx belongs to, from the platform's
// X-Request-Id header, or "" outside a request. The [RequestID] middleware
// and the queue route set it; [NewLogHandler] writes it on every record
// logged with that context.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// RequestID is middleware that puts the platform's X-Request-Id on each
// request's context, so records logged with r.Context() carry it (see
// [RequestIDFrom]). Go has no ambient request scope: a record logged
// without the request's context (slog.Info rather than slog.InfoContext)
// carries no id. Off the platform it returns next unchanged.
func RequestID() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !OnPlatform() {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if id := r.Header.Get(requestIDHeader); id != "" {
				r = r.WithContext(withRequestID(r.Context(), id))
			}
			next.ServeHTTP(w, r)
		})
	}
}
