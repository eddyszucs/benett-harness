package agent

import (
	"strings"
	"testing"
	"time"
)

// TestNextCron checks the next matching minute of a cron expression.
func TestNextCron(t *testing.T) {
	utc := func(s string) time.Time {
		t.Helper()
		parsed, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatalf("parse %q: %v", s, err)
		}
		return parsed
	}

	cases := []struct {
		name  string
		expr  string
		after string
		want  string
	}{
		{
			name:  "every fifteen minutes",
			expr:  "*/15 * * * *",
			after: "2026-01-01T10:07:30Z",
			want:  "2026-01-01T10:15:00Z",
		},
		{
			name:  "the next minute when already on a slot",
			expr:  "* * * * *",
			after: "2026-01-01T10:07:00Z",
			want:  "2026-01-01T10:08:00Z",
		},
		{
			name:  "a list of hours",
			expr:  "0 9,17 * * *",
			after: "2026-01-01T10:00:00Z",
			want:  "2026-01-01T17:00:00Z",
		},
		{
			name:  "a range of minutes",
			expr:  "5-10 * * * *",
			after: "2026-01-01T10:10:00Z",
			want:  "2026-01-01T11:05:00Z",
		},
		{
			name:  "a step on a range of hours",
			expr:  "0 8-10/2 * * *",
			after: "2026-01-01T09:30:00Z",
			want:  "2026-01-01T10:00:00Z",
		},
		{
			name:  "day of month only",
			expr:  "0 9 15 * *",
			after: "2026-01-01T00:00:00Z",
			want:  "2026-01-15T09:00:00Z",
		},
		{
			name:  "day of week only",
			expr:  "0 9 * * 0",
			after: "2026-01-01T00:00:00Z",
			want:  "2026-01-04T09:00:00Z",
		},
		{
			name:  "seven is Sunday too",
			expr:  "0 9 * * 7",
			after: "2026-01-01T00:00:00Z",
			want:  "2026-01-04T09:00:00Z",
		},
		{
			// Both fields restricted: the standard OR rule fires on
			// either. Monday the 5th comes before the 15th.
			name:  "day of month or day of week",
			expr:  "0 9 15 * 1",
			after: "2026-01-01T00:00:00Z",
			want:  "2026-01-05T09:00:00Z",
		},
		{
			name:  "the next Monday when the fifteenth is later",
			expr:  "0 9 15 * 1",
			after: "2026-01-06T00:00:00Z",
			want:  "2026-01-12T09:00:00Z", // Monday the 12th comes before the 15th
		},
		{
			name:  "the next leap day",
			expr:  "0 0 29 2 *",
			after: "2026-03-01T00:00:00Z",
			want:  "2028-02-29T00:00:00Z",
		},
		{
			name:  "a month jump",
			expr:  "0 0 1 3 *",
			after: "2026-01-02T00:00:00Z",
			want:  "2026-03-01T00:00:00Z",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NextCron(tc.expr, utc(tc.after))
			if err != nil {
				t.Fatalf("NextCron(%q): %v", tc.expr, err)
			}
			if want := utc(tc.want); !got.Equal(want) {
				t.Errorf("next = %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
			}
		})
	}
}

// TestNextCronNamesTheBadField checks that an invalid expression is refused
// with the name of the field at fault.
func TestNextCronNamesTheBadField(t *testing.T) {
	after := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		expr string
		want string
	}{
		{name: "minute out of range", expr: "60 * * * *", want: "minute"},
		{name: "hour out of range", expr: "* 24 * * *", want: "hour"},
		{name: "day of month zero", expr: "* * 0 * *", want: "day-of-month"},
		{name: "day of month too large", expr: "* * 32 * *", want: "day-of-month"},
		{name: "month out of range", expr: "* * * 13 *", want: "month"},
		{name: "day of week out of range", expr: "* * * * 8", want: "day-of-week"},
		{name: "minute is not a number", expr: "abc * * * *", want: "minute"},
		{name: "hour range is reversed", expr: "* 10-8 * * *", want: "hour"},
		{name: "zero step", expr: "*/0 * * * *", want: "step"},
		{name: "empty list item", expr: "1,,2 * * * *", want: "minute"},
		{name: "too few fields", expr: "* * * *", want: "5 fields"},
		{name: "too many fields", expr: "* * * * * *", want: "5 fields"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NextCron(tc.expr, after)
			if err == nil {
				t.Fatalf("NextCron(%q) was accepted", tc.expr)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error %q does not name %q", err, tc.want)
			}
		})
	}
}

// TestNextCronRefusesAnExpressionThatNeverMatches checks the five-year
// search bound.
func TestNextCronRefusesAnExpressionThatNeverMatches(t *testing.T) {
	after := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	_, err := NextCron("0 0 31 2 *", after)
	if err == nil {
		t.Fatal("30 February was accepted")
	}
	if !strings.Contains(err.Error(), "no matching time") {
		t.Errorf("the error %q does not say that nothing matched", err)
	}
}

// TestValidateCron checks the validator the tools and the scheduler share.
func TestValidateCron(t *testing.T) {
	if err := ValidateCron("0 9 * * 1-5"); err != nil {
		t.Errorf("ValidateCron refused a valid expression: %v", err)
	}
	if err := ValidateCron("0 9 * *"); err == nil {
		t.Error("ValidateCron accepted an expression of four fields")
	}
}
