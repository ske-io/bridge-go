package bridge

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func inMaintenance(t *testing.T, extra ...string) {
	t.Helper()
	onPlatform(t)
	t.Setenv("MAINTENANCE_MODE", "true")
	t.Setenv("MAINTENANCE_MODE_SECRET", "")
	t.Setenv("SKE_MAINTENANCE_BYPASS_TOKEN", "")
	for i := 0; i+1 < len(extra); i += 2 {
		t.Setenv(extra[i], extra[i+1])
	}
}

func plainApp() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("app")) })
}

func TestMaintenanceAnswersAMinimalUncachedPage(t *testing.T) {
	inMaintenance(t)
	t.Chdir(t.TempDir())
	h := Maintenance()(plainApp())

	res, body := do(t, h, "GET", "/shop", "", nil)
	if res.StatusCode != 503 || res.Header.Get("Cache-Control") != "no-store" || !strings.Contains(body, "down for maintenance") {
		t.Fatalf("%d %v %q", res.StatusCode, res.Header, body)
	}
	if ct := res.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("content type %q", ct)
	}
	res, body = do(t, h, "HEAD", "/", "", nil)
	if res.StatusCode != 503 || body != "" {
		t.Fatalf("HEAD %d %q", res.StatusCode, body)
	}
}

func TestMaintenanceIsOnlyOnWhenThePlatformSaysSo(t *testing.T) {
	for _, c := range []struct {
		platform bool
		mode     string
		status   int
	}{{false, "true", 200}, {true, "false", 200}, {true, "", 200}, {true, "true", 503}} {
		if c.platform {
			onPlatform(t)
		} else {
			offPlatform(t)
		}
		t.Setenv("MAINTENANCE_MODE", c.mode)
		if res, _ := do(t, Maintenance()(plainApp()), "GET", "/", "", nil); res.StatusCode != c.status {
			t.Errorf("platform=%v mode=%q: %d", c.platform, c.mode, res.StatusCode)
		}
	}
}

func TestThePlatformsOwnRequestsPassMaintenance(t *testing.T) {
	inMaintenance(t, "SKE_MAINTENANCE_BYPASS_TOKEN", "tok3n")
	h := Maintenance()(plainApp())
	for _, c := range []struct {
		name    string
		path    string
		headers map[string]string
		status  int
	}{
		{"readiness", "/__ske/health", nil, 200},
		{"any internal path reaches the internal routes", "/__ske/queue", nil, 200},
		{"a warmup on an app path with the marker", "/warm", internal, 200},
		{"another spelling of the prefix is a visitor's", "/__SKE/health", nil, 503},
		{"a wrong marker", "/warm", map[string]string{"X-Ske-Internal": "false"}, 503},
		{"the marker without the token", "/warm", map[string]string{"X-Ske-Internal": "true"}, 503},
		{"the marker with a wrong token", "/warm", map[string]string{"X-Ske-Internal": "true", "X-Ske-Internal-Token": "wrong"}, 503},
		{"the access-list token", "/", map[string]string{"SKE-Maintenance-Bypass": "tok3n"}, 200},
		{"a wrong token", "/", map[string]string{"SKE-Maintenance-Bypass": "tok3n-not"}, 503},
	} {
		t.Run(c.name, func(t *testing.T) {
			if res, _ := do(t, h, "GET", c.path, "", c.headers); res.StatusCode != c.status {
				t.Fatalf("%d", res.StatusCode)
			}
		})
	}
}

func TestTheAccessListHeaderLetsNobodyInWithoutAToken(t *testing.T) {
	inMaintenance(t)
	for _, v := range []string{"", "anything"} {
		if res, _ := do(t, Maintenance()(plainApp()), "GET", "/", "", map[string]string{"SKE-Maintenance-Bypass": v}); res.StatusCode != 503 {
			t.Fatalf("%q: %d", v, res.StatusCode)
		}
	}
}

func TestTheSecretPathSetsASignedCookieThatLetsTheBrowserIn(t *testing.T) {
	inMaintenance(t, "MAINTENANCE_MODE_SECRET", "s3cret")
	h := Maintenance()(plainApp())

	res, _ := do(t, h, "GET", "/s3cret/", "", nil)
	if res.StatusCode != 302 || res.Header.Get("Location") != "/" {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	setCookie := res.Header.Get("Set-Cookie")
	for _, part := range []string{"ske_maintenance=", "Path=/", "Max-Age=43200", "HttpOnly", "SameSite=Lax"} {
		if !strings.Contains(setCookie, part) {
			t.Fatalf("cookie %q lacks %q", setCookie, part)
		}
	}
	if strings.Contains(setCookie, "Secure") {
		t.Fatalf("plain HTTP got a Secure cookie: %q", setCookie)
	}
	cookie := strings.SplitN(setCookie, ";", 2)[0]
	if res, body := do(t, h, "GET", "/", "", map[string]string{"Cookie": "other=1; " + cookie}); res.StatusCode != 200 || body != "app" {
		t.Fatalf("with the cookie: %d", res.StatusCode)
	}

	res, _ = do(t, h, "GET", "/s3cret", "", map[string]string{"X-Forwarded-Proto": "https"})
	if !strings.Contains(res.Header.Get("Set-Cookie"), "Secure") {
		t.Fatalf("HTTPS got no Secure cookie: %q", res.Header.Get("Set-Cookie"))
	}

	// A new secret ends every cookie handed out.
	t.Setenv("MAINTENANCE_MODE_SECRET", "rotated")
	if res, _ := do(t, Maintenance()(plainApp()), "GET", "/", "", map[string]string{"Cookie": cookie}); res.StatusCode != 503 {
		t.Fatalf("old cookie after rotation: %d", res.StatusCode)
	}
}

func cookieFor(secret string, expires int64, mac string) string {
	if mac == "" {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(strconv.FormatInt(expires, 10)))
		mac = hex.EncodeToString(m.Sum(nil))
	}
	return "ske_maintenance=" + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"expires_at":%d,"mac":%q}`, expires, mac)))
}

func TestAForgedOrExpiredCookieIsRefused(t *testing.T) {
	inMaintenance(t, "MAINTENANCE_MODE_SECRET", "s3cret")
	h := Maintenance()(plainApp())
	future := time.Now().Add(10 * time.Minute).Unix()
	for name, c := range map[string]struct {
		cookie string
		status int
	}{
		"valid":         {cookieFor("s3cret", future, ""), 200},
		"forged mac":    {cookieFor("s3cret", future, "x"), 503},
		"other secret":  {cookieFor("other", future, ""), 503},
		"expired":       {cookieFor("s3cret", time.Now().Add(-time.Second).Unix(), ""), 503},
		"not base64":    {"ske_maintenance=%%%", 503},
		"near the path": {"", 503},
	} {
		path := "/"
		if name == "near the path" {
			path = "/s3cret-not"
		}
		if res, _ := do(t, h, "GET", path, "", map[string]string{"Cookie": c.cookie}); res.StatusCode != c.status {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
}

func TestTheAppsOwnMaintenancePage(t *testing.T) {
	inMaintenance(t)
	dir := t.TempDir()
	t.Chdir(dir)

	if err := os.MkdirAll(filepath.Join(dir, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "503.html"), []byte("<p>public page</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, body := do(t, Maintenance()(plainApp()), "GET", "/", "", nil); body != "<p>public page</p>" {
		t.Fatalf("public: %q", body)
	}

	if err := os.MkdirAll(filepath.Join(dir, "views"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "views", "503.html"), []byte("<p>views page</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Maintenance()(plainApp())
	if _, body := do(t, h, "GET", "/", "", nil); body != "<p>views page</p>" {
		t.Fatalf("views first: %q", body)
	}
	// Read once: fixed per deploy.
	_ = os.Remove(filepath.Join(dir, "views", "503.html"))
	if _, body := do(t, h, "GET", "/", "", nil); body != "<p>views page</p>" {
		t.Fatalf("read again: %q", body)
	}

	named := filepath.Join(dir, "down.html")
	_ = os.WriteFile(named, []byte("named"), 0o644)
	if _, body := do(t, Maintenance(WithMaintenancePage(named))(plainApp()), "GET", "/", "", nil); body != "named" {
		t.Fatalf("named: %q", body)
	}
}

func TestAPageFunctionRendersForTheRequestAndFallsBackWhenItFails(t *testing.T) {
	inMaintenance(t)
	t.Chdir(t.TempDir())
	render := WithMaintenancePageFunc(func(r *http.Request) ([]byte, error) { return []byte("<p>" + r.URL.Path + "</p>"), nil })
	if _, body := do(t, Maintenance(render)(plainApp()), "GET", "/shop", "", nil); body != "<p>/shop</p>" {
		t.Fatalf("rendered %q", body)
	}
	broken := WithMaintenancePageFunc(func(*http.Request) ([]byte, error) { return nil, errors.New("template broke") })
	res, body := do(t, Maintenance(broken, WithLogger(quiet))(plainApp()), "GET", "/", "", nil)
	if res.StatusCode != 503 || !strings.Contains(body, "down for maintenance") {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
}

func TestMaintenanceActive(t *testing.T) {
	inMaintenance(t)
	if !MaintenanceActive() {
		t.Fatal("not active")
	}
	offPlatform(t)
	if MaintenanceActive() {
		t.Fatal("active off the platform")
	}
}
