package bridge

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestTheSQSSenderUsesTheRoleCredentialsAndTheRegion(t *testing.T) {
	var mu sync.Mutex
	var got struct {
		token, auth, target, body string
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got.token, got.auth, got.target, got.body = r.Header.Get("X-Amz-Security-Token"), r.Header.Get("Authorization"), r.Header.Get("X-Amz-Target"), string(b)
		mu.Unlock()
		var in struct{ MessageBody string }
		_ = json.Unmarshal(b, &in)
		sum := md5.Sum([]byte(in.MessageBody))
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		_, _ = w.Write([]byte(`{"MessageId":"m","MD5OfMessageBody":"` + hex.EncodeToString(sum[:]) + `"}`))
	}))
	defer server.Close()

	onPlatform(t)
	sqsEnv(t, "")
	t.Setenv("SQS_PREFIX", server.URL+"/123456789012")
	t.Setenv("AWS_ENDPOINT_URL_SQS", server.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDEXAMPLE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	t.Setenv("AWS_SESSION_TOKEN", "role-session-token")
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "eu-west-3")
	t.Setenv("AWS_CONFIG_FILE", "/nonexistent")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "/nonexistent")
	t.Setenv("AWS_PROFILE", "")

	jobs := NewJobs()
	define(t, jobs, "a", func(context.Context, Job) error { return nil })
	if _, err := jobs.Dispatch(context.Background(), "a", 1, Delay(5e9)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got.token != "role-session-token" {
		t.Errorf("session token %q", got.token)
	}
	if !strings.Contains(got.auth, "/eu-west-3/sqs/") {
		t.Errorf("not signed for AWS_DEFAULT_REGION: %q", got.auth)
	}
	if got.target != "AmazonSQS.SendMessage" {
		t.Errorf("target %q", got.target)
	}
	for _, part := range []string{`"QueueUrl":"` + server.URL + `/123456789012/default-production"`, `"DelaySeconds":5`, `\"job\":\"a\"`} {
		if !strings.Contains(got.body, part) {
			t.Errorf("body %s lacks %s", got.body, part)
		}
	}

	// AWS_REGION wins over AWS_DEFAULT_REGION.
	mu.Unlock()
	t.Setenv("AWS_REGION", "ca-central-1")
	other := NewJobs()
	define(t, other, "a", func(context.Context, Job) error { return nil })
	if _, err := other.Dispatch(context.Background(), "a", 1); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if !strings.Contains(got.auth, "/ca-central-1/sqs/") {
		t.Errorf("not signed for AWS_REGION: %q", got.auth)
	}
}
