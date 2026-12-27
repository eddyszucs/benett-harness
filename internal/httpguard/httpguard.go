// Package httpguard holds the redirect policy of the HTTP clients that carry
// credentials.
//
// A client that sends an API key or a session token must not follow a
// redirect to another origin: Go strips Authorization on a cross-origin hop
// but copies custom headers such as x-api-key, and a server that answers 307
// can make the client replay its body and its secrets against a host of the
// server's choosing. The clients of the providers, the MCP transport, the
// OAuth token endpoints and the search API install CheckRedirect.
package httpguard

import (
	"net/http"
	"net/url"
	"strings"
)

// MaxRedirects is the number of redirect hops one request may follow.
const MaxRedirects = 10

// CheckRedirect refuses every redirect that leaves the origin of the first
// request or chains more than MaxRedirects hops. It is meant for the
// CheckRedirect field of an http.Client.
//
// Same-origin means the scheme, the hostname and the effective port (the
// explicit port, or 80 for http and 443 for https) of the target equal those
// of the first request. A target whose scheme is not http or https is refused
// as well.
//
// Every refusal returns http.ErrUseLastResponse and never a custom error.
// With that sentinel http.Client.Do returns the 3xx response together with a
// nil error, which every callsite already turns into a non-retryable status
// error and closes the body. The provider clients classify the refusal by
// the response status, so a truncated 3xx body is non-retryable too. A custom
// error would instead surface from Do as
// a transport failure: the provider retry classifies a transport failure as
// retryable, so the same refused redirect would be requested again up to the
// attempt budget. Returning the 3xx response keeps the refusal to exactly one
// request.
func CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > MaxRedirects {
		return http.ErrUseLastResponse
	}
	if len(via) == 0 || req == nil || req.URL == nil || via[0] == nil || via[0].URL == nil {
		return http.ErrUseLastResponse
	}
	if !sameOrigin(via[0].URL, req.URL) {
		return http.ErrUseLastResponse
	}
	return nil
}

// sameOrigin reports whether two URLs share the scheme, the hostname and the
// effective port.
func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	schemeA := strings.ToLower(a.Scheme)
	schemeB := strings.ToLower(b.Scheme)
	if schemeA != schemeB {
		return false
	}
	if schemeA != "http" && schemeA != "https" {
		return false
	}
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

// effectivePort returns the explicit port of a URL, or the default port of
// its scheme.
func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	}
	return ""
}
