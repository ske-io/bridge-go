package bridge

import (
	"testing"
	"time"
)

func at(t *testing.T, value string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCronDueness(t *testing.T) {
	utc := time.UTC
	cases := []struct {
		expr string
		at   string
		due  bool
	}{
		{"* * * * *", "2026-03-06T10:17:00Z", true},
		{"*/15 * * * *", "2026-03-06T10:45:00Z", true},
		{"*/15 * * * *", "2026-03-06T10:46:00Z", false},
		{"5/20 * * * *", "2026-03-06T10:25:00Z", true},
		{"5/20 * * * *", "2026-03-06T10:45:00Z", true},
		{"5/20 * * * *", "2026-03-06T10:20:00Z", false},
		{"0 */3 * * *", "2026-03-06T09:00:00Z", true},
		{"0 */3 * * *", "2026-03-06T10:00:00Z", false},
		{"30 9-17 * * mon-fri", "2026-03-06T17:30:00Z", true},  // a Friday
		{"30 9-17 * * mon-fri", "2026-03-07T12:30:00Z", false}, // a Saturday
		{"0,30 8,20 * * *", "2026-03-06T20:30:00Z", true},
		{"1-30/5 * * * *", "2026-03-06T10:26:00Z", true},
		{"1-30/5 * * * *", "2026-03-06T10:31:00Z", false},
		{"@hourly", "2026-03-06T10:00:00Z", true},
		{"@hourly", "2026-03-06T10:01:00Z", false},
		{"@daily", "2026-03-06T00:00:00Z", true},
		{"@weekly", "2026-03-08T00:00:00Z", true}, // a Sunday
		{"@monthly", "2026-03-01T00:00:00Z", true},
		{"@yearly", "2026-01-01T00:00:00Z", true},
		{"@weekdays", "2026-03-07T00:00:00Z", false},
		{"@weekends", "2026-03-07T00:00:00Z", true},
		{"0 0 * * 7", "2026-03-08T00:00:00Z", true}, // 7 is Sunday too
		{"0 0 * * SUN", "2026-03-08T00:00:00Z", true},
		{"0 0 1 JAN *", "2026-01-01T00:00:00Z", true},
		{"0 0 29 feb *", "2028-02-29T00:00:00Z", true},
		{"0 0 31 * *", "2026-04-30T00:00:00Z", false},
		// Both day fields restricted: a day matching either is due.
		{"0 0 1,15 * mon", "2026-03-09T00:00:00Z", true},  // a Monday
		{"0 0 1,15 * mon", "2026-03-15T00:00:00Z", true},  // the 15th, a Sunday
		{"0 0 1,15 * mon", "2026-03-10T00:00:00Z", false}, // neither
		// A field covering every value is open, however it is written.
		{"0 0 */1 * 1", "2026-03-10T00:00:00Z", false}, // Tuesday: Mondays only
		{"0 0 1-31 * 1", "2026-03-09T00:00:00Z", true},
		{"0 0 1 * 0-6", "2026-03-02T00:00:00Z", false}, // the 2nd: the 1st only
		{"0 0 1 * 1-7", "2026-03-01T00:00:00Z", true},
		// Six fields, seconds first: due by the minute.
		{"0 30 9 * * *", "2026-03-06T09:30:00Z", true},
		{"*/10 * * * * *", "2026-03-06T09:31:00Z", true},
		{"? * * * *", "2026-03-06T09:31:00Z", true},
	}
	for _, c := range cases {
		cron, err := parseCron(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := cron.due(at(t, c.at), utc); got != c.due {
			t.Errorf("%s at %s: %v, want %v", c.expr, c.at, got, c.due)
		}
	}
}

func TestCronReadsTheMinuteInTheEntrysTimeZone(t *testing.T) {
	cases := []struct {
		expr, zone, at string
		due            bool
	}{
		{"0 9 * * *", "Europe/Paris", "2026-01-14T08:00:00Z", true}, // UTC+1 in winter
		{"0 9 * * *", "Europe/Paris", "2026-07-14T07:00:00Z", true}, // UTC+2 in summer
		{"0 9 * * *", "Europe/Paris", "2026-07-14T08:00:00Z", false},
		{"30 1 * * mon", "America/New_York", "2026-01-12T06:30:00Z", true},
		{"0 0 1 * *", "Asia/Kolkata", "2026-06-30T18:30:00Z", true},           // UTC+5:30
		{"45 */2 * * *", "Australia/Lord_Howe", "2026-07-14T12:15:00Z", true}, // UTC+10:30: 22:45
	}
	for _, c := range cases {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Skipf("no time zone data: %v", err)
		}
		cron, _ := parseCron(c.expr)
		if got := cron.due(at(t, c.at), loc); got != c.due {
			t.Errorf("%s in %s at %s: %v", c.expr, c.zone, c.at, got)
		}
	}
}

func TestSecondLevelCrons(t *testing.T) {
	for expr, want := range map[string]bool{"* * * * *": false, "0 * * * * *": false, "*/30 * * * * *": true, "@secondly": true} {
		cron, err := parseCron(expr)
		if err != nil {
			t.Fatal(err)
		}
		if cron.secondLevel != want {
			t.Errorf("%s: secondLevel %v", expr, cron.secondLevel)
		}
	}
}

func TestExpressionsThatCannotBeRead(t *testing.T) {
	for _, expr := range []string{"", "* * * *", "* * * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8", "*/0 * * * *", "5-1 * * * *", "a * * * *", "*-5 * * * *", "1,,2 * * * *", "* * * foo *", "@often"} {
		if _, err := parseCron(expr); err == nil {
			t.Errorf("%q was read", expr)
		}
	}
}
