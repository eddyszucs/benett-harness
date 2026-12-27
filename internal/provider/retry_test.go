package provider

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestIsRetryableStatus checks which HTTP statuses are transient.
func TestIsRetryableStatus(t *testing.T) {
	tests := []struct {
		status int
		want   bool
	}{
		{status: http.StatusBadRequest, want: false},
		{status: http.StatusUnauthorized, want: false},
		{status: http.StatusForbidden, want: false},
		{status: http.StatusNotFound, want: false},
		{status: http.StatusUnprocessableEntity, want: false},
		{status: http.StatusRequestTimeout, want: true},
		{status: http.StatusConflict, want: true},
		{status: http.StatusTooEarly, want: true},
		{status: http.StatusTooManyRequests, want: true},
		{status: http.StatusInternalServerError, want: true},
		{status: http.StatusBadGateway, want: true},
		{status: http.StatusServiceUnavailable, want: true},
		{status: http.StatusGatewayTimeout, want: true},
		{status: 599, want: true},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("status %d", tt.status), func(t *testing.T) {
			if got := IsRetryableStatus(tt.status); got != tt.want {
				t.Errorf("IsRetryableStatus(%d) = %v, want %v", tt.status, got, tt.want)
			}
		})
	}
}

// TestParseRetryAfter checks the two shapes of the Retry-After header.
func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		value  string
		want   time.Duration
		wantOK bool
	}{
		{name: "delta seconds", value: "3", want: 3 * time.Second, wantOK: true},
		{name: "delta seconds with spaces", value: " 7 ", want: 7 * time.Second, wantOK: true},
		{name: "zero is valid", value: "0", want: 0, wantOK: true},
		{name: "the largest exact duration", value: "9223372036", want: 9223372036 * time.Second, wantOK: true},
		{name: "delta seconds that would overflow the duration clamp", value: "10000000000", want: time.Duration(math.MaxInt64), wantOK: true},
		{name: "delta seconds beyond int64 clamp", value: "999999999999999999999", want: time.Duration(math.MaxInt64), wantOK: true},
		{name: "negative overflow is invalid", value: "-999999999999999999999", want: 0, wantOK: false},
		{name: "http date in the future", value: now.Add(90 * time.Second).Format(http.TimeFormat), want: 90 * time.Second, wantOK: true},
		{name: "http date in the past clamps to zero", value: now.Add(-time.Minute).Format(http.TimeFormat), want: 0, wantOK: true},
		{name: "negative is invalid", value: "-5", want: 0, wantOK: false},
		{name: "not a number or date", value: "soon", want: 0, wantOK: false},
		{name: "empty", value: "", want: 0, wantOK: false},
		{name: "only spaces", value: "   ", want: 0, wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseRetryAfter(tt.value, now)
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("ParseRetryAfter(%q) = (%v, %v), want (%v, %v)", tt.value, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// TestRetryPolicyDefaults checks the zero value of RetryPolicy.
func TestRetryPolicyDefaults(t *testing.T) {
	p := RetryPolicy{}.normalize()
	if p.MaxAttempts != DefaultMaxAttempts {
		t.Errorf("MaxAttempts = %d, want %d", p.MaxAttempts, DefaultMaxAttempts)
	}
	if p.BaseDelay != DefaultBaseDelay {
		t.Errorf("BaseDelay = %v, want %v", p.BaseDelay, DefaultBaseDelay)
	}
	if p.MaxDelay != DefaultMaxDelay {
		t.Errorf("MaxDelay = %v, want %v", p.MaxDelay, DefaultMaxDelay)
	}
	if p.MaxElapsed != DefaultMaxElapsed {
		t.Errorf("MaxElapsed = %v, want %v", p.MaxElapsed, DefaultMaxElapsed)
	}
	if p.RandFloat == nil {
		t.Error("RandFloat is nil, want the default generator")
	}
}

// TestRetryPolicyDelay checks the exponential backoff, the equal jitter,
// the cap and the Retry-After override.
func TestRetryPolicyDelay(t *testing.T) {
	const zero = 0.0
	const one = 1.0

	tests := []struct {
		name          string
		policy        RetryPolicy
		attempt       int
		retryAfter    time.Duration
		hasRetryAfter bool
		want          time.Duration
	}{
		{
			name:    "jitter low is half the base delay",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: time.Second, RandFloat: func() float64 { return zero }},
			attempt: 0,
			want:    50 * time.Millisecond,
		},
		{
			name:    "jitter high is the base delay",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: time.Second, RandFloat: func() float64 { return one }},
			attempt: 0,
			want:    100 * time.Millisecond,
		},
		{
			name:    "a NaN jitter clamps low",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: time.Second, RandFloat: func() float64 { return math.NaN() }},
			attempt: 0,
			want:    50 * time.Millisecond,
		},
		{
			name:    "the delay doubles per attempt",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: time.Second, RandFloat: func() float64 { return one }},
			attempt: 2,
			want:    400 * time.Millisecond,
		},
		{
			name:    "the delay is capped at the max delay",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 250 * time.Millisecond, RandFloat: func() float64 { return one }},
			attempt: 10,
			want:    250 * time.Millisecond,
		},
		{
			name:          "Retry-After wins over the backoff",
			policy:        RetryPolicy{BaseDelay: 10 * time.Second, MaxDelay: 30 * time.Second, RandFloat: func() float64 { return zero }},
			attempt:       0,
			retryAfter:    2 * time.Second,
			hasRetryAfter: true,
			want:          2 * time.Second,
		},
		{
			name:          "a present zero Retry-After means no delay",
			policy:        RetryPolicy{BaseDelay: 10 * time.Second, MaxDelay: 30 * time.Second, RandFloat: func() float64 { return one }},
			attempt:       0,
			retryAfter:    0,
			hasRetryAfter: true,
			want:          0,
		},
		{
			name:          "an absent Retry-After falls back to the backoff",
			policy:        RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: time.Second, RandFloat: func() float64 { return zero }},
			attempt:       0,
			retryAfter:    0,
			hasRetryAfter: false,
			want:          50 * time.Millisecond,
		},
		{
			name:          "Retry-After is clamped to the max delay",
			policy:        RetryPolicy{BaseDelay: time.Second, MaxDelay: 30 * time.Second, RandFloat: func() float64 { return zero }},
			attempt:       0,
			retryAfter:    5 * time.Minute,
			hasRetryAfter: true,
			want:          30 * time.Second,
		},
		{
			name:    "a random value below zero clamps low",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: time.Second, RandFloat: func() float64 { return -1 }},
			attempt: 0,
			want:    50 * time.Millisecond,
		},
		{
			name:    "a random value above one clamps high",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: time.Second, RandFloat: func() float64 { return 2 }},
			attempt: 0,
			want:    100 * time.Millisecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.policy.delayFor(tt.attempt, tt.retryAfter, tt.hasRetryAfter); got != tt.want {
				t.Errorf("delayFor(%d, %v, %v) = %v, want %v",
					tt.attempt, tt.retryAfter, tt.hasRetryAfter, got, tt.want)
			}
		})
	}
}

// TestHTTPStatusErrorKeepsTheLegacyText checks the shape of the error text
// callers and tests match on.
func TestHTTPStatusErrorKeepsTheLegacyText(t *testing.T) {
	err := &HTTPStatusError{Provider: "anthropic", Status: 500, Body: "overloaded"}
	if got, want := err.Error(), "anthropic: request failed (status 500): overloaded"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	empty := &HTTPStatusError{Provider: "openai", Status: 429}
	if got, want := empty.Error(), "openai: request failed (status 429): "; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// TestDoRetriesUntilSuccess checks the number of attempts of a retryable
// failure.
func TestDoRetriesUntilSuccess(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 5,
		BaseDelay:   time.Millisecond,
		MaxDelay:    time.Millisecond,
		MaxElapsed:  time.Second,
	}

	var calls atomic.Int64
	err := Do(context.Background(), policy, func(context.Context, func()) (bool, error) {
		if calls.Add(1) < 3 {
			return true, errors.New("transient")
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
}

// TestDoStopsOnANonRetryableError checks that a deterministic failure is
// not retried.
func TestDoStopsOnANonRetryableError(t *testing.T) {
	policy := RetryPolicy{MaxAttempts: 5, BaseDelay: time.Millisecond, MaxElapsed: time.Second}
	wantErr := errors.New("bad request")

	var calls atomic.Int64
	err := Do(context.Background(), policy, func(context.Context, func()) (bool, error) {
		calls.Add(1)
		return false, wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("Do = %v, want %v", err, wantErr)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

// TestDoStopsAtMaxAttempts checks that the attempt budget is respected and
// the last error is returned.
func TestDoStopsAtMaxAttempts(t *testing.T) {
	policy := RetryPolicy{MaxAttempts: 4, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond, MaxElapsed: time.Second}

	var calls atomic.Int64
	err := Do(context.Background(), policy, func(context.Context, func()) (bool, error) {
		n := calls.Add(1)
		return true, fmt.Errorf("failure %d", n)
	})
	if err == nil || !strings.Contains(err.Error(), "failure 4") {
		t.Errorf("Do = %v, want the last failure", err)
	}
	if got := calls.Load(); got != 4 {
		t.Errorf("attempts = %d, want 4", got)
	}
}

// TestDoDoesNotSleepAfterTheFinalAttempt checks that the loop does not
// compute and wait one more backoff delay after the last attempt failed.
func TestDoDoesNotSleepAfterTheFinalAttempt(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 3,
		BaseDelay:   300 * time.Millisecond,
		MaxDelay:    300 * time.Millisecond,
		MaxElapsed:  time.Minute,
		RandFloat:   func() float64 { return 0.5 },
	}

	var calls atomic.Int64
	start := time.Now()
	err := Do(context.Background(), policy, func(context.Context, func()) (bool, error) {
		calls.Add(1)
		return true, errors.New("still failing")
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Do returned no error")
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
	// Two jittered sleeps of 225ms are 450ms; the bug of a third sleep
	// after the final attempt would take 675ms.
	if elapsed >= 600*time.Millisecond {
		t.Errorf("elapsed = %v, want no backoff after the final attempt", elapsed)
	}
}

// TestDoReturnsPromptlyWithOneAttempt checks the one-attempt policy.
func TestDoReturnsPromptlyWithOneAttempt(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 1,
		BaseDelay:   5 * time.Second,
		MaxDelay:    5 * time.Second,
		MaxElapsed:  time.Minute,
	}

	var calls atomic.Int64
	start := time.Now()
	err := Do(context.Background(), policy, func(context.Context, func()) (bool, error) {
		calls.Add(1)
		return true, errors.New("still failing")
	})
	if err == nil {
		t.Fatal("Do returned no error")
	}
	if calls.Load() != 1 {
		t.Errorf("attempts = %d, want 1", calls.Load())
	}
	if elapsed := time.Since(start); elapsed >= 300*time.Millisecond {
		t.Errorf("elapsed = %v, want no sleep after the only attempt", elapsed)
	}
}

// TestDoHonorsRetryAfter checks that the hint of an HTTPStatusError sets
// the delay of the retry.
func TestDoHonorsRetryAfter(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 2,
		BaseDelay:   10 * time.Second,
		MaxDelay:    30 * time.Second,
		MaxElapsed:  time.Minute,
	}

	var calls atomic.Int64
	start := time.Now()
	err := Do(context.Background(), policy, func(context.Context, func()) (bool, error) {
		if calls.Add(1) == 1 {
			return true, &HTTPStatusError{Provider: "test", Status: 429, RetryAfter: 40 * time.Millisecond, HasRetryAfter: true}
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 35*time.Millisecond {
		t.Errorf("retried after %v, want the Retry-After hint of 40ms", elapsed)
	}
	if elapsed >= 2*time.Second {
		t.Errorf("retried after %v, want the Retry-After hint and not the base delay", elapsed)
	}
}

// TestDoHonorsAZeroRetryAfter checks that a present Retry-After of zero
// retries at once instead of waiting the base delay.
func TestDoHonorsAZeroRetryAfter(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 2,
		BaseDelay:   5 * time.Second,
		MaxDelay:    30 * time.Second,
		MaxElapsed:  time.Minute,
	}

	var calls atomic.Int64
	start := time.Now()
	err := Do(context.Background(), policy, func(context.Context, func()) (bool, error) {
		if calls.Add(1) == 1 {
			return true, &HTTPStatusError{
				Provider:      "test",
				Status:        http.StatusTooManyRequests,
				RetryAfter:    0,
				HasRetryAfter: true,
			}
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("elapsed = %v, want the zero Retry-After honored without the base delay", elapsed)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("attempts = %d, want 2", got)
	}
}

// TestDoStopsWhenTheElapsedBudgetIsSpent checks that a retry whose delay
// would pass the budget is not scheduled.
func TestDoStopsWhenTheElapsedBudgetIsSpent(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 5,
		BaseDelay:   5 * time.Second,
		MaxDelay:    5 * time.Second,
		MaxElapsed:  100 * time.Millisecond,
		RandFloat:   func() float64 { return 1 },
	}

	var calls atomic.Int64
	start := time.Now()
	err := Do(context.Background(), policy, func(context.Context, func()) (bool, error) {
		n := calls.Add(1)
		return true, fmt.Errorf("failure %d", n)
	})
	if err == nil || !strings.Contains(err.Error(), "failure 1") {
		t.Errorf("Do = %v, want the last failure", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1: the budget forbids the retry", got)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("Do took %v, want no backoff sleep", elapsed)
	}
}

// TestDoStopsWhenTheContextIsCancelledInTheBackoff checks that a canceled
// caller ends the retry loop during its pause.
func TestDoStopsWhenTheContextIsCancelledInTheBackoff(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 5,
		BaseDelay:   5 * time.Second,
		MaxDelay:    5 * time.Second,
		MaxElapsed:  time.Minute,
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	err := Do(ctx, policy, func(context.Context, func()) (bool, error) {
		return true, errors.New("transient")
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Do = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("Do took %v, want the backoff cut short", elapsed)
	}
}

// TestDoReturnsTheParentCancellationOverANonRetryableError checks that a
// canceled parent context ends the loop even when the attempt reported a
// deterministic error.
func TestDoReturnsTheParentCancellationOverANonRetryableError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	nonRetryable := errors.New("bad request")
	var calls atomic.Int64
	err := Do(ctx, RetryPolicy{
		MaxAttempts: 3,
		BaseDelay:   time.Millisecond,
		MaxDelay:    time.Millisecond,
		MaxElapsed:  time.Second,
	}, func(context.Context, func()) (bool, error) {
		calls.Add(1)
		cancel()
		return false, nonRetryable
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Do = %v, want context.Canceled", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

// TestDoCancelIdleCancelsTheAttemptWithTheIdleCause checks the watchdog
// plumbing: the attempt context is canceled with ErrStreamIdleTimeout and
// the loop may retry the attempt.
func TestDoCancelIdleCancelsTheAttemptWithTheIdleCause(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 2,
		BaseDelay:   time.Millisecond,
		MaxDelay:    time.Millisecond,
		MaxElapsed:  time.Second,
	}

	var calls atomic.Int64
	err := Do(context.Background(), policy, func(attemptCtx context.Context, cancelIdle func()) (bool, error) {
		if calls.Add(1) == 1 {
			cancelIdle()
			<-attemptCtx.Done()
			if cause := context.Cause(attemptCtx); !errors.Is(cause, ErrStreamIdleTimeout) {
				t.Errorf("cause = %v, want ErrStreamIdleTimeout", cause)
			}
			return true, fmt.Errorf("test: %w", ErrStreamIdleTimeout)
		}
		if attemptCtx.Err() != nil {
			t.Error("the second attempt inherited the canceled context")
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("attempts = %d, want 2", got)
	}
}
