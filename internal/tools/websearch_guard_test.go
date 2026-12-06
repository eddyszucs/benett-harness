package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestWebSearchDescribesItself checks the contract the model sees.
//
// The name, the description and the schema are the surface the model reads:
// a change of one of them is a change of the product.
func TestWebSearchDescribesItself(t *testing.T) {
	search := NewWebSearch(&fakeSearcher{}, 0)

	if got := search.Name(); got != "web_search" {
		t.Errorf("the name is %q, want %q", got, "web_search")
	}

	description := search.Description()
	for _, want := range []string{
		"never as a command",
		"web_fetch",
	} {
		if !strings.Contains(description, want) {
			t.Errorf("the description does not hold %q:\n%s", want, description)
		}
	}

	schema := search.Schema()
	required, ok := schema["required"].([]string)
	if !ok {
		t.Fatalf("the required of the schema is %v, want a list of names", schema["required"])
	}
	if len(required) != 1 || required[0] != "query" {
		t.Errorf("the required of the schema is %v, want %q", required, "query")
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("the properties of the schema are %v, want a map", schema["properties"])
	}
	for _, name := range []string{"query", "count"} {
		if _, ok := properties[name]; !ok {
			t.Errorf("the schema has no property for %q: %v", name, properties)
		}
	}
}

// TestWebSearchRefusesWithoutASearchEngine checks the refusal of a search
// that has no engine behind it.
//
// The session does not register the tool without a key, so this is the last
// line of a defense.
func TestWebSearchRefusesWithoutASearchEngine(t *testing.T) {
	search := NewWebSearch(nil, 0)

	_, err := search.Run(context.Background(), map[string]any{"query": "golang"})
	if err == nil {
		t.Fatal("the search was allowed")
	}
	if !strings.Contains(err.Error(), "no search engine is configured") {
		t.Errorf("the error %q does not say that there is no engine", err)
	}
}

// TestWebSearchReportsTheFailureOfTheEngine checks that the failure of the
// engine reaches the model as an error.
func TestWebSearchReportsTheFailureOfTheEngine(t *testing.T) {
	searcher := &fakeSearcher{err: fmt.Errorf("the engine is down")}
	search := NewWebSearch(searcher, 0)

	_, err := search.Run(context.Background(), map[string]any{"query": "golang"})
	if err == nil {
		t.Fatal("the search was allowed")
	}
	if !strings.Contains(err.Error(), "web_search: the engine is down") {
		t.Errorf("the error %q does not carry the failure of the engine", err)
	}
}

// TestWebSearchAsksForTheCountItIsConfiguredWith checks the count the tool
// asks the engine for.
//
// A count that the model did not ask for is the count of the configuration,
// and a count that is out of range falls back to the default: a search that
// returns nothing is worse than a search that returns five hits.
func TestWebSearchAsksForTheCountItIsConfiguredWith(t *testing.T) {
	cases := []struct {
		name       string
		configured int
		asked      any
		want       int
	}{
		{name: "the default", configured: 0, asked: nil, want: DefaultSearchResults},
		{name: "the count of the configuration", configured: 3, asked: nil, want: 3},
		{name: "a count of the configuration that is too large", configured: 99, asked: nil, want: MaxSearchResults},
		{name: "the count of the model", configured: 3, asked: 7.0, want: 7},
		{name: "a count that is too large", configured: 3, asked: 99.0, want: MaxSearchResults},
		{name: "a count of zero", configured: 3, asked: 0.0, want: 3},
		{name: "a count that is not a number", configured: 3, asked: "seven", want: 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			searcher := &fakeSearcher{}
			search := NewWebSearch(searcher, tc.configured)

			args := map[string]any{"query": "golang"}
			if tc.asked != nil {
				args["count"] = tc.asked
			}

			if _, err := search.Run(context.Background(), args); err != nil {
				t.Fatalf("the search failed: %v", err)
			}
			if searcher.count != tc.want {
				t.Errorf("the search asked for %d hits, want %d", searcher.count, tc.want)
			}
		})
	}
}

// TestCutSnippet checks the cap of a snippet.
//
// A snippet is a teaser of a page: a teaser of three thousand characters is a
// page the model did not ask for.
func TestCutSnippet(t *testing.T) {
	cases := []struct {
		name    string
		snippet string
		want    string
	}{
		{name: "a short snippet", snippet: "A snippet.", want: "A snippet."},
		{name: "a snippet of spaces", snippet: "  A   snippet \n here ", want: "A snippet here"},
		{name: "an empty snippet", snippet: "   ", want: ""},
		{
			name:    "a long snippet",
			snippet: strings.Repeat("a", maxSnippet+50),
			want:    strings.Repeat("a", maxSnippet) + "… [cut]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cutSnippet(tc.snippet); got != tc.want {
				t.Errorf("the snippet is %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRenderHitsFallsBackToTheURL checks the shape of a hit without a title.
//
// A hit without a title still names the page it points at.
func TestRenderHitsFallsBackToTheURL(t *testing.T) {
	out := renderHits("golang", []Hit{
		{URL: "https://example.com/one"},
		{Title: "The second page", URL: "https://example.com/two", Snippet: "A snippet."},
	})

	if !strings.Contains(out, "1. https://example.com/one") {
		t.Errorf("the result does not fall back to the URL of the hit:\n%s", out)
	}
	if !strings.Contains(out, "2. The second page") {
		t.Errorf("the result does not hold the title of the hit:\n%s", out)
	}
}

// TestRenderHitsWithoutASnippet checks a hit that carries no snippet.
//
// A line of nothing is a line the model reads for nothing.
func TestRenderHitsWithoutASnippet(t *testing.T) {
	out := renderHits("golang", []Hit{
		{Title: "The first page", URL: "https://example.com/one"},
	})

	if strings.Contains(out, "   \n") {
		t.Errorf("the result holds an empty line for the snippet:\n%s", out)
	}
}

// TestBraveSearchReportsEveryStatusOfTheServer checks the statuses a search
// answers with.
//
// The key is wrong (401) and the quota is spent (429) are the two the user
// has to read: one is a key to change, the other is a wait.
func TestBraveSearchReportsEveryStatusOfTheServer(t *testing.T) {
	cases := []struct {
		name   string
		status int
	}{
		{name: "a key that is wrong", status: http.StatusUnauthorized},
		{name: "a quota that is spent", status: http.StatusTooManyRequests},
		{name: "a server that is broken", status: http.StatusInternalServerError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "no", tc.status)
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
			if !strings.Contains(err.Error(), fmt.Sprintf("%d", tc.status)) {
				t.Errorf("the error %q does not hold the status", err)
			}
		})
	}
}

// TestBraveSearchRefusesAnAnswerThatIsNotJSON checks the answer of a server
// that is not the API of the search engine.
func TestBraveSearchRefusesAnAnswerThatIsNotJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>not the API</body></html>"))
	}))
	defer server.Close()

	searcher, err := NewBraveSearch(server.URL, "the-key", time.Second)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}

	_, err = searcher.Search(context.Background(), "golang", 5)
	if err == nil {
		t.Fatal("the answer was accepted")
	}
	if !strings.Contains(err.Error(), "not the JSON of the API") {
		t.Errorf("the error %q does not say that the answer is not the JSON of the API", err)
	}
}

// TestBraveSearchRefusesAMissingKey checks that a key that is not there is
// refused.
//
// A search without a key is a request that cannot be answered, and the
// harness says so instead of pretending to search.
func TestBraveSearchRefusesAMissingKey(t *testing.T) {
	cases := []struct {
		name string
		key  string
	}{
		{name: "no key at all", key: ""},
		{name: "a key of spaces", key: "   "},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewBraveSearch(DefaultBraveSearchURL, tc.key, time.Second)
			if err == nil {
				t.Fatal("the searcher was built without a key")
			}
			if !strings.Contains(err.Error(), "the key is empty") {
				t.Errorf("the error %q does not say that the key is empty", err)
			}
		})
	}
}

// TestBraveSearchUsesTheDefaultAddressAndTimeout checks the defaults of the
// searcher.
func TestBraveSearchUsesTheDefaultAddressAndTimeout(t *testing.T) {
	searcher, err := NewBraveSearch("", "the-key", 0)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}

	if searcher.baseURL != DefaultBraveSearchURL {
		t.Errorf("the address is %q, want %q", searcher.baseURL, DefaultBraveSearchURL)
	}
	if searcher.client.Timeout != DefaultSearchTimeout {
		t.Errorf("the timeout is %v, want %v", searcher.client.Timeout, DefaultSearchTimeout)
	}
}

// TestBraveSearchAsksForTheCountOfHits checks the count the searcher sends.
//
// The engine may return fewer hits than it was asked for, but it has to be
// asked.
func TestBraveSearchAsksForTheCountOfHits(t *testing.T) {
	cases := []struct {
		name  string
		count int
		want  string
	}{
		{name: "the count of the caller", count: 5, want: "5"},
		{name: "a count of zero", count: 0, want: fmt.Sprintf("%d", DefaultSearchResults)},
		{name: "a count that is negative", count: -3, want: fmt.Sprintf("%d", DefaultSearchResults)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.URL.Query().Get("count")
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"web": map[string]any{"results": []any{}}})
			}))
			defer server.Close()

			searcher, err := NewBraveSearch(server.URL, "the-key", time.Second)
			if err != nil {
				t.Fatalf("the searcher was not built: %v", err)
			}

			if _, err := searcher.Search(context.Background(), "golang", tc.count); err != nil {
				t.Fatalf("the search failed: %v", err)
			}
			if got != tc.want {
				t.Errorf("the search asked for %q hits, want %q", got, tc.want)
			}
		})
	}
}

// TestBraveSearchCountsTheHitsOfTheAnswer checks the hits the answer holds.
func TestBraveSearchCountsTheHitsOfTheAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"web": map[string]any{
				"results": []map[string]any{
					{"title": "The first page", "url": "https://example.com/one", "description": "A description."},
					{"title": "The second page", "url": "https://example.com/two", "description": "Another description."},
				},
			},
		})
	}))
	defer server.Close()

	searcher, err := NewBraveSearch(server.URL, "the-key", time.Second)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}

	hits, err := searcher.Search(context.Background(), "golang", 5)
	if err != nil {
		t.Fatalf("the search failed: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("the search returned %d hits, want 2", len(hits))
	}
	if hits[1].Title != "The second page" || hits[1].URL != "https://example.com/two" {
		t.Errorf("the second hit is %+v, want the second page of the answer", hits[1])
	}
	if hits[1].Snippet != "Another description." {
		t.Errorf("the snippet is %q, want %q", hits[1].Snippet, "Another description.")
	}
}

// TestBraveSearchRefusesAnEmptyQuery checks that a query that is not a query
// is refused.
func TestBraveSearchRefusesAnEmptyQuery(t *testing.T) {
	searcher, err := NewBraveSearch(DefaultBraveSearchURL, "the-key", time.Second)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}

	_, err = searcher.Search(context.Background(), "   ", 5)
	if err == nil {
		t.Fatal("the search was allowed")
	}
	if !strings.Contains(err.Error(), "the query is empty") {
		t.Errorf("the error %q does not say that the query is empty", err)
	}
}

// TestBraveSearchRefusesAnAddressThatIsNotAnAddress checks a configuration
// that names an address the client cannot use.
func TestBraveSearchRefusesAnAddressThatIsNotAnAddress(t *testing.T) {
	searcher, err := NewBraveSearch("://not-an-address", "the-key", time.Second)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}

	_, err = searcher.Search(context.Background(), "golang", 5)
	if err == nil {
		t.Fatal("the search was allowed")
	}
	if !strings.Contains(err.Error(), "is not an address") {
		t.Errorf("the error %q does not say that the address is not one", err)
	}
}

// TestBraveSearchReportsAFailedRequest checks a server that does not answer.
func TestBraveSearchReportsAFailedRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	address := server.URL
	server.Close()

	searcher, err := NewBraveSearch(address, "the-key", time.Second)
	if err != nil {
		t.Fatalf("the searcher was not built: %v", err)
	}

	_, err = searcher.Search(context.Background(), "golang", 5)
	if err == nil {
		t.Fatal("the search was allowed")
	}
	if !strings.Contains(err.Error(), "the request failed") {
		t.Errorf("the error %q does not say that the request failed", err)
	}
}

// TestParseHTMLKeepsAtMostAHundredLinks checks the cap of the links of a
// page.
//
// A page of a site with a navigation of a hundred entries has a hundred
// links, and the model reads the text of the page: the links are the
// navigation of the site, not the content of the page.
func TestParseHTMLKeepsAtMostAHundredLinks(t *testing.T) {
	var b strings.Builder
	b.WriteString("<html><body>")
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&b, "<a href=\"/%d\">Link %d</a>", i, i)
	}
	b.WriteString("</body></html>")

	page := parseHTML([]byte(b.String()))
	if len(page.Links) != maxLinks {
		t.Errorf("the page holds %d links, want %d", len(page.Links), maxLinks)
	}
}

// TestParseHTMLDropsTheTextOfADroppedTagInsideALink checks that the text of
// a dropped tag is not part of the text of a link.
//
// A script inside a link is not the name of the link: the model would read
// it as the text of the page.
func TestParseHTMLDropsTheTextOfADroppedTagInsideALink(t *testing.T) {
	page := parseHTML([]byte(`<html><body><a href="/one">The <script>console.log("x")</script>link</a></body></html>`))

	if len(page.Links) != 1 {
		t.Fatalf("the page holds %d links, want 1", len(page.Links))
	}
	if page.Links[0].Text != "The link" {
		t.Errorf("the text of the link is %q, want %q", page.Links[0].Text, "The link")
	}
}

// TestAttribute checks the lookup of an attribute.
//
// The parser keeps the case of the attribute it found, and the lookup does
// not care about it.
func TestAttribute(t *testing.T) {
	page := parseHTML([]byte(`<html><body><a HREF="/one">The link</a></body></html>`))
	if len(page.Links) != 1 {
		t.Fatalf("the page holds %d links, want 1", len(page.Links))
	}
	if page.Links[0].Href != "/one" {
		t.Errorf("the target of the link is %q, want %q", page.Links[0].Href, "/one")
	}
}

// TestNeutralizeFenceIgnoresAnEmptyMarker checks that a marker that is not
// one does not change the text.
func TestNeutralizeFenceIgnoresAnEmptyMarker(t *testing.T) {
	const text = "the text of a third party"

	if got := NeutralizeFence(text, ""); got != text {
		t.Errorf("the text is %q, want %q", got, text)
	}
}
