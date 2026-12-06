package bridge

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestHealthAnswersOKForGetAndHeadOnly(t *testing.T) {
	onPlatform(t)
	h := Handler()

	res, body := do(t, h, http.MethodGet, "/__ske/health", "", nil)
	if res.StatusCode != 200 || body != `{"status":"ok"}` {
		t.Fatalf("GET: %d %q", res.StatusCode, body)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q", ct)
	}
	res, body = do(t, h, http.MethodHead, "/__ske/health", "", nil)
	if res.StatusCode != 200 || body != "" {
		t.Fatalf("HEAD: %d %q", res.StatusCode, body)
	}
	res, _ = do(t, h, http.MethodPost, "/__ske/health", "", nil)
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", res.StatusCode)
	}
}

var internal = map[string]string{"X-Ske-Internal": "true", "X-Ske-Internal-Token": internalToken}

func TestQueueAnswersOnlyThePlatformsOwnRequests(t *testing.T) {
	onPlatform(t)
	h := Handler(WithJobs(NewJobs()))
	empty := `{"source":"sqs","records":[]}`

	cases := []struct {
		name    string
		method  string
		path    string
		headers map[string]string
		status  int
	}{
		{"no marker", "POST", "/__ske/queue", nil, 404},
		{"wrong marker", "POST", "/__ske/queue", map[string]string{"X-Ske-Internal": "yes"}, 404},
		{"marker with a longer value", "POST", "/__ske/queue", map[string]string{"X-Ske-Internal": "true "}, 404},
		{"unknown internal path", "POST", "/__ske/cli", internal, 404},
		{"scheduler has no route", "POST", "/__ske/scheduler", internal, 404},
		{"wrong method", "GET", "/__ske/queue", internal, 405},
		{"marked", "POST", "/__ske/queue", internal, 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, body := do(t, h, c.method, c.path, empty, c.headers)
			if res.StatusCode != c.status {
				t.Fatalf("status %d, want %d: %s", res.StatusCode, c.status, body)
			}
			if c.status == 200 && body != `{"processed":0,"outcomes":[]}` {
				t.Fatalf("body %s", body)
			}
		})
	}
}

func TestHandlerOffThePlatformAnswersHealthAndNoQueue(t *testing.T) {
	offPlatform(t)
	h := Handler(WithJobs(NewJobs()))
	if res, _ := do(t, h, "POST", "/__ske/queue", `{"records":[]}`, internal); res.StatusCode != 404 {
		t.Fatalf("queue %d", res.StatusCode)
	}
	if res, body := do(t, h, "GET", "/__ske/health", "", nil); res.StatusCode != 200 || !strings.Contains(body, `"ok"`) {
		t.Fatalf("health %d %q", res.StatusCode, body)
	}
}

func TestQueueRefusesABodyLargerThanABatchCanBe(t *testing.T) {
	onPlatform(t)
	body := `{"records":[],"pad":"` + strings.Repeat("x", maxBatchBytes) + `"}`
	if res, _ := do(t, Handler(WithJobs(NewJobs())), "POST", "/__ske/queue", body, internal); res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestQueueRefusesAPayloadThatIsNotAJSONObject(t *testing.T) {
	onPlatform(t)
	for _, body := range []string{"not json", "[]", "null"} {
		res, _ := do(t, Handler(WithJobs(NewJobs())), "POST", "/__ske/queue", body, internal)
		if res.StatusCode != 400 {
			t.Fatalf("%q: status %d", body, res.StatusCode)
		}
	}
}

func TestWrapAnswersThePlatformsRoutesBeforeTheAppAndAppliesTheMiddleware(t *testing.T) {
	inMaintenance(t, "SKE_MAINTENANCE_BYPASS_TOKEN", "tok")
	reached := false
	var s seen
	appHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		app(&s).ServeHTTP(w, r)
	})
	h := Wrap(appHandler, WithJobs(NewJobs()), WithLogger(quiet))

	if res, body := do(t, h, "GET", "/__ske/health", "", nil); res.StatusCode != 200 || body != `{"status":"ok"}` || reached {
		t.Fatalf("health %d %q reached=%v", res.StatusCode, body, reached)
	}
	if res, _ := do(t, h, "POST", "/__ske/queue", `{"records":[]}`, internal); res.StatusCode != 200 || reached {
		t.Fatalf("queue %d reached=%v", res.StatusCode, reached)
	}
	if res, _ := do(t, h, "GET", "/", "", nil); res.StatusCode != 503 || reached {
		t.Fatalf("maintenance %d reached=%v", res.StatusCode, reached)
	}
	headers := map[string]string{"SKE-Maintenance-Bypass": "tok", "X-Request-Id": "r1", "X-Forwarded-For": "203.0.113.9", "X-Forwarded-Proto": "https"}
	if res, _ := do(t, h, "GET", "/", "", headers); res.StatusCode != 200 || s.requestID != "r1" || s.client.Address != "203.0.113.9" || s.client.Protocol != "https" {
		t.Fatalf("app %d %+v", res.StatusCode, s)
	}
}

func TestWrapOffThePlatformLeavesTheAppItsRoutes(t *testing.T) {
	offPlatform(t)
	var s seen
	h := Wrap(app(&s))
	if res, body := do(t, h, "GET", "/__ske/health", "", nil); res.StatusCode != 200 || !strings.Contains(body, `"ok"`) {
		t.Fatalf("health %d %q", res.StatusCode, body)
	}
	if res, body := do(t, h, "POST", "/__ske/queue", `{"records":[]}`, internal); res.StatusCode != 404 || body == "app" {
		t.Fatalf("queue %d %q", res.StatusCode, body)
	}
	if res, body := do(t, h, "GET", "/", "", map[string]string{"X-Forwarded-For": "203.0.113.9"}); body != "app" || s.hasClient || res.StatusCode != 200 {
		t.Fatalf("app %d %+v", res.StatusCode, s)
	}
}

func TestQueueAnswersOnlyRequestsCarryingThePlatformsToken(t *testing.T) {
	empty := `{"source":"sqs","records":[]}`
	cases := []struct {
		name    string
		token   *string // SKE_INTERNAL_TOKEN; nil leaves it unset
		headers http.Header
		status  int
	}{
		{"marker and matching token", ptr(internalToken), header("true", internalToken), 200},
		{"wrong token", ptr(internalToken), header("true", internalToken+"x"), 404},
		{"token header missing", ptr(internalToken), http.Header{"X-Ske-Internal": {"true"}}, 404},
		{"token header sent twice", ptr(internalToken), http.Header{"X-Ske-Internal": {"true"}, "X-Ske-Internal-Token": {internalToken, internalToken}}, 404},
		{"token unset, token header absent", nil, http.Header{"X-Ske-Internal": {"true"}}, 404},
		{"token unset, token header empty", nil, header("true", ""), 404},
		{"token unset, token header present", nil, header("true", internalToken), 404},
		{"token empty, token header empty", ptr(""), header("true", ""), 404},
		{"token empty, token header absent", ptr(""), http.Header{"X-Ske-Internal": {"true"}}, 404},
		{"token matches, marker missing", ptr(internalToken), http.Header{"X-Ske-Internal-Token": {internalToken}}, 404},
		{"token matches, wrong marker", ptr(internalToken), header("false", internalToken), 404},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			onPlatform(t)
			setToken(t, c.token)
			res, body := doHeader(t, Handler(WithJobs(NewJobs())), "POST", "/__ske/queue", empty, c.headers)
			if res.StatusCode != c.status {
				t.Fatalf("status %d, want %d: %s", res.StatusCode, c.status, body)
			}
		})
	}
}

// header is the platform's marker and token headers, each sent once.
func header(marker, token string) http.Header {
	return http.Header{"X-Ske-Internal": {marker}, "X-Ske-Internal-Token": {token}}
}

func ptr(s string) *string { return &s }

// setToken sets SKE_INTERNAL_TOKEN to *token, or unsets it for this test
// when token is nil.
func setToken(t *testing.T, token *string) {
	t.Helper()
	t.Setenv("SKE_INTERNAL_TOKEN", "")
	if token == nil {
		_ = os.Unsetenv("SKE_INTERNAL_TOKEN")
		return
	}
	t.Setenv("SKE_INTERNAL_TOKEN", *token)
}

// doHeader is do with headers that may repeat.
func doHeader(t *testing.T, h http.Handler, method, target, body string, headers http.Header) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header = headers.Clone()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result(), rec.Body.String()
}
