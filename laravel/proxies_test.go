package bridgelaravel

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

func TestEntryProxyTrust(t *testing.T) {
	for _, tc := range []struct {
		name         string
		platform     bool
		remote, want string
	}{
		{"IPv4 loopback", true, "127.0.0.1:41000", "203.0.113.7"},
		{"IPv6 loopback", true, "[::1]:41000", "203.0.113.7"},
		{"other peer", true, "192.0.2.10:41000", "192.0.2.10"},
		{"off platform", false, "127.0.0.1:41000", "127.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.platform {
				onPlatform(t)
			}
			options := laravelOptions()
			options.Routes.Web = func(route *routing.Router, _ *config.Config) {
				route.Get("/", func(r *web.Request) *web.Response { return web.Text(r.IP()) })
			}
			app := newApp(t, nil, options)
			req := httptest.NewRequest(http.MethodGet, "http://shop.example.com/", nil)
			req.RemoteAddr = tc.remote
			req.Header.Set("X-Forwarded-For", "203.0.113.7")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Body.String() != tc.want {
				t.Fatalf("status %d, client %q, want 200 and %q", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}
