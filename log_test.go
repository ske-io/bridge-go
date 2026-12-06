package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"testing"
)

// records decodes the JSON lines written to buf.
func records(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("not one JSON record per line: %q", line)
		}
		out = append(out, r)
	}
	return out
}

func TestEachRecordIsOneJSONLineInThePlatformsEnvelope(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewLogHandler(&buf, nil))
	log.Info("Order placed\nsecond line", "order", 7, slog.Group("customer", "id", "c1"))

	got := records(t, &buf)
	if len(got) != 1 {
		t.Fatalf("%d records", len(got))
	}
	r := got[0]
	if r["message"] != "Order placed\nsecond line" || r["level_name"] != "INFO" || r["channel"] != "app" {
		t.Fatalf("record %v", r)
	}
	ctx := r["context"].(map[string]any)
	if ctx["order"] != float64(7) || ctx["customer"].(map[string]any)["id"] != "c1" {
		t.Fatalf("context %v", ctx)
	}
	if extra, ok := r["extra"].(map[string]any); !ok || len(extra) != 0 {
		t.Fatalf("extra %v", r["extra"])
	}
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}\+00:00$`).MatchString(r["datetime"].(string)) {
		t.Fatalf("datetime %v", r["datetime"])
	}
	if len(r) != 6 {
		t.Fatalf("fields %v", r)
	}
}

func TestLevelsMapToThePlatformsNames(t *testing.T) {
	for level, want := range map[slog.Level]string{
		slog.LevelDebug - 4: "DEBUG",
		slog.LevelDebug:     "DEBUG",
		slog.LevelInfo:      "INFO",
		slog.LevelInfo + 1:  "INFO",
		LevelNotice:         "NOTICE",
		slog.LevelWarn:      "WARNING",
		slog.LevelError:     "ERROR",
		LevelCritical:       "CRITICAL",
		LevelAlert:          "ALERT",
		LevelEmergency:      "EMERGENCY",
		LevelEmergency + 9:  "EMERGENCY",
	} {
		var buf bytes.Buffer
		slog.New(NewLogHandler(&buf, &slog.HandlerOptions{Level: slog.Level(-100)})).Log(context.Background(), level, "m")
		if got := records(t, &buf)[0]["level_name"]; got != want {
			t.Errorf("level %d: %v, want %s", level, got, want)
		}
	}
}

func TestTheHandlerHonoursItsMinimumLevel(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewLogHandler(&buf, nil))
	log.Debug("hidden")
	log.Info("shown")
	if got := records(t, &buf); len(got) != 1 || got[0]["message"] != "shown" {
		t.Fatalf("records %v", got)
	}
}

func TestChannelAttributesAndGroupsCarryThrough(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewLogHandler(&buf, nil)).With(ChannelKey, "billing", "tenant", "t1").WithGroup("req").With("path", "/pay")
	log.Warn("Slow", "ms", 900)
	r := records(t, &buf)[0]
	ctx := r["context"].(map[string]any)
	if r["channel"] != "billing" || ctx["tenant"] != "t1" || ctx["req"].(map[string]any)["path"] != "/pay" || ctx["req"].(map[string]any)["ms"] != float64(900) {
		t.Fatalf("record %v", r)
	}
	if _, ok := ctx[ChannelKey]; ok {
		t.Fatalf("channel left in context: %v", ctx)
	}
}

type paymentError struct{ cause error }

func (e *paymentError) Error() string { return "payment failed" }
func (e *paymentError) Unwrap() error { return e.cause }

func TestAnErrorBecomesTheRecordsException(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewLogHandler(&buf, &slog.HandlerOptions{AddSource: true}))
	err := fmt.Errorf("checkout: %w", &paymentError{cause: errors.New("card expired")})
	log.Error("Payment failed", "order", 7, "err", err)

	ctx := records(t, &buf)[0]["context"].(map[string]any)
	if _, ok := ctx["err"]; ok {
		t.Fatalf("error left under its own key: %v", ctx)
	}
	ex := ctx["exception"].(map[string]any)
	if ex["class"] != "*fmt.wrapError" || ex["message"] != "checkout: payment failed" {
		t.Fatalf("exception %v", ex)
	}
	if file, _ := ex["file"].(string); !strings.Contains(file, "log_test.go:") {
		t.Fatalf("file %v", ex["file"])
	}
	if trace, ok := ex["trace"].([]any); !ok || trace == nil {
		t.Fatalf("trace %v", ex["trace"])
	}
	prev := ex["previous"].(map[string]any)
	if prev["class"] != "*bridge.paymentError" || prev["previous"].(map[string]any)["message"] != "card expired" {
		t.Fatalf("previous %v", prev)
	}
}

func TestARecordWrittenForARequestCarriesItsID(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewLogHandler(&buf, nil))
	log.InfoContext(withRequestID(context.Background(), "req-1"), "in a request")
	log.Info("outside")
	got := records(t, &buf)
	if got[0]["context"].(map[string]any)["request_id"] != "req-1" {
		t.Fatalf("first %v", got[0])
	}
	if _, ok := got[1]["context"].(map[string]any)["request_id"]; ok {
		t.Fatalf("second %v", got[1])
	}
}

func TestLogHandlerWritesJSONOnThePlatformOnly(t *testing.T) {
	for _, c := range []struct {
		name     string
		platform bool
		format   string
		json     bool
	}{
		{"on the platform", true, "", true},
		{"plain opt-out", true, "plain", false},
		{"off the platform", false, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.platform {
				onPlatform(t)
			} else {
				offPlatform(t)
			}
			t.Setenv("SKE_LOG_FORMAT", c.format)
			_, isJSON := LogHandler(nil).(*logHandler)
			if isJSON != c.json {
				t.Fatalf("json handler %v", isJSON)
			}
		})
	}
}

func TestReplaceAttrIsCalledForTheBuiltInsToo(t *testing.T) {
	var buf bytes.Buffer
	replace := func(groups []string, a slog.Attr) slog.Attr {
		switch {
		case groups == nil && a.Key == slog.TimeKey:
			return slog.Attr{}
		case groups == nil && a.Key == slog.LevelKey:
			return slog.Any(slog.LevelKey, LevelCritical)
		case groups == nil && a.Key == slog.MessageKey:
			return slog.String(slog.MessageKey, "[redacted]")
		case a.Key == "password":
			return slog.String("password", "***")
		}
		return a
	}
	slog.New(NewLogHandler(&buf, &slog.HandlerOptions{ReplaceAttr: replace})).Info("secret 1234", "password", "hunter2")
	r := records(t, &buf)[0]
	if _, ok := r["datetime"]; ok || r["level_name"] != "CRITICAL" || r["message"] != "[redacted]" || r["context"].(map[string]any)["password"] != "***" {
		t.Fatalf("record %v", r)
	}
}

func TestARecoveredPanicCarriesItsStack(t *testing.T) {
	var buf bytes.Buffer
	err := callRecovered(func() error { panicsHere(); return nil })
	slog.New(NewLogHandler(&buf, nil)).Error("A job failed", ExceptionKey, err)
	ex := records(t, &buf)[0]["context"].(map[string]any)["exception"].(map[string]any)
	file, _ := ex["file"].(string)
	trace, _ := ex["trace"].([]any)
	if ex["message"] != "panic: boom" || !strings.Contains(file, "log_test.go:") || len(trace) == 0 {
		t.Fatalf("exception %v", ex)
	}
	for _, frame := range trace {
		if !regexp.MustCompile(`^\S+\.(go|s):\d+$`).MatchString(frame.(string)) {
			t.Fatalf("frame %q is not path:line", frame)
		}
	}
}

func panicsHere() { panic("boom") }

func TestTheBridgesOwnRecordsAreJSONOnThePlatformByDefault(t *testing.T) {
	onPlatform(t)
	t.Setenv("SKE_LOG_FORMAT", "")
	if _, ok := bridgeLogger(nil).Handler().(*logHandler); !ok {
		t.Fatal("not the JSON handler on the platform")
	}
	offPlatform(t)
	if _, ok := bridgeLogger(nil).Handler().(*logHandler); ok {
		t.Fatal("JSON off the platform")
	}
}
