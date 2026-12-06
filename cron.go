package bridge

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron expressions, and whether one is due in a given minute.
//
// Five fields (minute, hour, day of month, month, day of week) or six, with
// seconds first. Each field takes *, numbers, ranges (1-5), steps (*/15,
// 5/15, 1-30/5) and lists of these; months and days take names (jan, mon),
// and Sunday is 0 or 7. The shorthands @yearly, @annually, @monthly,
// @weekly, @daily, @midnight, @hourly, @minutely, @secondly, @weekdays and
// @weekends are read too.
//
// When both day fields are restricted, a day matching either one is due, as
// in classic cron. A day field is restricted when it leaves out some value:
// *, */1 and 1-31 are all open.
//
// Due-ness is decided from the minute alone, in the entry's time zone: the
// minute's local fields must match. The seconds field takes no part; an
// expression matching more than one second of a minute is "second-level"
// and runs once a minute here.

type cron struct {
	minutes, hours, days, months, weekdays valueSet
	daysRestricted, weekdaysRestricted     bool
	secondLevel                            bool
}

// valueSet is the values a field matches, one bit each.
type valueSet uint64

func (s valueSet) has(n int) bool { return s&(1<<uint(n)) != 0 }

func (s valueSet) size() int {
	n := 0
	for ; s != 0; s &= s - 1 {
		n++
	}
	return n
}

// expandShorthand is the five or six fields a shorthand stands for, or the
// expression itself.
func expandShorthand(expression string) string {
	switch strings.ToLower(expression) {
	case "@yearly", "@annually":
		return "0 0 1 1 *"
	case "@monthly":
		return "0 0 1 * *"
	case "@weekly":
		return "0 0 * * 0"
	case "@daily", "@midnight":
		return "0 0 * * *"
	case "@hourly":
		return "0 * * * *"
	case "@minutely":
		return "* * * * *"
	case "@secondly":
		return "* * * * * *"
	case "@weekdays":
		return "0 0 * * 1-5"
	case "@weekends":
		return "0 0 * * 0,6"
	}
	return expression
}

// The names a month or day field takes, three letters each, in order.
const (
	monthNames   = "janfebmaraprmayjunjulaugsepoctnovdec"
	weekdayNames = "sunmontuewedthufrisat"
)

func parseCron(expression string) (cron, error) {
	fields := strings.Fields(expandShorthand(strings.TrimSpace(expression)))
	if len(fields) != 5 && len(fields) != 6 {
		return cron{}, fmt.Errorf("%q is not a cron expression: it needs 5 fields, or 6 with seconds first", expression)
	}
	if len(fields) == 5 {
		fields = append([]string{"0"}, fields...)
	}

	var c cron
	var err error
	field := func(text string, low, high int, names string, nameBase int) valueSet {
		if err != nil {
			return 0
		}
		var s valueSet
		s, err = parseField(text, low, high, names, nameBase, expression)
		return s
	}
	seconds := field(fields[0], 0, 59, "", 0)
	c.minutes = field(fields[1], 0, 59, "", 0)
	c.hours = field(fields[2], 0, 23, "", 0)
	c.days = field(fields[3], 1, 31, "", 0)
	c.months = field(fields[4], 1, 12, monthNames, 1)
	c.weekdays = field(fields[5], 0, 7, weekdayNames, 0)
	if err != nil {
		return cron{}, err
	}
	if c.weekdays.has(7) {
		c.weekdays = c.weekdays&^(1<<7) | 1
	}
	c.daysRestricted = c.days.size() < 31
	c.weekdaysRestricted = c.weekdays.size() < 7
	c.secondLevel = seconds.size() > 1
	return c, nil
}

// due reports whether the cron is due in the minute t falls in, read in loc.
func (c cron) due(t time.Time, loc *time.Location) bool {
	local := t.In(loc)
	if !c.minutes.has(local.Minute()) || !c.hours.has(local.Hour()) || !c.months.has(int(local.Month())) {
		return false
	}
	day := c.days.has(local.Day())
	weekday := c.weekdays.has(int(local.Weekday()))
	if c.daysRestricted && c.weekdaysRestricted {
		return day || weekday
	}
	return day && weekday
}

// parseField reads one field: a comma-separated list of parts, each `*` or
// `?`, a value, or a range `a-b`, with an optional step `/n`.
func parseField(field string, low, high int, names string, nameBase int, expression string) (valueSet, error) {
	fail := func(why string) error {
		return fmt.Errorf("%q is not a cron expression: %s", expression, why)
	}
	value := func(text string) (int, error) {
		if len(text) == 3 {
			for i := 0; i+3 <= len(names); i += 3 {
				if strings.EqualFold(text, names[i:i+3]) {
					return i/3 + nameBase, nil
				}
			}
		}
		if !allDigits(text) {
			return 0, fail(fmt.Sprintf("%q is not a number", text))
		}
		n, err := strconv.Atoi(text)
		if err != nil {
			return 0, fail(fmt.Sprintf("%q is not a number", text))
		}
		return n, nil
	}

	var s valueSet
	for _, part := range strings.Split(field, ",") {
		base, step, hasStep := strings.Cut(part, "/")
		start, end, hasEnd := strings.Cut(base, "-")
		if start == "" || (hasEnd && end == "") || (hasStep && !allDigits(step)) {
			return 0, fail(fmt.Sprintf("%q cannot be read", part))
		}
		var from, to int
		if start == "*" || start == "?" {
			if hasEnd {
				return 0, fail(fmt.Sprintf("%q cannot be read", part))
			}
			from, to = low, high
		} else {
			var err error
			if from, err = value(start); err != nil {
				return 0, err
			}
			switch {
			case hasEnd:
				if to, err = value(end); err != nil {
					return 0, err
				}
			case hasStep:
				to = high
			default:
				to = from
			}
		}
		every := 1
		if hasStep {
			every, _ = strconv.Atoi(step)
			if every == 0 {
				return 0, fail(fmt.Sprintf("%q has a step of zero", part))
			}
		}
		if from < low || to > high || from > to {
			return 0, fail(fmt.Sprintf("%q is outside %d-%d", part, low, high))
		}
		for n := from; n <= to; n += every {
			s |= 1 << uint(n)
		}
	}
	return s, nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
