package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebFetchReadsTheTextOfAPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>The Title</title><style>body { color: red }</style></head>
<body>
<nav><a href="/menu">Menu</a></nav>
<main>
<h1>The heading</h1>
<p>First paragraph of the page.</p>
<p>Second paragraph of the page.</p>
<script>console.log("not text")</script>
</main>
<footer>the footer</footer>
</body>
</html>`))
	}))
	defer server.Close()

	fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
	out, err := fetch.Run(context.Background(), map[string]any{"url": server.URL})
	if err != nil {
		t.Fatalf("the fetch failed: %v", err)
	}

	for _, want := range []string{
		"URL: " + server.URL,
		"Title: The Title",
		"The heading",
		"First paragraph of the page.",
		"Second paragraph of the page.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("the result does not hold %q:\n%s", want, out)
		}
	}

	for _, unwanted := range []string{"console.log", "color: red", "the footer", "Menu"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("the result holds %q, which it should not:\n%s", unwanted, out)
		}
	}
}

func TestWebFetchFollowsTheRedirects(t *testing.T) {
	var target = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("the page"))
	}))
	defer target.Close()

	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirect.Close()

	fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
	out, err := fetch.Run(context.Background(), map[string]any{"url": redirect.URL})
	if err != nil {
		t.Fatalf("the fetch failed: %v", err)
	}

	if !strings.Contains(out, "URL: "+target.URL) {
		t.Fatalf("the result does not name the URL that answered:\n%s", out)
	}
	if !strings.Contains(out, "the page") {
		t.Fatalf("the result does not hold the text of the page:\n%s", out)
	}
}

func TestWebFetchRefusesWhatItMustRefuse(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{name: "a file of the machine", url: "file:///etc/passwd", want: "only http and https"},
		{name: "no scheme", url: "example.com", want: "no scheme"},
		{name: "no host", url: "http://", want: "no host"},
	}

	fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := fetch.Run(context.Background(), map[string]any{"url": tc.url})
			if err == nil {
				t.Fatal("the fetch was allowed")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("the error %q does not hold %q", err, tc.want)
			}
		})
	}
}

func TestWebFetchRefusesAPageThatIsNotText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	defer server.Close()

	fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
	_, err := fetch.Run(context.Background(), map[string]any{"url": server.URL})
	if err == nil {
		t.Fatal("the fetch was allowed")
	}
	if !strings.Contains(err.Error(), "image/png") {
		t.Fatalf("the error %q does not name the content type", err)
	}
}

func TestWebFetchReportsTheStatusOfTheServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer server.Close()

	fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
	_, err := fetch.Run(context.Background(), map[string]any{"url": server.URL})
	if err == nil {
		t.Fatal("the fetch was allowed")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Fatalf("the error %q does not hold the status", err)
	}
}

func TestWebFetchCutsTheTextAndSaysIt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("a", 500)))
	}))
	defer server.Close()

	fetch := NewWebFetch(time.Second, 1<<20, 100)
	out, err := fetch.Run(context.Background(), map[string]any{"url": server.URL})
	if err != nil {
		t.Fatalf("the fetch failed: %v", err)
	}
	if !strings.Contains(out, "cut at 100 characters") {
		t.Fatalf("the result does not say that the text was cut:\n%s", out)
	}
}

func TestWebFetchNeedsAnURL(t *testing.T) {
	fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
	if _, err := fetch.Run(context.Background(), map[string]any{}); err == nil {
		t.Fatal("the fetch without an URL was allowed")
	}
}

func TestParseHTMLKeepsTheTitleAndTheLinks(t *testing.T) {
	page := parseHTML([]byte(`<!doctype html>
<html>
<head><title>A page</title></head>
<body>
<p>Some text.</p>
<p><a href="https://example.com/one">The first link</a> and <a href="/two">the second</a>.</p>
</body>
</html>`))

	if page.Title != "A page" {
		t.Fatalf("the title is %q, want %q", page.Title, "A page")
	}
	if !strings.Contains(page.Text, "Some text.") {
		t.Fatalf("the text is %q, want it to hold the paragraph", page.Text)
	}
	if len(page.Links) != 2 {
		t.Fatalf("the page has %d links, want 2", len(page.Links))
	}
	if page.Links[0].Href != "https://example.com/one" {
		t.Fatalf("the first link is %q, want %q", page.Links[0].Href, "https://example.com/one")
	}
	if page.Links[0].Text != "The first link" {
		t.Fatalf("the text of the first link is %q, want %q", page.Links[0].Text, "The first link")
	}
}

func TestParseHTMLDropsTheEmptyLines(t *testing.T) {
	page := parseHTML([]byte("<html><body><p>One</p>\n\n\n<p>Two</p></body></html>"))

	if page.Text != "One\nTwo" {
		t.Fatalf("the text is %q, want %q", page.Text, "One\nTwo")
	}
}
