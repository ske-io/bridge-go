package bridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// echo is an app that reports what the bridge left it.
type seen struct {
	requestID  string
	remoteAddr string
	host       string
	client     ClientInfo
	hasClient  bool
}

func app(s *seen) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requestID = RequestIDFrom(r.Context())
		s.remoteAddr = r.RemoteAddr
		s.host = r.Host
		s.client, s.hasClient = ClientInfoFrom(r.Context())
		_, _ = w.Write([]byte("app"))
	})
}

func TestRequestIDPutsThePlatformsIDOnTheRequestContext(t *testing.T) {
	onPlatform(t)
	var s seen
	h := RequestID()(app(&s))
	do(t, h, "GET", "/", "", map[string]string{"X-Request-Id": "req-9"})
	if s.requestID != "req-9" {
		t.Fatalf("request id %q", s.requestID)
	}
	do(t, h, "GET", "/", "", nil)
	if s.requestID != "" {
		t.Fatalf("request id %q without the header", s.requestID)
	}

	offPlatform(t)
	off := RequestID()(app(&s))
	do(t, off, "GET", "/", "", map[string]string{"X-Request-Id": "req-9"})
	if s.requestID != "" {
		t.Fatalf("off the platform: %q", s.requestID)
	}
}

func TestADeliveredJobRunsAsPartOfTheQueueRequest(t *testing.T) {
	onPlatform(t)
	jobs := NewJobs()
	var id string
	define(t, jobs, "ok", func(ctx context.Context, _ Job) error { id = RequestIDFrom(ctx); return nil })
	headers := map[string]string{"X-Ske-Internal": "true", "X-Ske-Internal-Token": internalToken, "X-Request-Id": "req-q"}
	do(t, Handler(WithJobs(jobs), WithLogger(quiet)), "POST", "/__ske/queue", batchBody([]map[string]any{rec("m", "ok", 1, 1)}, nil), headers)
	if id != "req-q" {
		t.Fatalf("request id %q", id)
	}
}

func TestForwardedTrustsExactlyThePlatformsHop(t *testing.T) {
	onPlatform(t)
	cases := []struct {
		name    string
		headers map[string]string
		want    ClientInfo
		remote  string
		host    string
	}{
		{
			"every header",
			map[string]string{"X-Forwarded-For": "203.0.113.9", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "shop.example.com:8443", "X-Forwarded-Port": "8443"},
			ClientInfo{Address: "203.0.113.9", Protocol: "https", Host: "shop.example.com:8443", Hostname: "shop.example.com", Port: 8443},
			"203.0.113.9", "shop.example.com:8443",
		},
		{
			"only the last address is vouched for",
			map[string]string{"X-Forwarded-For": "6.6.6.6, 203.0.113.9", "X-Forwarded-Proto": "http", "X-Forwarded-Port": "80"},
			ClientInfo{Address: "203.0.113.9", Protocol: "http", Host: "example.com", Hostname: "example.com", Port: 80},
			"203.0.113.9", "example.com",
		},
		{
			"an address that is not an IP is not taken",
			map[string]string{"X-Forwarded-For": "not-an-ip", "X-Forwarded-Proto": "HTTPS"},
			ClientInfo{Address: "192.0.2.1", Protocol: "https", Host: "example.com", Hostname: "example.com"},
			"192.0.2.1", "example.com",
		},
		{
			"an IPv6 host and client",
			map[string]string{"X-Forwarded-For": "2001:db8::1", "X-Forwarded-Host": "[2001:db8::2]:8080"},
			ClientInfo{Address: "2001:db8::1", Protocol: "http", Host: "[2001:db8::2]:8080", Hostname: "[2001:db8::2]"},
			"2001:db8::1", "[2001:db8::2]:8080",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var s seen
			do(t, Forwarded()(app(&s)), "GET", "http://example.com/", "", c.headers)
			if !s.hasClient || s.client != c.want {
				t.Fatalf("client %+v (%v), want %+v", s.client, s.hasClient, c.want)
			}
			if s.remoteAddr != c.remote || s.host != c.host {
				t.Fatalf("RemoteAddr %q Host %q", s.remoteAddr, s.host)
			}
		})
	}
}

func TestForwardedChangesNothingOffThePlatform(t *testing.T) {
	offPlatform(t)
	var s seen
	do(t, Forwarded()(app(&s)), "GET", "http://example.com/", "", map[string]string{"X-Forwarded-For": "203.0.113.9", "X-Forwarded-Host": "evil.example"})
	if s.hasClient || s.remoteAddr != "192.0.2.1:1234" || s.host != "example.com" {
		t.Fatalf("%+v", s)
	}
}

func TestForwardedLeavesTheCallersRequestAlone(t *testing.T) {
	onPlatform(t)
	req := httptest.NewRequest("GET", "http://example.com/", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	Forwarded()(plainApp()).ServeHTTP(httptest.NewRecorder(), req)
	if req.URL.Scheme != "http" || req.RemoteAddr != "192.0.2.1:1234" {
		t.Fatalf("the caller's request changed: scheme %q, RemoteAddr %q", req.URL.Scheme, req.RemoteAddr)
	}
}
