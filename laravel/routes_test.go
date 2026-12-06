package bridgelaravel

import (
	"net/http"
	"os"
	"testing"
)

func TestHealthAnswersAheadOfHostChecks(t *testing.T) {
	onPlatform(t)
	app := newApp(t, nil, laravelOptions())

	res := app.do(http.MethodGet, "/__ske/health", "", nil)
	if res.Code != http.StatusOK || res.Body.String() != `{"status":"ok"}` {
		t.Fatalf("health: %d %s", res.Code, res.Body)
	}
	// The app's own routes still get the framework's host check.
	if res := app.do(http.MethodGet, "/", "", nil); res.Code != http.StatusBadRequest {
		t.Fatalf("app route from an untrusted host: %d, want 400", res.Code)
	}
}

func TestHealthAnswersOffThePlatform(t *testing.T) {
	app := newApp(t, nil, laravelOptions())
	if res := app.do(http.MethodHead, "/__ske/health", "", nil); res.Code != http.StatusOK {
		t.Fatalf("health off the platform: %d", res.Code)
	}
}

func TestQueueIsHiddenWithoutThePlatformOrItsHeader(t *testing.T) {
	t.Run("off the platform", func(t *testing.T) {
		app := newApp(t, nil, laravelOptions())
		if res := app.do(http.MethodPost, "/__ske/queue", `{"records":[]}`, internal()); res.Code != http.StatusNotFound {
			t.Fatalf("queue off the platform: %d, want 404", res.Code)
		}
	})
	t.Run("without the internal header", func(t *testing.T) {
		onPlatform(t)
		app := newApp(t, nil, laravelOptions())
		if res := app.do(http.MethodPost, "/__ske/queue", `{"records":[]}`, nil); res.Code != http.StatusNotFound {
			t.Fatalf("queue without the header: %d, want 404", res.Code)
		}
	})
	t.Run("other paths under the prefix", func(t *testing.T) {
		onPlatform(t)
		app := newApp(t, nil, laravelOptions())
		if res := app.do(http.MethodGet, "/__ske/anything", "", internal()); res.Code != http.StatusNotFound {
			t.Fatalf("unknown internal path: %d, want 404", res.Code)
		}
	})
	t.Run("wrong method", func(t *testing.T) {
		onPlatform(t)
		app := newApp(t, nil, laravelOptions())
		if res := app.do(http.MethodGet, "/__ske/queue", "", internal()); res.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET queue: %d, want 405", res.Code)
		}
	})
}

func TestQueueAnswersOnlyRequestsCarryingThePlatformsToken(t *testing.T) {
	cases := []struct {
		name   string
		token  *string // SKE_INTERNAL_TOKEN; nil leaves it unset
		header http.Header
		status int
	}{
		{"marker and matching token", ptr(internalToken), header("true", internalToken), http.StatusOK},
		{"wrong token", ptr(internalToken), header("true", internalToken+"x"), http.StatusNotFound},
		{"token header missing", ptr(internalToken), http.Header{"X-Ske-Internal": {"true"}}, http.StatusNotFound},
		{"token header sent twice", ptr(internalToken), http.Header{"X-Ske-Internal": {"true"}, "X-Ske-Internal-Token": {internalToken, internalToken}}, http.StatusNotFound},
		{"token unset, token header absent", nil, http.Header{"X-Ske-Internal": {"true"}}, http.StatusNotFound},
		{"token unset, token header empty", nil, header("true", ""), http.StatusNotFound},
		{"token unset, token header present", nil, header("true", internalToken), http.StatusNotFound},
		{"token empty, token header empty", ptr(""), header("true", ""), http.StatusNotFound},
		{"token empty, token header absent", ptr(""), http.Header{"X-Ske-Internal": {"true"}}, http.StatusNotFound},
		{"token matches, marker missing", ptr(internalToken), http.Header{"X-Ske-Internal-Token": {internalToken}}, http.StatusNotFound},
		{"token matches, wrong marker", ptr(internalToken), header("false", internalToken), http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			onPlatform(t)
			t.Setenv("SKE_INTERNAL_TOKEN", "")
			if c.token == nil {
				_ = os.Unsetenv("SKE_INTERNAL_TOKEN")
			} else {
				t.Setenv("SKE_INTERNAL_TOKEN", *c.token)
			}
			app := newApp(t, nil, laravelOptions())
			c.header.Set("Content-Type", "application/json")
			if res := app.do(http.MethodPost, "/__ske/queue", `{"records":[]}`, c.header); res.Code != c.status {
				t.Fatalf("queue: %d, want %d: %s", res.Code, c.status, res.Body)
			}
		})
	}
}

// header is the platform's marker and token headers, each sent once.
func header(marker, token string) http.Header {
	return http.Header{"X-Ske-Internal": {marker}, "X-Ske-Internal-Token": {token}}
}

func ptr(s string) *string { return &s }
