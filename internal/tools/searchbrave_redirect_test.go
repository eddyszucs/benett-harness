package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestBraveSearchRefusesACrossOriginRedirect checks that the search key is
// not replayed to another origin.
func TestBraveSearchRefusesACrossOriginRedirect(t *testing.T) {
	var targetHits, originHits atomic.Int64
	var mu sync.Mutex
	var gotToken string

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"web":{"results":[]}}`)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		mu.Lock()
		gotToken = r.Header.Get("X-Subscription-Token")
		mu.Unlock()
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	searcher, err := NewBraveSearch(origin.URL+"/res/v1/web/search", "the-key", time.Second)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}
	if _, err := searcher.Search(context.Background(), "golang", 5); err == nil {
		t.Fatal("the search followed a cross-origin redirect")
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("the target was called %d times, want 0", got)
	}
	if got := originHits.Load(); got != 1 {
		t.Errorf("the origin was called %d times, want 1", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotToken != "the-key" {
		t.Errorf("the token on the origin request = %q, want the-key", gotToken)
	}
}

// TestBraveSearchFollowsASameOriginRedirect checks that a redirect inside
// the origin still works and keeps the token header.
func TestBraveSearchFollowsASameOriginRedirect(t *testing.T) {
	var hits atomic.Int64
	var mu sync.Mutex
	var gotToken string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/res/v1/web/search" {
			http.Redirect(w, r, "/res/v1/web/search-final", http.StatusTemporaryRedirect)
			return
		}
		mu.Lock()
		gotToken = r.Header.Get("X-Subscription-Token")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"web":{"results":[{"title":"A page","url":"https://example.com/","description":"A description."}]}}`)
	}))
	defer srv.Close()

	searcher, err := NewBraveSearch(srv.URL+"/res/v1/web/search", "the-key", time.Second)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}
	results, err := searcher.Search(context.Background(), "golang", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 || results[0].Title != "A page" {
		t.Errorf("results = %+v, want the one hit", results)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("the server was called %d times, want 2", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotToken != "the-key" {
		t.Errorf("the token on the redirected request = %q, want the-key", gotToken)
	}
}
