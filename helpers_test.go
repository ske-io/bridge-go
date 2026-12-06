package bridge

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// onPlatform sets the variables the platform sets on every function.
func onPlatform(t *testing.T) {
	t.Helper()
	t.Setenv("SKE_PROJECT_TYPE", "go")
	t.Setenv("SKE_ENVIRONMENT", "production")
}

// offPlatform clears them, whatever the machine running the tests has.
func offPlatform(t *testing.T) {
	t.Helper()
	t.Setenv("SKE_PROJECT_TYPE", "")
	t.Setenv("SKE_ENVIRONMENT", "")
}

// do sends one request to h and returns the recorded response and its body.
func do(t *testing.T, h http.Handler, method, target string, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	res := rec.Result()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}
