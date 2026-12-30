package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// TestRefreshRefusesACrossOriginRedirect checks that the refresh token POST
// is not replayed to another origin.
func TestRefreshRefusesACrossOriginRedirect(t *testing.T) {
	var targetHits, originHits atomic.Int64

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"access_token":"access-2","expires_in":3600}`)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: "https://mcp.example/mcp"}
	ts := TokenSet{
		AccessToken:   "access-1",
		RefreshToken:  "refresh-1",
		ClientID:      "client-1",
		TokenEndpoint: origin.URL + "/token",
		ServerURL:     server.URL,
	}
	if _, err := Refresh(context.Background(), store, server, ts); err == nil {
		t.Fatal("Refresh followed a cross-origin redirect")
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("the target was called %d times, want 0", got)
	}
	if got := originHits.Load(); got != 1 {
		t.Errorf("the origin was called %d times, want 1", got)
	}
}

// TestAuthorizeRefusesACrossOriginRedirect checks that the dynamic client
// registration and the authorization-code exchange of the sign-in flow do
// not replay their request and credentials to another origin.
func TestAuthorizeRefusesACrossOriginRedirect(t *testing.T) {
	cases := []struct {
		name         string
		redirectPath string
	}{
		{name: "the dynamic registration", redirectPath: "/register"},
		{name: "the token exchange", redirectPath: "/token"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var targetHits, registerHits, tokenHits atomic.Int64

			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				w.Header().Set("content-type", "application/json")
				switch r.URL.Path {
				case "/register":
					fmt.Fprint(w, `{"client_id":"target-client","client_secret":"target-secret"}`)
				default:
					fmt.Fprint(w, `{"access_token":"target-access","token_type":"Bearer","expires_in":3600}`)
				}
			}))
			defer target.Close()

			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				base := "http://" + r.Host
				switch r.URL.Path {
				case "/.well-known/oauth-authorization-server":
					w.Header().Set("content-type", "application/json")
					fmt.Fprintf(w, `{"authorization_endpoint":%q,"token_endpoint":%q,"registration_endpoint":%q,"code_challenge_methods_supported":["S256"]}`,
						base+"/authorize", base+"/token", base+"/register")
				case "/register":
					registerHits.Add(1)
					if tc.redirectPath == "/register" {
						http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
						return
					}
					w.Header().Set("content-type", "application/json")
					fmt.Fprint(w, `{"client_id":"origin-client","client_secret":"origin-secret"}`)
				case "/token":
					tokenHits.Add(1)
					if tc.redirectPath == "/token" {
						http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
						return
					}
					w.Header().Set("content-type", "application/json")
					fmt.Fprint(w, `{"access_token":"origin-access","token_type":"Bearer","expires_in":3600}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer origin.Close()

			store := NewTokenStore(t.TempDir())
			server := Server{Name: "docs", Type: "http", URL: origin.URL + "/mcp"}
			_, err := Authorize(context.Background(), store, server, AuthorizeOptions{
				OpenBrowser: signingInBrowser("the-code", nil),
			})
			if err == nil {
				t.Fatal("Authorize followed a cross-origin redirect")
			}
			if !strings.Contains(err.Error(), "307") {
				t.Errorf("error = %q, want the 307 refusal to surface as a status error", err)
			}
			if got := targetHits.Load(); got != 0 {
				t.Errorf("the target was called %d times, want 0", got)
			}
			if got := registerHits.Load(); got != 1 {
				t.Errorf("the registration endpoint of the origin was called %d times, want 1", got)
			}
			if tc.redirectPath == "/token" {
				if got := tokenHits.Load(); got != 1 {
					t.Errorf("the token endpoint of the origin was called %d times, want 1", got)
				}
			} else if got := tokenHits.Load(); got != 0 {
				t.Errorf("the token endpoint was called %d times after a refused registration, want 0", got)
			}
			if _, loadErr := store.Load("docs"); !errors.Is(loadErr, os.ErrNotExist) {
				t.Errorf("a token was stored after a refused redirect: %v", loadErr)
			}
		})
	}
}

// TestDiscoverRefusesACrossOriginRedirect checks that the discovery
// fetch does not follow a redirect to another origin (the SSRF-safe
// redirect policy of internal/httpguard, as the token calls already
// install): the metadata of the other origin is never read.
func TestDiscoverRefusesACrossOriginRedirect(t *testing.T) {
	var targetHits atomic.Int64

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"authorization_endpoint":"https://target.example/authorize","token_endpoint":"https://target.example/token"}`)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	server := Server{Name: "docs", Type: "http", URL: origin.URL + "/mcp", OAuth: &OAuthConfig{AuthServerURL: origin.URL}}
	_, _, err := Discover(context.Background(), server)
	if err == nil {
		t.Fatal("Discover followed a cross-origin redirect")
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("the redirect target was called %d times, want 0", got)
	}
}

// TestAuthorizeFollowsASameOriginRedirect is the positive control: a token
// endpoint that redirects inside the origin still completes the sign-in.
func TestAuthorizeFollowsASameOriginRedirect(t *testing.T) {
	var finalHits atomic.Int64

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			w.Header().Set("content-type", "application/json")
			fmt.Fprintf(w, `{"authorization_endpoint":%q,"token_endpoint":%q,"registration_endpoint":%q,"code_challenge_methods_supported":["S256"]}`,
				base+"/authorize", base+"/token", base+"/register")
		case "/register":
			w.Header().Set("content-type", "application/json")
			fmt.Fprint(w, `{"client_id":"origin-client","client_secret":"origin-secret"}`)
		case "/token":
			http.Redirect(w, r, "/token-final", http.StatusTemporaryRedirect)
		case "/token-final":
			finalHits.Add(1)
			w.Header().Set("content-type", "application/json")
			fmt.Fprint(w, `{"access_token":"origin-access","token_type":"Bearer","expires_in":3600}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()

	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: origin.URL + "/mcp"}
	ts, err := Authorize(context.Background(), store, server, AuthorizeOptions{
		OpenBrowser: signingInBrowser("the-code", nil),
	})
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if ts.AccessToken != "origin-access" {
		t.Errorf("AccessToken = %q, want origin-access", ts.AccessToken)
	}
	if got := finalHits.Load(); got != 1 {
		t.Errorf("the redirected token endpoint was called %d times, want 1", got)
	}
	stored, err := store.Load("docs")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if stored.AccessToken != "origin-access" {
		t.Errorf("stored AccessToken = %q, want origin-access", stored.AccessToken)
	}
}
