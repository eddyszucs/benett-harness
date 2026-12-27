package mcp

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
)

// TestHTTPTransportRefusesACrossOriginRedirect checks that the transport
// does not replay a request and its headers to another origin.
func TestHTTPTransportRefusesACrossOriginRedirect(t *testing.T) {
	var targetHits, originHits atomic.Int64
	var mu sync.Mutex
	var gotKey string

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		mu.Lock()
		gotKey = r.Header.Get("x-api-key")
		mu.Unlock()
		http.Redirect(w, r, target.URL+"/", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	transport := newHTTPTransport(Server{
		URL:     origin.URL,
		Headers: map[string]string{"x-api-key": "the-api-key"},
	})
	if _, err := transport.request(context.Background(), httpTestRequest(methodToolsList, map[string]any{})); err == nil {
		t.Fatal("the transport followed a cross-origin redirect")
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("the target was called %d times, want 0", got)
	}
	if got := originHits.Load(); got != 1 {
		t.Errorf("the origin was called %d times, want 1", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotKey != "the-api-key" {
		t.Errorf("x-api-key on the origin request = %q, want the-api-key", gotKey)
	}
}

// TestHTTPTransportFollowsASameOriginRedirect checks that a redirect inside
// the origin still works and keeps the headers and the body.
func TestHTTPTransportFollowsASameOriginRedirect(t *testing.T) {
	var hits atomic.Int64
	var mu sync.Mutex
	var gotKey, gotBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/final", http.StatusTemporaryRedirect)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotKey = r.Header.Get("x-api-key")
		gotBody = string(body)
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer srv.Close()

	transport := newHTTPTransport(Server{
		URL:     srv.URL + "/",
		Headers: map[string]string{"x-api-key": "the-api-key"},
	})
	msg, err := transport.request(context.Background(), httpTestRequest(methodToolsList, map[string]any{}))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if msg == nil || string(msg.ID) != "1" {
		t.Fatalf("the answer = %v, want the result of the request", msg)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("the server was called %d times, want 2", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotKey != "the-api-key" {
		t.Errorf("x-api-key on the redirected request = %q, want the-api-key", gotKey)
	}
	if !strings.Contains(gotBody, `"method":"tools/list"`) {
		t.Errorf("the redirected request body = %q, want the original message", gotBody)
	}
}
