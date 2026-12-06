package bridgelaravel

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// failForGood delivers a job that fails on its last try, with the request
// id the platform gives the queue request.
func failForGood(t *testing.T, app *testApp, sent *recorder) {
	t.Helper()
	body := dispatch(t, app, sent, testJob{Mode: "fail"})
	payload, _ := json.Marshal(map[string]any{"records": []record{{MessageID: "m1", Body: body, Attempts: 2}}})
	header := internal()
	header.Set("X-Request-Id", "req-123")
	if res := app.do(http.MethodPost, "/__ske/queue", string(payload), header); res.Code != http.StatusOK {
		t.Fatalf("queue: %d %s", res.Code, res.Body)
	}
}

func TestLogRecordsAreThePlatformsJSONLines(t *testing.T) {
	app, sent := queueApp(t, nil)
	failForGood(t, app, sent)

	var found bool
	for _, line := range strings.Split(strings.TrimSpace(app.logs.String()), "\n") {
		var rec struct {
			Message   string         `json:"message"`
			LevelName string         `json:"level_name"`
			Context   map[string]any `json:"context"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("not a JSON line: %q", line)
		}
		if strings.Contains(rec.Message, "the job broke") {
			found = true
			if rec.LevelName != "ERROR" || rec.Context["request_id"] != "req-123" || rec.Context["job"] != "test.job" {
				t.Fatalf("failure line: %s", line)
			}
		}
	}
	if !found {
		t.Fatalf("no line for the failed job in %q", app.logs.String())
	}
}

func TestPlainLogFormatKeepsTheFrameworksChannels(t *testing.T) {
	t.Setenv("SKE_LOG_FORMAT", "plain")
	app, sent := queueApp(t, nil)
	failForGood(t, app, sent)
	if strings.Contains(app.logs.String(), "the job broke") {
		t.Fatalf("the platform's lines were written: %q", app.logs.String())
	}
}
