package bridge

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Maintenance mode, driven by the platform. The platform puts an
// environment into maintenance by redeploying it with MAINTENANCE_MODE=true,
// so every instance sees the same state.

const (
	maintenanceCookie   = "ske_maintenance"
	maintenanceLifetime = 12 * time.Hour
	bypassHeader        = "SKE-Maintenance-Bypass"
)

// defaultMaintenancePage is answered when the app has no page of its own.
const defaultMaintenancePage = `<!doctype html><html lang="en"><head><meta charset="utf-8">` +
	`<meta name="viewport" content="width=device-width, initial-scale=1">` +
	`<title>Service Unavailable</title></head>` +
	`<body><h1>Service Unavailable</h1>` +
	`<p>This site is down for maintenance. Please try again shortly.</p></body></html>`

// maintenancePageFiles is where the app's own page is looked for, from the
// working directory, in order.
var maintenancePageFiles = []string{"views/503.html", "public/503.html"}

// WithMaintenancePage names the file holding the app's maintenance page, in
// place of views/503.html then public/503.html from the working directory.
func WithMaintenancePage(path string) Option {
	return func(o *options) { o.pageFile = path; o.pageFunc = nil }
}

// WithMaintenancePageFunc renders the maintenance page for a request, for a
// page made from a template. An error falls back to the minimal page.
func WithMaintenancePageFunc(render func(*http.Request) ([]byte, error)) Option {
	return func(o *options) { o.pageFunc = render; o.pageFile = "" }
}

// MaintenanceActive reports whether the platform has this environment in
// maintenance mode.
func MaintenanceActive() bool {
	return OnPlatform() && getenv("MAINTENANCE_MODE") == "true"
}

// Maintenance is middleware answering visitor requests 503 Service
// Unavailable while the platform has the environment in maintenance mode,
// with the app's maintenance page (see [WithMaintenancePage]) or a minimal
// one. It reads the environment when it is built; off the platform, or with
// maintenance off, it returns next unchanged.
//
// What keeps working:
//
//   - The platform's internal routes (/__ske/*) and any request carrying
//     the platform's verified internal header, such as a warmup request.
//   - Visitors the platform lets through from the environment's access
//     list, which it marks with the SKE-Maintenance-Bypass header carrying
//     SKE_MAINTENANCE_BYPASS_TOKEN.
//   - Whoever has MAINTENANCE_MODE_SECRET: visiting /<secret> sets the
//     ske_maintenance cookie (HttpOnly, SameSite=Lax, Secure over HTTPS)
//     and redirects to /; the cookie lets that browser in for 12 hours. It
//     is signed with the secret, so changing the secret ends it.
func Maintenance(opts ...Option) func(http.Handler) http.Handler {
	o := newOptions(opts)
	return func(next http.Handler) http.Handler {
		if !MaintenanceActive() {
			return next
		}
		m := &maintenance{o: o, secret: getenv("MAINTENANCE_MODE_SECRET"), token: getenv("SKE_MAINTENANCE_BYPASS_TOKEN")}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m.serve(w, r, next)
		})
	}
}

type maintenance struct {
	o      *options
	secret string
	token  string

	pageOnce sync.Once
	page     []byte
}

func (m *maintenance) serve(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if isInternalPath(r.URL.Path) || isInternal(r) {
		next.ServeHTTP(w, r)
		return
	}
	if m.token != "" {
		if values := r.Header.Values(bypassHeader); len(values) == 1 && safeEqual(values[0], m.token) {
			next.ServeHTTP(w, r)
			return
		}
	}
	if m.secret != "" {
		if safeEqual(strings.Trim(r.URL.Path, "/"), m.secret) {
			secure := forwardedClient(r).Protocol == "https" || r.TLS != nil
			http.SetCookie(w, m.cookie(secure))
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		if c, err := r.Cookie(maintenanceCookie); err == nil && m.validCookie(c.Value) {
			next.ServeHTTP(w, r)
			return
		}
	}

	page := m.pageFor(r)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(page)))
	h.Set("Cache-Control", "no-store")
	h.Set("Retry-After", "60")
	w.WriteHeader(http.StatusServiceUnavailable)
	if r.Method != http.MethodHead {
		_, _ = w.Write(page)
	}
}

// pageFor is the page for r: rendered, or the app's file read once (it is
// fixed per deploy), or the minimal page.
func (m *maintenance) pageFor(r *http.Request) []byte {
	if m.o.pageFunc != nil {
		page, err := m.o.pageFunc(r)
		if err == nil && page != nil {
			return page
		}
		if err != nil {
			m.o.log().ErrorContext(r.Context(), "The maintenance page could not be rendered", ExceptionKey, err)
		}
		return []byte(defaultMaintenancePage)
	}
	m.pageOnce.Do(func() {
		files := maintenancePageFiles
		if m.o.pageFile != "" {
			files = []string{m.o.pageFile}
		}
		for _, f := range files {
			if b, err := os.ReadFile(f); err == nil {
				m.page = b
				return
			}
		}
		m.page = []byte(defaultMaintenancePage)
	})
	return m.page
}

type bypassCookie struct {
	ExpiresAt int64  `json:"expires_at"`
	MAC       string `json:"mac"`
}

func (m *maintenance) cookie(secure bool) *http.Cookie {
	expires := time.Now().Add(maintenanceLifetime).Unix()
	value, _ := json.Marshal(bypassCookie{ExpiresAt: expires, MAC: m.mac(expires)})
	return &http.Cookie{
		Name:     maintenanceCookie,
		Value:    base64.RawURLEncoding.EncodeToString(value),
		Path:     "/",
		MaxAge:   int(maintenanceLifetime / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	}
}

func (m *maintenance) validCookie(value string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return false
	}
	var c bypassCookie
	if json.Unmarshal(raw, &c) != nil || c.MAC == "" {
		return false
	}
	return safeEqual(c.MAC, m.mac(c.ExpiresAt)) && time.Now().Unix() < c.ExpiresAt
}

func (m *maintenance) mac(expires int64) string {
	h := hmac.New(sha256.New, []byte(m.secret))
	h.Write([]byte(strconv.FormatInt(expires, 10)))
	return hex.EncodeToString(h.Sum(nil))
}

// isInternalPath reports whether p is under the platform's prefix, spelt
// exactly as Handler answers it.
func isInternalPath(p string) bool {
	return p == "/__ske" || strings.HasPrefix(p, Prefix)
}
