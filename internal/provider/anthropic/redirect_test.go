package anthropic

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestCompleteRefusesACrossOriginRedirect checks that the client does not
// replay its request and its key to another origin, and that the refusal is
// one request: the 3xx is a status error, not a retryable transport failure.
func TestCompleteRefusesACrossOriginRedirect(t *testing.T) {
	var targetHits, originHits atomic.Int64

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[],"stop_reason":"end_turn"}`)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	client := testClient("secret-key", origin.URL)
	if _, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}); err == nil {
		t.Fatal("Complete followed a cross-origin redirect")
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("the target was called %d times, want 0", got)
	}
	if got := originHits.Load(); got != 1 {
		t.Errorf("the origin was called %d times, want 1 (the refusal must not be retried)", got)
	}
}

// TestTruncatedRedirectBodyIsNotRetried checks that a refused 3xx whose body
// is truncated is still one request for both Complete and Stream: the status,
// not the wrapped body read error, classifies the failure.
func TestTruncatedRedirectBodyIsNotRetried(t *testing.T) {
	newOrigin := func(t *testing.T) (*httptest.Server, *atomic.Int64) {
		t.Helper()
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Location", "https://other.example/v1/messages")
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusTemporaryRedirect)
			_, _ = w.Write([]byte(`{"error":`))
		}))
		t.Cleanup(srv.Close)
		return srv, &hits
	}

	t.Run("complete", func(t *testing.T) {
		srv, hits := newOrigin(t)
		client := testClient("secret-key", srv.URL)
		_, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
		if err == nil {
			t.Fatal("Complete followed a cross-origin redirect")
		}
		if !strings.Contains(err.Error(), "read response") {
			t.Errorf("error = %q, want the truncated body read failure", err)
		}
		if got := hits.Load(); got != 1 {
			t.Errorf("the origin was called %d times, want 1", got)
		}
	})

	t.Run("stream", func(t *testing.T) {
		srv, hits := newOrigin(t)
		sink := &recordingSink{}
		client := testClient("secret-key", srv.URL)
		_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
		if err == nil {
			t.Fatal("Stream followed a cross-origin redirect")
		}
		if !strings.Contains(err.Error(), "read response") {
			t.Errorf("error = %q, want the truncated body read failure", err)
		}
		if got := hits.Load(); got != 1 {
			t.Errorf("the origin was called %d times, want 1", got)
		}
		if events := sink.snapshot(); len(events) != 0 {
			t.Errorf("sink events = %v, want none emitted", events)
		}
	})
}

// TestCompleteFollowsASameOriginRedirect checks that a redirect inside the
// origin still works and replays the body and the key.
func TestCompleteFollowsASameOriginRedirect(t *testing.T) {
	var hits atomic.Int64
	var mu sync.Mutex
	var gotKey, gotBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/v1/messages" {
			http.Redirect(w, r, "/v1/messages-final", http.StatusTemporaryRedirect)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotKey = r.Header.Get("x-api-key")
		gotBody = string(body)
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	resp, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Text() != "hello" {
		t.Errorf("text = %q, want hello", resp.Text())
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("the server was called %d times, want 2", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotKey != "secret-key" {
		t.Errorf("x-api-key on the redirected request = %q, want secret-key", gotKey)
	}
	if !strings.Contains(gotBody, `"model":"claude-sonnet-4-5"`) {
		t.Errorf("the redirected request body = %q, want the original payload", gotBody)
	}
}
