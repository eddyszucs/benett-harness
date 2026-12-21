// The cron parser of the scheduler.
//
// A scheduled loop may be given a classic five-field cron expression: minute
// hour day-of-month month day-of-week. Names ("MON"), macros ("@daily") and
// seconds are not supported: five numeric fields are the whole language, and
// a user who needs a name can write the number.
//
// Each field is a comma list of `*`, `*/n`, `a`, `a-b` or `a-b/n`. The first
// field runs 0-59, the second 0-23, the third 1-31, the fourth 1-12 and the
// fifth 0-6 with 0 on Sunday; 7 is accepted as Sunday too.
//
// Day-of-month and day-of-week follow the standard OR rule: when both are
// restricted (neither is `*`) a day matches when either field matches. When
// only one of the two is restricted it decides alone. That is the rule of
// the cron daemon, and a parser that ANDed the two would fire a monthly
// report on a weekday only.
//
// The parser is pure: it reads an expression and touches nothing.
// NextCron searches minute by minute, skipping whole days and months that
// cannot match, and gives up after five years: an expression such as
// "0 0 31 2 *" (30 February) matches nothing and is an error, not a job
// that waits forever.

package agent

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// cronSpec is a parsed cron expression.
type cronSpec struct {
	minute map[int]bool
	hour   map[int]bool
	dom    map[int]bool
	month  map[int]bool
	dow    map[int]bool

	// domWild and dowWild report that the field was the unrestricted "*",
	// which is what decides whether day-of-month and day-of-week are ANDed
	// or ORed.
	domWild bool
	dowWild bool
}

// ValidateCron reports whether expr is a five-field cron expression this
// parser accepts. The error names the field that is wrong.
func ValidateCron(expr string) error {
	_, err := parseCron(expr)
	return err
}

// parseCron parses a five-field cron expression.
func parseCron(expr string) (*cronSpec, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf(
			"cron %q: want 5 fields (minute hour day-of-month month day-of-week), got %d",
			expr, len(fields))
	}

	minute, _, err := parseCronField("minute", fields[0], 0, 59)
	if err != nil {
		return nil, err
	}
	hour, _, err := parseCronField("hour", fields[1], 0, 23)
	if err != nil {
		return nil, err
	}
	dom, domWild, err := parseCronField("day-of-month", fields[2], 1, 31)
	if err != nil {
		return nil, err
	}
	month, _, err := parseCronField("month", fields[3], 1, 12)
	if err != nil {
		return nil, err
	}
	dow, dowWild, err := parseCronField("day-of-week", fields[4], 0, 7)
	if err != nil {
		return nil, err
	}
	if dow[7] {
		dow[0] = true
		delete(dow, 7)
	}

	return &cronSpec{
		minute:  minute,
		hour:    hour,
		dom:     dom,
		month:   month,
		dow:     dow,
		domWild: domWild,
		dowWild: dowWild,
	}, nil
}

// parseCronField parses one field of a cron expression and returns the set
// of values it names, plus whether the field was the unrestricted `*`.
func parseCronField(name, text string, min, max int) (map[int]bool, bool, error) {
	if text == "" {
		return nil, false, fmt.Errorf("cron: the %s field is empty", name)
	}

	values := map[int]bool{}
	for _, item := range strings.Split(text, ",") {
		if item == "" {
			return nil, false, fmt.Errorf("cron: the %s field %q has an empty list item", name, text)
		}

		base := item
		step := 1
		hasStep := false
		if idx := strings.Index(item, "/"); idx >= 0 {
			base = item[:idx]
			stepText := item[idx+1:]
			n, err := strconv.Atoi(stepText)
			if err != nil || n <= 0 {
				return nil, false, fmt.Errorf(
					"cron: the %s field %q: the step %q must be a positive integer", name, text, stepText)
			}
			step = n
			hasStep = true
		}

		var lo, hi int
		switch {
		case base == "*":
			lo, hi = min, max
		case strings.Contains(base, "-"):
			parts := strings.SplitN(base, "-", 2)
			a, err := strconv.Atoi(parts[0])
			if err != nil {
				return nil, false, fmt.Errorf(
					"cron: the %s field %q: %q is not a number", name, text, parts[0])
			}
			b, err := strconv.Atoi(parts[1])
			if err != nil {
				return nil, false, fmt.Errorf(
					"cron: the %s field %q: %q is not a number", name, text, parts[1])
			}
			if a < min || a > max || b < min || b > max || a > b {
				return nil, false, fmt.Errorf(
					"cron: the %s field %q: the range %q is outside %d-%d", name, text, base, min, max)
			}
			lo, hi = a, b
		default:
			n, err := strconv.Atoi(base)
			if err != nil {
				return nil, false, fmt.Errorf(
					"cron: the %s field %q: %q is not a number, a range or *", name, text, base)
			}
			if n < min || n > max {
				return nil, false, fmt.Errorf(
					"cron: the %s field %q: the value %d is outside %d-%d", name, text, n, min, max)
			}
			lo, hi = n, n
			if hasStep {
				// "a/n" means every n starting at a, the way the cron
				// daemon reads it.
				hi = max
			}
		}

		for v := lo; v <= hi; v += step {
			values[v] = true
		}
	}

	return values, text == "*", nil
}

// dayMatches reports whether the day of t matches the day fields.
func (s *cronSpec) dayMatches(t time.Time) bool {
	if s.domWild && s.dowWild {
		return true
	}
	domMatch := s.dom[t.Day()]
	dowMatch := s.dow[int(t.Weekday())]
	if s.domWild {
		return dowMatch
	}
	if s.dowWild {
		return domMatch
	}
	// Both restricted: the standard OR rule.
	return domMatch || dowMatch
}

// NextCron returns the first time strictly after `after` that matches the
// cron expression, at minute granularity in the location of `after`.
//
// An expression that matches nothing in the next five years is an error:
// a job that can never fire must be refused when it is created, not kept
// alive forever.
func NextCron(expr string, after time.Time) (time.Time, error) {
	spec, err := parseCron(expr)
	if err != nil {
		return time.Time{}, err
	}

	loc := after.Location()
	t := time.Date(after.Year(), after.Month(), after.Day(),
		after.Hour(), after.Minute(), 0, 0, loc).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)

	for !t.After(limit) {
		if !spec.month[int(t.Month())] {
			t = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, 1, 0)
			continue
		}
		if !spec.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
			continue
		}
		if !spec.hour[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, loc).Add(time.Hour)
			continue
		}
		if !spec.minute[t.Minute()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, loc).Add(time.Minute)
			continue
		}
		return t, nil
	}

	return time.Time{}, fmt.Errorf("cron %q: no matching time in the next 5 years", expr)
}
