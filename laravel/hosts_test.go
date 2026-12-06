package bridgelaravel

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/middleware"
)

// getOn sends GET / with host as the request's Host header.
func (a *testApp) getOn(host string) int {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, req)
	return rec.Code
}

func TestHostsTrustsEveryPlatformHost(t *testing.T) {
	onPlatform(t)
	app := newApp(t, map[string]string{
		"SKE_HOSTS": "shop.example.com,app-prod.example.net,Shop.org,*.shop.net",
	}, laravelOptions())

	for host, want := range map[string]int{
		"shop.example.com":     http.StatusOK,
		"www.shop.example.com": http.StatusOK, // APP_URL's subdomains, as before
		"app-prod.example.net": http.StatusOK,
		"shop.org":             http.StatusOK,
		"eu.shop.net":          http.StatusOK,
		"shop.net":             http.StatusBadRequest, // a wildcard isn't its parent
		"evil.example.org":     http.StatusBadRequest,
	} {
		if got := app.getOn(host); got != want {
			t.Errorf("GET on %s: status %d, want %d", host, got, want)
		}
	}
}

func TestHostsLeftAloneWithoutTheList(t *testing.T) {
	onPlatform(t)
	app := newApp(t, nil, laravelOptions())

	if got := app.getOn("app-prod.example.net"); got != http.StatusBadRequest {
		t.Errorf("status %d, want the framework's own 400", got)
	}
	if got := app.getOn("shop.example.com"); got != http.StatusOK {
		t.Errorf("APP_URL's host: status %d, want 200", got)
	}
}

func TestHostsLeftAloneOffThePlatform(t *testing.T) {
	app := newApp(t, map[string]string{"SKE_HOSTS": "app-prod.example.net"}, laravelOptions())

	if got := app.getOn("app-prod.example.net"); got != http.StatusBadRequest {
		t.Errorf("status %d, want the framework's own 400", got)
	}
}

func TestHostsTheAppsOwnWin(t *testing.T) {
	onPlatform(t)
	options := laravelOptions()
	options.Middleware = func(m *laravel.Middleware, cfg *config.Config) {
		m.Global.Replace(middleware.TrustHosts{Hosts: []string{"mine.example.com"}})
	}
	app := newApp(t, map[string]string{"SKE_HOSTS": "app-prod.example.net"}, options)

	if got := app.getOn("app-prod.example.net"); got != http.StatusBadRequest {
		t.Errorf("platform host: status %d, want 400", got)
	}
	if got := app.getOn("mine.example.com"); got != http.StatusOK {
		t.Errorf("the app's own host: status %d, want 200", got)
	}
}
