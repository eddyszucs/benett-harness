package provider

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultMaxAttempts is the number of attempts a request makes before
	// the last failure is reported.
	DefaultMaxAttempts = 5

	// DefaultBaseDelay is the delay before the second attempt; every
	// further attempt doubles it, up to DefaultMaxDelay.
	DefaultBaseDelay = 500 * time.Millisecond

	// DefaultMaxDelay caps one backoff delay and a Retry-After hint.
	DefaultMaxDelay = 30 * time.Second

	// DefaultMaxElapsed is the wall-clock elapsed budget of one request,
	// measured from the first attempt and including the time the attempts
	// took. It is checked before sleeping, so a single in-flight attempt
	// may exceed it; a retry whose delay would push the request past it is
	// not scheduled.
	DefaultMaxElapsed = 180 * time.Second

	// DefaultStreamIdleTimeout is how long a stream may stay silent (while
	// waiting for the headers and between two SSE lines) before the
	// attempt is aborted.
	DefaultStreamIdleTimeout = 120 * time.Second
)

// RetryPolicy describes how a failed request is retried.
//
// The zero value is usable: normalize applies the defaults. The providers
// fill one from the Default* constants so a test can shorten a single field
// without touching the others.
type RetryPolicy struct {
	// MaxAttempts is the total number of attempts, including the first.
	MaxAttempts int

	// BaseDelay is the delay before the second attempt; every further
	// attempt doubles it up to MaxDelay.
	BaseDelay time.Duration

	// MaxDelay caps one backoff delay and a Retry-After hint.
	MaxDelay time.Duration

	// MaxElapsed is the wall-clock elapsed budget of one request,
	// measured from the start of the first attempt and including the
	// duration of the attempts. It is checked before sleeping: a single
	// in-flight attempt may exceed it, and a retry whose delay would push
	// the request past it is not scheduled.
	MaxElapsed time.Duration

	// RandFloat returns a number in [0, 1] for the jitter. Nil means
	// math/rand.Float64, whose top-level function is safe for concurrent
	// use.
	RandFloat func() float64
}

// normalize returns the policy with zero fields replaced by their defaults.
func (p RetryPolicy) normalize() RetryPolicy {
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = DefaultMaxAttempts
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = DefaultBaseDelay
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = DefaultMaxDelay
	}
	if p.MaxElapsed <= 0 {
		p.MaxElapsed = DefaultMaxElapsed
	}
	if p.BaseDelay > p.MaxDelay {
		p.BaseDelay = p.MaxDelay
	}
	if p.RandFloat == nil {
		p.RandFloat = rand.Float64
	}
	return p
}

// delayFor returns the pause after the attempt that just failed.
//
// attempt is the 0-based index of the failed attempt. A present Retry-After
// hint wins over the exponential backoff, clamped to MaxDelay; a present
// zero (a zero delta or a past HTTP-date) means an immediate retry. Without
// a hint the delay is BaseDelay<<attempt capped at MaxDelay, with equal
// jitter: half of it is fixed and the other half is scaled by RandFloat.
func (p RetryPolicy) delayFor(attempt int, retryAfter time.Duration, hasRetryAfter bool) time.Duration {
	p = p.normalize()
	if hasRetryAfter {
		if retryAfter < 0 {
			return 0
		}
		if retryAfter > p.MaxDelay {
			return p.MaxDelay
		}
		return retryAfter
	}

	exp := p.BaseDelay
	for i := 0; i < attempt && exp < p.MaxDelay; i++ {
		if exp > p.MaxDelay/2 {
			exp = p.MaxDelay
			break
		}
		exp *= 2
	}
	if exp > p.MaxDelay {
		exp = p.MaxDelay
	}

	half := exp / 2
	r := p.RandFloat()
	switch {
	case math.IsNaN(r) || r < 0:
		r = 0
	case r > 1:
		r = 1
	}
	return half + time.Duration(float64(half)*r)
}

// HTTPStatusError is a failed HTTP response of a provider.
//
// The text keeps the legacy shape "<provider>: request failed (status N):
// <body>" so a caller matching on it keeps working. Body is the snippet the
// client already truncated and redacted.
type HTTPStatusError struct {
	Provider   string
	Status     int
	RetryAfter time.Duration

	// HasRetryAfter reports that the response carried a valid Retry-After
	// header. RetryAfter alone cannot distinguish an absent header from a
	// present zero (a zero delta or a past HTTP-date), which asks for an
	// immediate retry.
	HasRetryAfter bool

	Body string
}

// Error implements error.
func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("%s: request failed (status %d): %s", e.Provider, e.Status, e.Body)
}

// IsRetryableStatus reports whether an HTTP status is a transient failure
// worth another attempt.
func IsRetryableStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusConflict, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return status >= 500
}

// ParseRetryAfter parses the value of a Retry-After header.
//
// The value is either delta-seconds (a non-negative integer) or an HTTP-date
// converted to the wait from now; a date in the past clamps to zero. A delta
// that would overflow a time.Duration clamps to the largest duration, so a
// huge hint still reaches delayFor and is capped by MaxDelay. An empty or
// invalid value is reported as not present.
func ParseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	s := strings.TrimSpace(v)
	if s == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil {
		if secs < 0 {
			return 0, false
		}
		if secs > math.MaxInt64/int64(time.Second) {
			return time.Duration(math.MaxInt64), true
		}
		return time.Duration(secs) * time.Second, true
	} else {
		var numErr *strconv.NumError
		if errors.As(err, &numErr) && errors.Is(numErr.Err, strconv.ErrRange) {
			if strings.HasPrefix(s, "-") {
				return 0, false
			}
			return time.Duration(math.MaxInt64), true
		}
	}
	when, err := http.ParseTime(s)
	if err != nil {
		return 0, false
	}
	wait := when.Sub(now)
	if wait < 0 {
		wait = 0
	}
	return wait, true
}

// ErrStreamIdleTimeout marks a stream attempt aborted because the provider
// stayed silent longer than the stream idle timeout.
var ErrStreamIdleTimeout = errors.New("stream idle timeout")

// Do runs attempt until it succeeds, returns a non-retryable failure, or the
// policy runs out of attempts or delay budget.
//
// attempt receives a context for that attempt alone, canceled with
// ErrStreamIdleTimeout when cancelIdle is called (the idle watchdog of a
// stream), and reports whether its error may be retried. The Retry-After
// hint of an HTTPStatusError is honored as the delay of that retry. A
// canceled parent context ends the loop with the context error.
func Do(ctx context.Context, policy RetryPolicy, attempt func(attemptCtx context.Context, cancelIdle func()) (retryable bool, err error)) error {
	p := policy.normalize()
	start := time.Now()

	var lastErr error
	for i := 0; i < p.MaxAttempts; i++ {
		retryable, err := func() (bool, error) {
			attemptCtx, cancelCause := context.WithCancelCause(ctx)
			defer cancelCause(context.Canceled)
			cancelIdle := func() { cancelCause(ErrStreamIdleTimeout) }
			return attempt(attemptCtx, cancelIdle)
		}()
		if err == nil {
			return nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retryable {
			return err
		}
		if i == p.MaxAttempts-1 {
			return lastErr
		}

		var (
			retryAfter    time.Duration
			hasRetryAfter bool
		)
		var statusErr *HTTPStatusError
		if errors.As(err, &statusErr) {
			retryAfter = statusErr.RetryAfter
			hasRetryAfter = statusErr.HasRetryAfter
		}
		delay := p.delayFor(i, retryAfter, hasRetryAfter)
		if time.Since(start)+delay > p.MaxElapsed {
			return lastErr
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return lastErr
}
