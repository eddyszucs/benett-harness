package httpguard

import (
	"errors"
	"net/http"
	"net/url"
	"testing"
)

// redirectTarget builds the request a redirect hop would make to rawURL.
func redirectTarget(t *testing.T, rawURL string) *http.Request {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	return &http.Request{URL: parsed}
}

func TestCheckRedirect(t *testing.T) {
	origin := redirectTarget(t, "https://api.example.com/v1/messages")

	cases := []struct {
		name string
		next string
		want error
	}{
		{name: "same origin another path", next: "https://api.example.com/v1/other", want: nil},
		{name: "same origin with the default port spelled out", next: "https://api.example.com:443/v1/messages", want: nil},
		{name: "the scheme and host are matched without case", next: "HTTPS://API.EXAMPLE.COM/v1/messages", want: nil},
		{name: "another port", next: "https://api.example.com:8443/v1/messages", want: http.ErrUseLastResponse},
		{name: "another scheme on the default port", next: "http://api.example.com/v1/messages", want: http.ErrUseLastResponse},
		{name: "another host", next: "https://evil.example.com/v1/messages", want: http.ErrUseLastResponse},
		{name: "a sibling subdomain", next: "https://api.example.com.evil.example/v1/messages", want: http.ErrUseLastResponse},
		{name: "a non-http scheme", next: "file:///etc/passwd", want: http.ErrUseLastResponse},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckRedirect(redirectTarget(t, tc.next), []*http.Request{origin})
			if !errors.Is(got, tc.want) {
				t.Errorf("CheckRedirect = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCheckRedirectCapsTheHops(t *testing.T) {
	origin := redirectTarget(t, "https://api.example.com/v1/messages")
	next := redirectTarget(t, "https://api.example.com/v1/next")

	if err := CheckRedirect(next, []*http.Request{origin}); err != nil {
		t.Errorf("CheckRedirect at 1 hop = %v, want nil", err)
	}

	via := make([]*http.Request, MaxRedirects)
	for i := range via {
		via[i] = origin
	}
	if err := CheckRedirect(next, via); err != nil {
		t.Errorf("CheckRedirect at %d hops = %v, want nil", MaxRedirects, err)
	}

	via = append(via, origin)
	if got := CheckRedirect(next, via); !errors.Is(got, http.ErrUseLastResponse) {
		t.Errorf("CheckRedirect at %d hops = %v, want %v", MaxRedirects+1, got, http.ErrUseLastResponse)
	}
}

// TestCheckRedirectMatchesTheDefaultPortOfHTTP checks that port 80 is the
// same origin as an http URL without an explicit port, as 443 is for https.
func TestCheckRedirectMatchesTheDefaultPortOfHTTP(t *testing.T) {
	origin := redirectTarget(t, "http://api.example.com/v1/messages")

	if err := CheckRedirect(redirectTarget(t, "http://api.example.com:80/v1/messages"), []*http.Request{origin}); err != nil {
		t.Errorf("CheckRedirect to the default http port = %v, want nil", err)
	}
	if got := CheckRedirect(redirectTarget(t, "http://api.example.com:443/v1/messages"), []*http.Request{origin}); !errors.Is(got, http.ErrUseLastResponse) {
		t.Errorf("CheckRedirect to another port = %v, want %v", got, http.ErrUseLastResponse)
	}
}
