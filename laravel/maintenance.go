package bridgelaravel

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com"
	"go.laravel.com/middleware"
	"go.laravel.com/web"
)

// Maintenance mode, driven by the platform. The platform puts an
// environment into maintenance by redeploying it with MAINTENANCE_MODE=true,
// so every instance sees the same state. The framework has no maintenance
// mode of its own: it leaves that to the hosting platform.

const (
	bypassCookie   = "laravel_maintenance"
	bypassLifetime = 12 * time.Hour
	bypassHeader   = "SKE-Maintenance-Bypass"
)

// platformMaintenance answers visitors with the application's own 503
// error page while the platform has the environment in maintenance mode.
// It runs after the framework's security headers, host checks and CORS, so
// those still apply to its answers. What keeps working:
//
//   - The platform's own requests (the internal header and token), such as
//     a warmup.
//
//   - Visitors the platform lets through from the environment's access
//     list, which it marks with the SKE-Maintenance-Bypass header carrying
//     SKE_MAINTENANCE_BYPASS_TOKEN. Without a token the header opens
//     nothing.
//
//   - Whoever has MAINTENANCE_MODE_SECRET: visiting /<secret> sets the
//     bypass cookie and redirects to /; the cookie lets that browser in for
//     12 hours.
//
//   - The paths given to WithMaintenanceExcept.
type platformMaintenance struct {
	secret, token string
	except        []string
}

// addMaintenance puts platform maintenance mode in the global stack, just
// before SpoofMethods, the first of the framework's middleware that prepares
// a request for the application, or last when an earlier package took that
// out.
func addMaintenance(m *laravel.Middleware, except []string) {
	mw := platformMaintenance{secret: os.Getenv("MAINTENANCE_MODE_SECRET"), token: os.Getenv("SKE_MAINTENANCE_BYPASS_TOKEN"), except: except}
	at := slices.IndexFunc(m.Global, func(x web.Middleware) bool {
		_, ok := x.(middleware.SpoofMethods)
		return ok
	})
	if at < 0 {
		m.Global.Append(mw)
		return
	}
	m.Global = slices.Insert(m.Global, at, web.Middleware(mw))
}

func (m platformMaintenance) Handle(r *web.Request, next web.Next) *web.Response {
	if isInternal(r.Request) || r.Is(m.except...) {
		return next(r)
	}
	if m.token != "" {
		if values := r.Header.Values(bypassHeader); len(values) == 1 && subtle.ConstantTimeCompare([]byte(values[0]), []byte(m.token)) == 1 {
			return next(r)
		}
	}
	if m.secret != "" {
		now := time.Now()
		if strings.Trim(r.URL.Path, "/") == strings.Trim(m.secret, "/") {
			expires := now.Add(bypassLifetime)
			return web.Redirect("/").WithCookie(&http.Cookie{
				Name: bypassCookie, Value: m.cookieValue(expires.Unix()), Path: "/", Expires: expires,
				HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.IsSecure(),
			})
		}
		if c, err := r.Cookie(bypassCookie); err == nil && m.validCookie(c.Value, now) {
			return next(r)
		}
	}
	return web.Fail(&web.Error{Status: http.StatusServiceUnavailable})
}

// bypass is the bypass cookie's payload.
type bypass struct {
	ExpiresAt int64  `json:"expires_at"`
	MAC       string `json:"mac"`
}

func (m platformMaintenance) cookieValue(expires int64) string {
	payload, _ := json.Marshal(bypass{ExpiresAt: expires, MAC: m.mac(expires)})
	return base64.StdEncoding.EncodeToString(payload)
}

func (m platformMaintenance) validCookie(value string, now time.Time) bool {
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return false
	}
	var payload bypass
	if json.Unmarshal(decoded, &payload) != nil {
		return false
	}
	return hmac.Equal([]byte(m.mac(payload.ExpiresAt)), []byte(payload.MAC)) && payload.ExpiresAt >= now.Unix()
}

// mac signs expires with the secret, so changing the secret ends every
// cookie.
func (m platformMaintenance) mac(expires int64) string {
	hash := hmac.New(sha256.New, []byte(m.secret))
	hash.Write([]byte(strconv.FormatInt(expires, 10)))
	return hex.EncodeToString(hash.Sum(nil))
}
