package bridgelaravel

import (
	"net/http"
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
