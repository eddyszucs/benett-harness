package openai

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
		fmt.Fprint(w, `{"model":"anthropic/claude-sonnet-4-5","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	client := testClient("secret-key", origin.URL)
	if _, err := client.Complete(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"}); err == nil {
		t.Fatal("Complete followed a cross-origin redirect")
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("the target was called %d times, want 0", got)
	}
	if got := originHits.Load(); got != 1 {
		t.Errorf("the origin was called %d times, want 1 (the refusal must not be retried)", got)
	}
}

// TestStreamRefusedRedirectDoesNotTriggerStreamOptionsFallback checks that a
// refused 3xx is a status error and not a refusal of stream_options: a body
// that mentions the field must not cause a second POST.
func TestStreamRefusedRedirectDoesNotTriggerStreamOptionsFallback(t *testing.T) {
	var originHits atomic.Int64
	var mu sync.Mutex
	var gotBody string

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		if gotBody == "" {
			gotBody = string(body)
		}
		mu.Unlock()
		w.Header().Set("Location", "https://other.example/v1/chat/completions")
		w.WriteHeader(http.StatusTemporaryRedirect)
		fmt.Fprint(w, `{"error":{"message":"stream_options is not supported"}}`)
	}))
	defer origin.Close()

	sink := &recordingSink{}
	client := testClient("secret-key", origin.URL)
	if _, err := client.Stream(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"}, sink); err == nil {
		t.Fatal("Stream followed a cross-origin redirect")
	}
	if got := originHits.Load(); got != 1 {
		t.Errorf("the origin was called %d times, want 1 (no stream_options fallback POST)", got)
	}
	if events := sink.snapshot(); len(events) != 0 {
		t.Errorf("sink events = %v, want none emitted", events)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(gotBody, `"stream_options"`) {
		t.Errorf("the first request body = %q, want stream_options present", gotBody)
	}
}

// TestStreamTruncatedRedirectBodyIsNotRetried checks that a refused 3xx whose
// body is truncated is still one request: the status, not the wrapped body
// read error, classifies the failure.
func TestStreamTruncatedRedirectBodyIsNotRetried(t *testing.T) {
	var originHits atomic.Int64

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		w.Header().Set("Location", "https://other.example/v1/chat/completions")
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusTemporaryRedirect)
		_, _ = w.Write([]byte(`{"error":`))
	}))
	defer origin.Close()

	sink := &recordingSink{}
	client := testClient("secret-key", origin.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream followed a cross-origin redirect")
	}
	if !strings.Contains(err.Error(), "read response") {
		t.Errorf("error = %q, want the truncated body read failure", err)
	}
	if got := originHits.Load(); got != 1 {
		t.Errorf("the origin was called %d times, want 1", got)
	}
	if events := sink.snapshot(); len(events) != 0 {
		t.Errorf("sink events = %v, want none emitted", events)
	}
}

// TestCompleteFollowsASameOriginRedirect checks that a redirect inside the
// origin still works and replays the body and the key.
func TestCompleteFollowsASameOriginRedirect(t *testing.T) {
	var hits atomic.Int64
	var mu sync.Mutex
	var gotAuth, gotBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/chat/completions" {
			http.Redirect(w, r, "/chat/completions-final", http.StatusTemporaryRedirect)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotAuth = r.Header.Get("authorization")
		gotBody = string(body)
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"anthropic/claude-sonnet-4-5","choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	resp, err := client.Complete(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"})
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
	if gotAuth != "Bearer secret-key" {
		t.Errorf("authorization on the redirected request = %q, want Bearer secret-key", gotAuth)
	}
	if !strings.Contains(gotBody, `"model":"anthropic/claude-sonnet-4-5"`) {
		t.Errorf("the redirected request body = %q, want the original payload", gotBody)
	}
}
