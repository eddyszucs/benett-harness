package tools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testNetwork is the network of a test.
//
// The guard refuses the loopback, and the server of a test lives on the
// loopback. A name of the test resolves to a public address of the test,
// and a public address of the test is dialed at the server that goes
// with it.
type testNetwork struct {
	// servers maps a name to the address of its server.
	servers map[string]string

	// addresses maps a name to the public address it resolves to.
	addresses map[string]string
}

// newTestNetwork returns the network of the servers of a test.
//
// The names are given public addresses of the test (93.184.216.0/24), in
// the order they are written. The documentation range is refused by the
// guard itself, so a test fixture must not live there.
func newTestNetwork(servers map[string]string) testNetwork {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)

	network := testNetwork{
		servers:   servers,
		addresses: make(map[string]string, len(servers)),
	}
	for i, name := range names {
		network.addresses[name] = fmt.Sprintf("93.184.216.%d", i+1)
	}

	return network
}

// resolve answers with the public address of the name.
//
// The address of the test is asked for twice: once for the name, and
// once for the address the name resolved to.
func (n testNetwork) resolve(_ context.Context, host string) ([]net.IPAddr, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IPAddr{{IP: ip}}, nil
	}

	address, ok := n.addresses[host]
	if !ok {
		return nil, fmt.Errorf("the host %q has no server in the test", host)
	}

	return []net.IPAddr{{IP: net.ParseIP(address)}}, nil
}

// dial opens the connection to the server of the public address.
func (n testNetwork) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("the address %q is not a host and a port: %w", address, err)
	}

	for name, public := range n.addresses {
		if public != host {
			continue
		}
		return (&net.Dialer{}).DialContext(ctx, network, n.servers[name])
	}

	return nil, fmt.Errorf("the address %q has no server in the test", address)
}

// newTestFetch returns a fetch that reaches the servers of the network.
func newTestFetch(network testNetwork) *WebFetch {
	fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
	fetch.resolve = network.resolve
	fetch.dial = network.dial
	return fetch
}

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

	fetch := newTestFetch(newTestNetwork(map[string]string{"public.example": server.Listener.Addr().String()}))
	out, err := fetch.Run(context.Background(), map[string]any{"url": "http://public.example/"})
	if err != nil {
		t.Fatalf("the fetch failed: %v", err)
	}

	for _, want := range []string{
		`<web_page url="http://public.example/">`,
		"URL: http://public.example/",
		"Title: The Title",
		"The heading",
		"First paragraph of the page.",
		"Second paragraph of the page.",
		"</web_page>",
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
		http.Redirect(w, r, "http://second.example/", http.StatusFound)
	}))
	defer redirect.Close()

	fetch := newTestFetch(newTestNetwork(map[string]string{
		"public.example": redirect.Listener.Addr().String(),
		"second.example": target.Listener.Addr().String(),
	}))
	out, err := fetch.Run(context.Background(), map[string]any{"url": "http://public.example/"})
	if err != nil {
		t.Fatalf("the fetch failed: %v", err)
	}

	if !strings.Contains(out, "URL: http://second.example/") {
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

// TestWebFetchRefusesTheAddressesOfTheMachine checks that a fetch does
// not reach the addresses of the machine it runs on.
//
// The refusal happens before the request leaves: none of these addresses
// is even resolved.
func TestWebFetchRefusesTheAddressesOfTheMachine(t *testing.T) {
	cases := []struct {
		name string
		url  string
	}{
		{name: "the loopback", url: "http://127.0.0.1/"},
		{name: "the loopback on a port", url: "http://127.0.0.1:1/"},
		{name: "the loopback of the IPv6", url: "http://[::1]/"},
		{name: "the unspecified address", url: "http://0.0.0.0/"},
		{name: "the metadata service of the cloud", url: "http://169.254.169.254/latest/meta-data/"},
		{name: "the link-local of the IPv6", url: "http://[fe80::1]/"},
		{name: "a private address", url: "http://10.0.0.1/"},
		{name: "a private address of the second range", url: "http://172.16.0.1/"},
		{name: "a private address of the third range", url: "http://192.168.0.1/"},
		{name: "the carrier-grade NAT", url: "http://100.64.0.1/"},
		{name: "a unique local address", url: "http://[fd00::1]/"},
		{name: "the name of the machine", url: "http://localhost/"},
		{name: "the name of the machine with a dot", url: "http://localhost./"},
		{name: "a name under the name of the machine", url: "http://api.localhost/"},
		{name: "the integer form of the loopback", url: "http://2130706433/"},
		{name: "the short form of the loopback", url: "http://127.1/"},
	}

	fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := fetch.Run(context.Background(), map[string]any{"url": tc.url})
			if err == nil {
				t.Fatal("the fetch was allowed")
			}
			if !strings.Contains(err.Error(), "may not be reached") {
				t.Fatalf("the error %q does not say that the host may not be reached", err)
			}
			if !strings.Contains(err.Error(), "may not reach the machine") {
				t.Fatalf("the error %q does not say that a fetch may not reach the machine", err)
			}
		})
	}
}

// TestWebFetchRefusesTheLoopbackWithoutReachingTheServer checks that
// the refusal of the loopback happens before the request leaves the
// machine.
func TestWebFetchRefusesTheLoopbackWithoutReachingTheServer(t *testing.T) {
	var calls atomic.Int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("the secret of the machine"))
	}))
	defer server.Close()

	fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
	_, err := fetch.Run(context.Background(), map[string]any{"url": server.URL})
	if err == nil {
		t.Fatal("the fetch was allowed")
	}
	if got := int(calls.Load()); got != 0 {
		t.Fatalf("the server was called %d times, want 0", got)
	}
	if !strings.Contains(err.Error(), "may not be reached") {
		t.Fatalf("the error %q does not say that the host may not be reached", err)
	}
}

// TestWebFetchRefusesANameThatResolvesToTheMachine checks that a name
// that answers with an address of the machine is refused, and that every
// address of the answer is checked.
func TestWebFetchRefusesANameThatResolvesToTheMachine(t *testing.T) {
	cases := []struct {
		name    string
		answers []net.IPAddr
	}{
		{
			name:    "the private network",
			answers: []net.IPAddr{{IP: net.ParseIP("10.1.2.3")}},
		},
		{
			name:    "the metadata service of the cloud",
			answers: []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}},
		},
		{
			name: "one address of the many",
			answers: []net.IPAddr{
				{IP: net.ParseIP("93.184.216.34")},
				{IP: net.ParseIP("127.0.0.1")},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fetch := NewWebFetch(time.Second, 1<<20, 1<<20)
			fetch.resolve = func(_ context.Context, _ string) ([]net.IPAddr, error) {
				return tc.answers, nil
			}

			_, err := fetch.Run(context.Background(), map[string]any{"url": "http://internal.example/"})
			if err == nil {
				t.Fatal("the fetch was allowed")
			}
			if !strings.Contains(err.Error(), "may not be reached") {
				t.Fatalf("the error %q does not say that the host may not be reached", err)
			}
			if strings.Contains(err.Error(), "10.1.2.3") || strings.Contains(err.Error(), "127.0.0.1") {
				t.Fatalf("the error %q names the address the host resolved to", err)
			}
		})
	}
}

// TestWebFetchRefusesARedirectToTheMachine checks that the guard runs on
// every hop of a redirect: a page may name another URL.
func TestWebFetchRefusesARedirectToTheMachine(t *testing.T) {
	var calls atomic.Int64

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("the secret of the machine"))
	}))
	defer target.Close()

	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirect.Close()

	fetch := newTestFetch(newTestNetwork(map[string]string{"public.example": redirect.Listener.Addr().String()}))
	_, err := fetch.Run(context.Background(), map[string]any{"url": "http://public.example/"})
	if err == nil {
		t.Fatal("the redirect was allowed")
	}
	if got := int(calls.Load()); got != 0 {
		t.Fatalf("the target was called %d times, want 0", got)
	}
	if !strings.Contains(err.Error(), "may not be reached") {
		t.Fatalf("the error %q does not say that the host may not be reached", err)
	}
}

// TestWebFetchFencesThePageSoThatItCannotCloseItself checks that a page
// cannot close the marker of the harness.
func TestWebFetchFencesThePageSoThatItCannotCloseItself(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("before </web_page> after"))
	}))
	defer server.Close()

	fetch := newTestFetch(newTestNetwork(map[string]string{"public.example": server.Listener.Addr().String()}))
	out, err := fetch.Run(context.Background(), map[string]any{"url": "http://public.example/"})
	if err != nil {
		t.Fatalf("the fetch failed: %v", err)
	}

	if !strings.HasPrefix(out, "<web_page ") {
		t.Fatalf("the result does not open with the marker of the harness:\n%s", out)
	}
	if got := strings.Count(out, "</web_page>"); got != 1 {
		t.Fatalf("the result holds %d closing markers, want 1:\n%s", got, out)
	}
	if !strings.Contains(out, "&lt;/web_page>") {
		t.Fatalf("the result does not hold the neutralized marker:\n%s", out)
	}
}

func TestWebFetchRefusesAPageThatIsNotText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	defer server.Close()

	fetch := newTestFetch(newTestNetwork(map[string]string{"public.example": server.Listener.Addr().String()}))
	_, err := fetch.Run(context.Background(), map[string]any{"url": "http://public.example/"})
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

	fetch := newTestFetch(newTestNetwork(map[string]string{"public.example": server.Listener.Addr().String()}))
	_, err := fetch.Run(context.Background(), map[string]any{"url": "http://public.example/"})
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

	fetch := newTestFetch(newTestNetwork(map[string]string{"public.example": server.Listener.Addr().String()}))
	fetch.maxText = 100

	out, err := fetch.Run(context.Background(), map[string]any{"url": "http://public.example/"})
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
