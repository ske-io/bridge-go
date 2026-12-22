package bridgelaravel

import (
	"net/http"
	"slices"
	"testing"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"
	weblib "go.laravel.com/web"
)

// maintenanceApp is an application on the platform in maintenance mode,
// whose host is the one requests arrive with here.
func maintenanceApp(t *testing.T, secret, token string) *testApp {
	t.Helper()
	onPlatform(t)
	t.Setenv("MAINTENANCE_MODE", "true")
	t.Setenv("MAINTENANCE_MODE_SECRET", secret)
	t.Setenv("SKE_MAINTENANCE_BYPASS_TOKEN", token)
	return newApp(t, map[string]string{"APP_URL": "http://127.0.0.1:8000"}, laravelOptions())
}

func TestMaintenanceAnswersVisitorsWithTheErrorPage(t *testing.T) {
	app := maintenanceApp(t, "", "")
	if res := app.do(http.MethodGet, "/", "", nil); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("visitor: %d, want 503", res.Code)
	}
	if res := app.do(http.MethodGet, "/__ske/health", "", nil); res.Code != http.StatusOK {
		t.Fatalf("health: %d, want 200", res.Code)
	}
	if res := app.do(http.MethodGet, "/", "", http.Header{"X-Ske-Internal": {"true"}, "X-Ske-Internal-Token": {internalToken}}); res.Code != http.StatusOK {
		t.Fatalf("the platform's own request: %d, want 200", res.Code)
	}
	if res := app.do(http.MethodGet, "/", "", http.Header{"X-Ske-Internal": {"true"}}); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("the marker without the token: %d, want 503", res.Code)
	}
	if res := app.do(http.MethodGet, "/", "", http.Header{"X-Ske-Internal": {"true"}, "X-Ske-Internal-Token": {"wrong"}}); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("the marker with a wrong token: %d, want 503", res.Code)
	}
}

func TestMaintenanceIsOffWithoutThePlatformsSetting(t *testing.T) {
	onPlatform(t)
	t.Setenv("MAINTENANCE_MODE", "false")
	app := newApp(t, map[string]string{"APP_URL": "http://127.0.0.1:8000"}, laravelOptions())
	if res := app.do(http.MethodGet, "/", "", nil); res.Code != http.StatusOK {
		t.Fatalf("visitor: %d, want 200", res.Code)
	}
}

func TestMaintenanceSecretLetsItsVisitorIn(t *testing.T) {
	app := maintenanceApp(t, "let-me-in", "")
	// Behind the platform's HTTPS, as its entry process forwards it.
	res := app.do(http.MethodGet, "/let-me-in", "", http.Header{"X-Forwarded-Proto": {"https"}, "X-Forwarded-For": {"203.0.113.7"}})
	if res.Code != http.StatusFound || res.Header().Get("Location") != "/" {
		t.Fatalf("secret path: %d to %q", res.Code, res.Header().Get("Location"))
	}
	var cookie *http.Cookie
	for _, c := range res.Result().Cookies() {
		if c.Name == "laravel_maintenance" {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || !cookie.Secure {
		t.Fatalf("no bypass cookie: %v", res.Result().Cookies())
	}
	if res := app.do(http.MethodGet, "/", "", http.Header{"Cookie": {cookie.String()}}); res.Code != http.StatusOK {
		t.Fatalf("with the cookie: %d, want 200", res.Code)
	}
	forged := &http.Cookie{Name: "laravel_maintenance", Value: "eyJleHBpcmVzX2F0Ijo5OTk5OTk5OTk5LCJtYWMiOiIwMCJ9"}
	if res := app.do(http.MethodGet, "/", "", http.Header{"Cookie": {forged.String()}}); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("with a forged cookie: %d, want 503", res.Code)
	}
}

func TestMaintenanceLetsThroughThePlatformsAccessList(t *testing.T) {
	app := maintenanceApp(t, "", "token-123")
	if res := app.do(http.MethodGet, "/", "", http.Header{"Ske-Maintenance-Bypass": {"token-123"}}); res.Code != http.StatusOK {
		t.Fatalf("with the platform's token: %d, want 200", res.Code)
	}
	if res := app.do(http.MethodGet, "/", "", http.Header{"Ske-Maintenance-Bypass": {"wrong"}}); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("with a wrong token: %d, want 503", res.Code)
	}
}

func TestMaintenanceKeepsTheApplicationsExceptPathsOpen(t *testing.T) {
	onPlatform(t)
	t.Setenv("MAINTENANCE_MODE", "true")
	options := laravelOptions()
	web := options.Routes.Web
	options.Routes.Web = func(route *routing.Router, cfg *config.Config) {
		web(route, cfg)
		route.Get("/webhooks/stripe", func(r *weblib.Request) *weblib.Response { return weblib.HTML("hook") })
	}
	app := newAppWith(t, map[string]string{"APP_URL": "http://127.0.0.1:8000"}, options, WithMaintenanceExcept("webhooks/*"))
	if res := app.do(http.MethodGet, "/webhooks/stripe", "", nil); res.Code != http.StatusOK {
		t.Fatalf("except path: %d, want 200", res.Code)
	}
	if res := app.do(http.MethodGet, "/", "", nil); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("other path: %d, want 503", res.Code)
	}
}

func TestMaintenanceIgnoresTheBypassHeaderWithoutAToken(t *testing.T) {
	app := maintenanceApp(t, "", "")
	if res := app.do(http.MethodGet, "/", "", http.Header{"Ske-Maintenance-Bypass": {""}}); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("empty header, no token: %d, want 503", res.Code)
	}
}

func TestMaintenanceRunsAfterHostChecksAndCORS(t *testing.T) {
	names := func(global weblib.Stack) []string {
		m := &laravel.Middleware{Global: global}
		addMaintenance(m, nil)
		return m.Global.Names()
	}
	mw := weblib.Stack{platformMaintenance{}}.Names()[0]

	got := names(weblib.Stack{middleware.TrustHosts{}, middleware.HandleCORS{}, middleware.SpoofMethods{}, middleware.TrimStrings{}})
	if at := slices.Index(got, mw); at != 2 || len(got) != 5 {
		t.Fatalf("the default stack: %v, want maintenance third", got)
	}
	got = names(weblib.Stack{middleware.TrustHosts{}, middleware.HandleCORS{}})
	if at := slices.Index(got, mw); at != 2 {
		t.Fatalf("without SpoofMethods: %v, want maintenance last", got)
	}
}
