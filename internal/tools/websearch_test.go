package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeSearcher is a searcher that answers with a fixed list.
type fakeSearcher struct {
	hits  []Hit
	err   error
	query string
	count int
}

func (f *fakeSearcher) Search(_ context.Context, query string, count int) ([]Hit, error) {
	f.query = query
	f.count = count
	return f.hits, f.err
}

func TestWebSearchReturnsTheHits(t *testing.T) {
	searcher := &fakeSearcher{hits: []Hit{
		{Title: "The first page", URL: "https://example.com/one", Snippet: "A snippet."},
		{Title: "The second page", URL: "https://example.com/two"},
	}}

	search := NewWebSearch(searcher, 0)
	out, err := search.Run(context.Background(), map[string]any{"query": "golang"})
	if err != nil {
		t.Fatalf("the search failed: %v", err)
	}

	for _, want := range []string{
		`Results for "golang"`,
		"1. The first page",
		"https://example.com/one",
		"A snippet.",
		"2. The second page",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("the result does not hold %q:\n%s", want, out)
		}
	}

	if searcher.query != "golang" {
		t.Fatalf("the search asked for %q, want %q", searcher.query, "golang")
	}
	if searcher.count != DefaultSearchResults {
		t.Fatalf("the search asked for %d hits, want %d", searcher.count, DefaultSearchResults)
	}
}

func TestWebSearchWithoutAResult(t *testing.T) {
	search := NewWebSearch(&fakeSearcher{}, 0)
	out, err := search.Run(context.Background(), map[string]any{"query": "nothing"})
	if err != nil {
		t.Fatalf("the search failed: %v", err)
	}
	if !strings.Contains(out, "returned no result") {
		t.Fatalf("the result does not say that there was none:\n%s", out)
	}
}

func TestWebSearchNeedsAQuery(t *testing.T) {
	search := NewWebSearch(&fakeSearcher{}, 0)
	if _, err := search.Run(context.Background(), map[string]any{}); err == nil {
		t.Fatal("the search without a query was allowed")
	}
}

func TestWebSearchAsksForTheCountItIsGiven(t *testing.T) {
	searcher := &fakeSearcher{}
	search := NewWebSearch(searcher, 3)

	if _, err := search.Run(context.Background(), map[string]any{"query": "go", "count": 7.0}); err != nil {
		t.Fatalf("the search failed: %v", err)
	}
	if searcher.count != 7 {
		t.Fatalf("the search asked for %d hits, want 7", searcher.count)
	}

	if _, err := search.Run(context.Background(), map[string]any{"query": "go", "count": 99.0}); err != nil {
		t.Fatalf("the search failed: %v", err)
	}
	if searcher.count != MaxSearchResults {
		t.Fatalf("the search asked for %d hits, want %d", searcher.count, MaxSearchResults)
	}
}

func TestBraveSearchReadsTheAnswerOfTheAPI(t *testing.T) {
	var gotPath, gotQuery, gotToken string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("q")
		gotToken = r.Header.Get("X-Subscription-Token")

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"web": map[string]any{
				"results": []map[string]any{
					{"title": "A page", "url": "https://example.com/", "description": "A description."},
				},
			},
		})
	}))
	defer server.Close()

	searcher, err := NewBraveSearch(server.URL+"/res/v1/web/search", "the-key", time.Second)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}

	hits, err := searcher.Search(context.Background(), "golang", 5)
	if err != nil {
		t.Fatalf("the search failed: %v", err)
	}

	if gotPath != "/res/v1/web/search" {
		t.Fatalf("the search asked for %q, want %q", gotPath, "/res/v1/web/search")
	}
	if gotQuery != "golang" {
		t.Fatalf("the search asked for %q, want %q", gotQuery, "golang")
	}
	if gotToken != "the-key" {
		t.Fatalf("the search sent the token %q, want %q", gotToken, "the-key")
	}
	if len(hits) != 1 {
		t.Fatalf("the search returned %d hits, want 1", len(hits))
	}
	if hits[0].Title != "A page" || hits[0].URL != "https://example.com/" {
		t.Fatalf("the hit is %+v, want the page of the answer", hits[0])
	}
	if hits[0].Snippet != "A description." {
		t.Fatalf("the snippet is %q, want %q", hits[0].Snippet, "A description.")
	}
}

func TestBraveSearchNeedsAKey(t *testing.T) {
	if _, err := NewBraveSearch("", "", time.Second); err == nil {
		t.Fatal("the searcher was built without a key")
	}
}

func TestBraveSearchReportsTheStatusOfTheServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer server.Close()

	searcher, err := NewBraveSearch(server.URL, "the-key", time.Second)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}

	_, err = searcher.Search(context.Background(), "golang", 5)
	if err == nil {
		t.Fatal("the search was allowed")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("the error %q does not hold the status", err)
	}
}
