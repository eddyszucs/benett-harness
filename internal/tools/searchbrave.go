// The Brave Search API.
//
// The key belongs to the user: it comes from the environment, and the
// configuration only names the variable that holds it. The key never
// reaches a log, a transcript or a file, and it is never put in a URL.
//
// The API is a plain GET with a JSON answer, which is why the search of
// this harness is the one that works with every provider.

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/httpguard"
)

const (
	// DefaultBraveSearchURL is the address of the Brave Search API.
	DefaultBraveSearchURL = "https://api.search.brave.com/res/v1/web/search"

	// DefaultBraveKeyEnv is the environment variable that holds the key
	// of the Brave Search API.
	DefaultBraveKeyEnv = "BRAVE_SEARCH_API_KEY"

	// DefaultSearchTimeout is how long a search may take.
	DefaultSearchTimeout = 15 * time.Second

	// maxSearchBody is how many bytes of the answer are read.
	maxSearchBody = 1 << 20
)

// BraveSearch asks the Brave Search API for the pages that match a query.
type BraveSearch struct {
	baseURL string
	key     string
	client  *http.Client
}

var _ Searcher = (*BraveSearch)(nil)

// NewBraveSearch returns a searcher over the Brave Search API.
//
// A key that is empty is refused: a search without a key is a request that
// cannot be answered, and the harness says so instead of pretending to
// search.
func NewBraveSearch(baseURL, key string, timeout time.Duration) (*BraveSearch, error) {
	if strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("brave search: the key is empty")
	}
	if baseURL == "" {
		baseURL = DefaultBraveSearchURL
	}
	if timeout <= 0 {
		timeout = DefaultSearchTimeout
	}

	return &BraveSearch{
		baseURL: baseURL,
		key:     key,
		client:  &http.Client{Timeout: timeout, CheckRedirect: httpguard.CheckRedirect},
	}, nil
}

// braveAnswer is the part of the answer of the API that the harness reads.
type braveAnswer struct {
	Web struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Description string `json:"description"`
		} `json:"results"`
	} `json:"web"`
}

// Search returns the hits of a query.
func (b *BraveSearch) Search(ctx context.Context, query string, count int) ([]Hit, error) {
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("brave search: the query is empty")
	}
	if count <= 0 {
		count = DefaultSearchResults
	}

	endpoint, err := url.Parse(b.baseURL)
	if err != nil {
		return nil, fmt.Errorf("brave search: %q is not an address: %w", b.baseURL, err)
	}

	params := endpoint.Query()
	params.Set("q", query)
	params.Set("count", strconv.Itoa(count))
	endpoint.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("brave search: build the request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", b.key)
	req.Header.Set("User-Agent", fetchUserAgent)

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("brave search: the request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("brave search: the server answered %s", resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchBody))
	if err != nil {
		return nil, fmt.Errorf("brave search: read the answer: %w", err)
	}

	var answer braveAnswer
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("brave search: the answer is not the JSON of the API: %w", err)
	}

	hits := make([]Hit, 0, len(answer.Web.Results))
	for _, result := range answer.Web.Results {
		hits = append(hits, Hit{
			Title:   result.Title,
			URL:     result.URL,
			Snippet: result.Description,
		})
	}

	return hits, nil
}
