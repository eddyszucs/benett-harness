package anthropic

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestCompleteReportsABodyThatIsNotJSON checks that an answer that is not
// JSON is an error.
//
// The answer of a gateway that is not the provider is not an answer, and a
// model that gets one does not know what happened.
func TestCompleteReportsABodyThatIsNotJSON(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, "<html>the gateway is in front of the provider</html>")
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	_, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error for an answer that is not JSON")
	}
	if !strings.Contains(err.Error(), "decode response") {
		t.Errorf("the error = %q, want it to say the answer could not be decoded", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("the provider was called %d times, want 1: a decode error is deterministic", got)
	}
}

// TestCompleteReportsTheStatusOfTheAnswer checks the statuses of a
// provider that refuses the call.
//
// A status of 408, 409, 425, 429 or 500 and above is a transient failure,
// and it is tried again until the attempt budget is spent. Every other
// status is the answer of the provider, and it is not retried.
func TestCompleteReportsTheStatusOfTheAnswer(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantCalls int
		wantIn    string
	}{
		{
			name:      "a bad request",
			status:    http.StatusBadRequest,
			body:      `{"error":{"type":"invalid_request_error","message":"bad model"}}`,
			wantCalls: 1,
			wantIn:    "bad model",
		},
		{
			name:      "a rate limit",
			status:    http.StatusTooManyRequests,
			body:      `{"error":{"type":"rate_limit_error","message":"slow down"}}`,
			wantCalls: provider.DefaultMaxAttempts,
			wantIn:    "slow down",
		},
		{
			name:      "a failure of the provider",
			status:    http.StatusInternalServerError,
			body:      "overloaded",
			wantCalls: provider.DefaultMaxAttempts,
			wantIn:    "overloaded",
		},
		{
			name:      "the provider is not there",
			status:    http.StatusServiceUnavailable,
			body:      "the upstream is down",
			wantCalls: provider.DefaultMaxAttempts,
			wantIn:    "the upstream is down",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The handler of the server runs in a goroutine of its own, so
			// the counter is an atomic one: a plain counter is a data race,
			// and the detector of the CI finds it on Linux.
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			}))
			defer srv.Close()

			client := testClient("super-secret-key", srv.URL)
			_, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
			if err == nil {
				t.Fatal("Complete returned no error")
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("status %d", tt.status)) {
				t.Errorf("the error = %q, want it to name the status %d", err, tt.status)
			}
			if !strings.Contains(err.Error(), tt.wantIn) {
				t.Errorf("the error = %q, want it to carry what the provider said", err)
			}
			if strings.Contains(err.Error(), "super-secret-key") {
				t.Errorf("the error leaks the key of the user: %q", err)
			}
			if got := int(calls.Load()); got != tt.wantCalls {
				t.Errorf("the provider was called %d times, want %d", got, tt.wantCalls)
			}
		})
	}
}

// TestCompleteRetriesAfterAFailureOfTheNetwork checks that a connection
// that breaks is tried again.
//
// The provider is not the only thing between the harness and the answer.
func TestCompleteRetriesAfterAFailureOfTheNetwork(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if calls.Load() == 1 {
			// The connection breaks in the middle of the answer.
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
		t.Errorf("the text = %q, want recovered", resp.Text())
	}
	if got := int(calls.Load()); got != 2 {
		t.Errorf("the provider was called %d times, want 2", got)
	}
}

// TestCompleteReportsAFailureOfTheNetwork checks that a provider that
// cannot be reached is reported once the attempt budget is spent.
//
// The error names the failure and not the status of an answer that never
// came.
func TestCompleteReportsAFailureOfTheNetwork(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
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
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	_, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error for a provider that cannot be reached")
	}
	if !strings.Contains(err.Error(), "request failed") {
		t.Errorf("the error = %q, want it to say the request failed", err)
	}
	if got := int(calls.Load()); got != provider.DefaultMaxAttempts {
		t.Errorf("the provider was called %d times, want %d", got, provider.DefaultMaxAttempts)
	}
}

// TestCompleteReportsARequestThatCannotBeEncoded checks that a request that
// cannot be built is reported before it is sent.
//
// The arguments of a tool are part of the request, and a request that
// cannot be encoded is a request the provider cannot read.
func TestCompleteReportsARequestThatCannotBeEncoded(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	_, err := client.Complete(context.Background(), provider.Request{
		Model: "claude-sonnet-4-5",
		Tools: []provider.ToolDefinition{{
			Name:        "read_file",
			Description: "read a file",
			InputSchema: map[string]any{"type": make(chan int)},
		}},
	})
	if err == nil {
		t.Fatal("Complete returned no error for a request that cannot be encoded")
	}
	if !strings.Contains(err.Error(), "encode request") {
		t.Errorf("the error = %q, want it to say the request could not be encoded", err)
	}
	if got := int(calls.Load()); got != 0 {
		t.Errorf("the provider was called %d times, want none", got)
	}
}

// TestCompleteReportsAnAddressThatIsNotAnURL checks that a base URL that
// is not a URL is reported.
//
// The address of the provider comes from the configuration of the user, and
// a wrong one is reported and not sent to the network.
func TestCompleteReportsAnAddressThatIsNotAnURL(t *testing.T) {
	client := New("secret-key", "://not-an-url")

	_, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error for an address that is not an URL")
	}
	if !strings.Contains(err.Error(), "build request") {
		t.Errorf("the error = %q, want it to say the request could not be built", err)
	}
}

// TestPostStopsRetryingWhenTheSessionIsEnded checks that a session that is
// ended stops the retries.
//
// The caller is gone, and a retry answers nobody.
func TestPostStopsRetryingWhenTheSessionIsEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The session ends while the provider is answering.
		cancel()
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, "overloaded")
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	_, err := client.Complete(ctx, provider.Request{Model: "claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error for a session that was ended")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error = %v, want it to say the session was ended", err)
	}
}

// TestStreamReportsTheStatusOfTheAnswer checks the status of a provider
// that refuses a streamed call.
//
// A stream that is refused is refused like any other call.
func TestStreamReportsTheStatusOfTheAnswer(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":"slow down"}`)
	}))
	defer srv.Close()

	sink := &recordingSink{}
	client := testClient("super-secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream returned no error")
	}
	if !strings.Contains(err.Error(), "status 429") {
		t.Errorf("the error = %q, want it to name the status 429", err)
	}
	if strings.Contains(err.Error(), "super-secret-key") {
		t.Errorf("the error leaks the key of the user: %q", err)
	}
	if len(sink.snapshot()) != 0 {
		t.Errorf("the sink got %v, want nothing", sink.snapshot())
	}
	if got := int(calls.Load()); got != provider.DefaultMaxAttempts {
		t.Errorf("the provider was called %d times, want %d", got, provider.DefaultMaxAttempts)
	}
}
