package anthropic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// waitForServerCancel drains the request body and waits until the server
// notices the client disconnect. The timeout keeps a broken test from
// hanging the close of the test server.
func waitForServerCancel(r *http.Request) bool {
	_, _ = io.Copy(io.Discard, r.Body)
	select {
	case <-r.Context().Done():
		return true
	case <-time.After(2 * time.Second):
		return false
	}
}

// writeAnthropicSSE writes a complete minimal event stream carrying text.
func writeAnthropicSSE(w http.ResponseWriter, text string) {
	w.Header().Set("content-type", "text/event-stream")
	fmt.Fprintln(w, `data: {"type":"message_start","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":10,"output_tokens":0}}}`)
	fmt.Fprintln(w, "")
	fmt.Fprintf(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":%q}}\n\n", text)
	fmt.Fprintln(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`)
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, `data: {"type":"message_stop"}`)
	fmt.Fprintln(w, "")
}

// TestCompleteRetriesTransientStatuses checks every transient status is
// retried and a success on the second attempt is returned.
func TestCompleteRetriesTransientStatuses(t *testing.T) {
	statuses := []int{
		http.StatusRequestTimeout,
		http.StatusConflict,
		http.StatusTooEarly,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout,
	}

	for _, status := range statuses {
		t.Run(fmt.Sprintf("status %d", status), func(t *testing.T) {
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.WriteHeader(status)
					fmt.Fprint(w, "try again")
					return
				}
				w.Header().Set("content-type", "application/json")
				fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"recovered"}],"stop_reason":"end_turn"}`)
			}))
			defer srv.Close()

			client := testClient("secret-key", srv.URL)
			resp, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if resp.Text() != "recovered" {
				t.Errorf("text = %q, want recovered", resp.Text())
			}
			if got := int(calls.Load()); got != 2 {
				t.Errorf("server was called %d times, want 2", got)
			}
		})
	}
}

// TestCompleteHonorsRetryAfter checks that the Retry-After header sets the
// pause before the retry.
func TestCompleteHonorsRetryAfter(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, "slow down")
			return
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"recovered"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	start := time.Now()
	resp, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Text() != "recovered" {
		t.Errorf("text = %q, want recovered", resp.Text())
	}
	if elapsed < 900*time.Millisecond || elapsed >= 3*time.Second {
		t.Errorf("elapsed = %v, want the 1s Retry-After wait", elapsed)
	}
	if got := int(calls.Load()); got != 2 {
		t.Errorf("server was called %d times, want 2", got)
	}
}

// TestCompleteHonorsAZeroRetryAfter checks that a Retry-After header that
// asks for no wait is honored as an immediate retry instead of falling back
// to the exponential backoff.
func TestCompleteHonorsAZeroRetryAfter(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name   string
		header string
	}{
		{name: "delta seconds zero", header: "0"},
		{name: "a past HTTP date", header: now.Add(-time.Hour).UTC().Format(http.TimeFormat)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("Retry-After", tt.header)
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, "slow down")
					return
				}
				w.Header().Set("content-type", "application/json")
				fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"recovered"}],"stop_reason":"end_turn"}`)
			}))
			defer srv.Close()

			client := testClient("secret-key", srv.URL)
			client.RetryPolicy.BaseDelay = 5 * time.Second
			client.RetryPolicy.MaxDelay = 30 * time.Second
			start := time.Now()
			resp, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if resp.Text() != "recovered" {
				t.Errorf("text = %q, want recovered", resp.Text())
			}
			if elapsed >= time.Second {
				t.Errorf("elapsed = %v, want the zero Retry-After honored without the base delay", elapsed)
			}
			if got := int(calls.Load()); got != 2 {
				t.Errorf("server was called %d times, want 2", got)
			}
		})
	}
}

// TestCompleteDoesNotRetry400WithRetryAfter checks that a client error
// stays a single call even with a Retry-After header.
func TestCompleteDoesNotRetry400WithRetryAfter(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, "bad request")
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	start := time.Now()
	_, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "status 400") {
		t.Fatalf("error = %v, want status 400", err)
	}
	if elapsed >= 500*time.Millisecond {
		t.Errorf("elapsed = %v, want no retry pause", elapsed)
	}
	if got := int(calls.Load()); got != 1 {
		t.Errorf("server was called %d times, want 1", got)
	}
}

// TestCompleteRetriesTwoFailuresThenSucceeds checks the attempt count of
// two transient failures followed by a success.
func TestCompleteRetriesTwoFailuresThenSucceeds(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "overloaded")
			return
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"recovered"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	resp, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Text() != "recovered" {
		t.Errorf("text = %q, want recovered", resp.Text())
	}
	if got := int(calls.Load()); got != 3 {
		t.Errorf("server was called %d times, want 3", got)
	}
}

// TestCompleteRetriesTransportFailuresThenSucceeds checks that two broken
// connections are retried before the success.
func TestCompleteRetriesTransportFailuresThenSucceeds(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Error("the server cannot take the connection over")
				return
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Errorf("take the connection over: %v", err)
				return
			}
			conn.Close()
			return
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"recovered"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	resp, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Text() != "recovered" {
		t.Errorf("text = %q, want recovered", resp.Text())
	}
	if got := int(calls.Load()); got != 3 {
		t.Errorf("server was called %d times, want 3", got)
	}
}

// TestCompleteRetriesAMidBodyTransportFailure checks that a 200 response
// whose body breaks while it is read is retried, unlike a body that decodes
// to invalid JSON.
func TestCompleteRetriesAMidBodyTransportFailure(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("content-type", "application/json")
			w.Header().Set("content-length", "200")
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"re`)
			w.(http.Flusher).Flush()
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Error("the server cannot take the connection over")
				return
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Errorf("take the connection over: %v", err)
				return
			}
			conn.Close()
			return
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"recovered"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	resp, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Text() != "recovered" {
		t.Errorf("text = %q, want recovered", resp.Text())
	}
	if got := int(calls.Load()); got != 2 {
		t.Errorf("server was called %d times, want 2", got)
	}
}

// TestCompleteExhaustsTheAttemptBudget checks the error after the last
// attempt: it names the status and the redacted snippet.
func TestCompleteExhaustsTheAttemptBudget(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, "upstream is down, key=super-secret-key")
	}))
	defer srv.Close()

	client := testClient("super-secret-key", srv.URL)
	_, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error")
	}
	if !strings.Contains(err.Error(), "status 502") {
		t.Errorf("error = %q, want status 502", err)
	}
	if !strings.Contains(err.Error(), "upstream is down") {
		t.Errorf("error = %q, want the snippet of the body", err)
	}
	if strings.Contains(err.Error(), "super-secret-key") {
		t.Errorf("error leaks the api key: %q", err)
	}
	var statusErr *provider.HTTPStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("error = %T, want *provider.HTTPStatusError", err)
	}
	if statusErr.Status != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", statusErr.Status)
	}
	if got := int(calls.Load()); got != provider.DefaultMaxAttempts {
		t.Errorf("server was called %d times, want %d", got, provider.DefaultMaxAttempts)
	}
}

// TestCompleteStopsTheBackoffWhenCancelled checks that a canceled session
// ends the pause before the retry.
func TestCompleteStopsTheBackoffWhenCancelled(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, "overloaded")
	}))
	defer srv.Close()

	client := New("secret-key", srv.URL)
	client.RetryPolicy = provider.RetryPolicy{
		MaxAttempts: provider.DefaultMaxAttempts,
		BaseDelay:   5 * time.Second,
		MaxDelay:    5 * time.Second,
		MaxElapsed:  provider.DefaultMaxElapsed,
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err := client.Complete(ctx, provider.Request{Model: "claude-sonnet-4-5"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("elapsed = %v, want the backoff cut short", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("server was called %d times, want 1", got)
	}
}

// TestStreamRetriesTransientStatusBeforeEmission checks that a refused
// stream is retried and the success reaches the sink exactly once.
func TestStreamRetriesTransientStatusBeforeEmission(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("status %d", status), func(t *testing.T) {
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.WriteHeader(status)
					fmt.Fprint(w, "busy")
					return
				}
				writeAnthropicSSE(w, "recovered")
			}))
			defer srv.Close()

			sink := &recordingSink{}
			client := testClient("secret-key", srv.URL)
			resp, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			if resp.Text() != "recovered" {
				t.Errorf("text = %q, want recovered", resp.Text())
			}
			want := []string{"text:recovered", "usage:10/2"}
			got := sink.snapshot()
			if len(got) != len(want) {
				t.Fatalf("sink events = %v, want %v", got, want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Errorf("event %d = %q, want %q", i, got[i], want[i])
				}
			}
			if got := int(calls.Load()); got != 2 {
				t.Errorf("server was called %d times, want 2", got)
			}
		})
	}
}

// TestStreamRetriesDropBeforeFirstEvent checks that a stream cut before
// any event reached the sink is retried.
func TestStreamRetriesDropBeforeFirstEvent(t *testing.T) {
	tests := []struct {
		name  string
		first func(t *testing.T, w http.ResponseWriter, r *http.Request)
	}{
		{
			name: "an empty 200 body",
			first: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				w.Header().Set("content-type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
			},
		},
		{
			name: "a connection that drops before an event",
			first: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				w.Header().Set("content-type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				hijacker, ok := w.(http.Hijacker)
				if !ok {
					t.Error("the server cannot take the connection over")
					return
				}
				conn, _, err := hijacker.Hijack()
				if err != nil {
					t.Errorf("take the connection over: %v", err)
					return
				}
				conn.Close()
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					tt.first(t, w, r)
					return
				}
				writeAnthropicSSE(w, "recovered")
			}))
			defer srv.Close()

			sink := &recordingSink{}
			client := testClient("secret-key", srv.URL)
			resp, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			if resp.Text() != "recovered" {
				t.Errorf("text = %q, want recovered", resp.Text())
			}
			if got := len(sink.snapshot()); got != 2 {
				t.Errorf("sink events = %v, want the text and the usage once", sink.snapshot())
			}
			if got := int(calls.Load()); got != 2 {
				t.Errorf("server was called %d times, want 2", got)
			}
		})
	}
}

// TestStreamDoesNotRetryAfterADelta checks that a stream that already
// delivered text is not replayed.
func TestStreamDoesNotRetryAfterADelta(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\n")
	}))
	defer srv.Close()

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err == nil || !strings.Contains(err.Error(), "completion") {
		t.Fatalf("error = %v, want a missing completion signal", err)
	}
	got := sink.snapshot()
	if len(got) != 1 || got[0] != "text:partial" {
		t.Errorf("sink events = %v, want [text:partial]", got)
	}
	if calls.Load() != 1 {
		t.Errorf("server was called %d times, want 1: the emitted answer must not be replayed", calls.Load())
	}
}

// TestStreamRetriesInStreamErrorBeforeEmission checks that an error event
// of the stream is retried until the attempt budget is spent.
func TestStreamRetriesInStreamErrorBeforeEmission(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"boom\"}}\n\n")
	}))
	defer srv.Close()

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("error = %v, want the stream error", err)
	}
	if got := int(calls.Load()); got != provider.DefaultMaxAttempts {
		t.Errorf("server was called %d times, want %d", got, provider.DefaultMaxAttempts)
	}
	if len(sink.snapshot()) != 0 {
		t.Errorf("sink events = %v, want none", sink.snapshot())
	}
}

// TestStreamMalformedFirstEventIsDeterministic checks that a malformed
// event is not retried.
func TestStreamMalformedFirstEventIsDeterministic(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"content_block_start\"\n\n")
	}))
	defer srv.Close()

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err == nil || !strings.Contains(err.Error(), "decode stream event") {
		t.Fatalf("error = %v, want a decode error", err)
	}
	if calls.Load() != 1 {
		t.Errorf("server was called %d times, want 1: a malformed stream is deterministic", calls.Load())
	}
}

// TestStreamMalformedDeltaWithoutToolStartIsDeterministic checks that a
// protocol-shape error of the stream is not retried.
func TestStreamMalformedDeltaWithoutToolStartIsDeterministic(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{}\"}}\n\n")
	}))
	defer srv.Close()

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err == nil || !strings.Contains(err.Error(), "without a tool_use start") {
		t.Fatalf("error = %v, want the unknown block error", err)
	}
	if calls.Load() != 1 {
		t.Errorf("server was called %d times, want 1: a malformed stream is deterministic", calls.Load())
	}
}

// TestStreamIdleTimeout checks the stream idle watchdog: a stalled attempt
// is aborted, retried only before emission, and kept alive by flowing
// events.
func TestStreamIdleTimeout(t *testing.T) {
	t.Run("header stall", func(t *testing.T) {
		var calls atomic.Int64
		canceled := make(chan struct{}, 16)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if waitForServerCancel(r) {
				select {
				case canceled <- struct{}{}:
				default:
				}
			}
		}))
		defer srv.Close()

		sink := &recordingSink{}
		client := testClient("secret-key", srv.URL)
		client.StreamIdleTimeout = 100 * time.Millisecond

		start := time.Now()
		_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
		elapsed := time.Since(start)
		if !errors.Is(err, provider.ErrStreamIdleTimeout) {
			t.Fatalf("error = %v, want ErrStreamIdleTimeout", err)
		}
		if elapsed >= time.Second {
			t.Errorf("elapsed = %v, want the stalled attempts bounded under a second", elapsed)
		}
		if len(sink.snapshot()) != 0 {
			t.Errorf("sink events = %v, want none", sink.snapshot())
		}
		select {
		case <-canceled:
		case <-time.After(time.Second):
			t.Fatal("the handler did not see its request context canceled")
		}
		if got := int(calls.Load()); got != provider.DefaultMaxAttempts {
			t.Errorf("server was called %d times, want %d", got, provider.DefaultMaxAttempts)
		}
	})

	t.Run("body stall after headers", func(t *testing.T) {
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("content-type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			waitForServerCancel(r)
		}))
		defer srv.Close()

		sink := &recordingSink{}
		client := testClient("secret-key", srv.URL)
		client.StreamIdleTimeout = 100 * time.Millisecond

		start := time.Now()
		_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
		elapsed := time.Since(start)
		if !errors.Is(err, provider.ErrStreamIdleTimeout) {
			t.Fatalf("error = %v, want ErrStreamIdleTimeout", err)
		}
		if elapsed >= time.Second {
			t.Errorf("elapsed = %v, want the stalled attempts bounded under a second", elapsed)
		}
		if len(sink.snapshot()) != 0 {
			t.Errorf("sink events = %v, want none", sink.snapshot())
		}
		if got := int(calls.Load()); got != provider.DefaultMaxAttempts {
			t.Errorf("server was called %d times, want %d", got, provider.DefaultMaxAttempts)
		}
	})

	t.Run("delta then stall is not retried", func(t *testing.T) {
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("content-type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\n")
			w.(http.Flusher).Flush()
			waitForServerCancel(r)
		}))
		defer srv.Close()

		sink := &recordingSink{}
		client := testClient("secret-key", srv.URL)
		client.StreamIdleTimeout = 100 * time.Millisecond

		start := time.Now()
		_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
		elapsed := time.Since(start)
		if !errors.Is(err, provider.ErrStreamIdleTimeout) {
			t.Fatalf("error = %v, want ErrStreamIdleTimeout", err)
		}
		if elapsed >= time.Second {
			t.Errorf("elapsed = %v, want the stall bounded under a second", elapsed)
		}
		got := sink.snapshot()
		if len(got) != 1 || got[0] != "text:partial" {
			t.Errorf("sink events = %v, want [text:partial]", got)
		}
		if calls.Load() != 1 {
			t.Errorf("server was called %d times, want 1: a partial answer must not be replayed", calls.Load())
		}
	})

	t.Run("flowing events keep the stream alive", func(t *testing.T) {
		lines := []string{
			`data: {"type":"message_start","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":10,"output_tokens":0}}}`,
		}
		for i := 0; i < 5; i++ {
			lines = append(lines, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"a"}}`)
		}
		lines = append(lines,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`data: {"type":"message_stop"}`,
		)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			for i, line := range lines {
				if i > 0 {
					time.Sleep(20 * time.Millisecond)
				}
				fmt.Fprintln(w, line)
				fmt.Fprintln(w, "")
				w.(http.Flusher).Flush()
			}
		}))
		defer srv.Close()

		sink := &recordingSink{}
		client := testClient("secret-key", srv.URL)
		client.StreamIdleTimeout = 200 * time.Millisecond
		resp, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
		if resp.Text() != "aaaaa" {
			t.Errorf("text = %q, want aaaaa", resp.Text())
		}
	})
}
