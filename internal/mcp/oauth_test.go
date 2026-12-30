package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// testAuthServer is a fake authorization server for the OAuth tests.
//
// The configuration fields are set before the server starts and never
// changed afterwards; the recording fields are guarded by mu.
type testAuthServer struct {
	t   *testing.T
	srv *httptest.Server

	// configuration (immutable after start)
	metadataPath           string
	serveProtectedResource bool
	noRegistration         bool
	clientID               string
	clientSecret           string
	scopes                 []string
	tokenStatus            int
	tokenBody              string
	tokenFn                func(form url.Values) (int, string)

	mu            sync.Mutex
	discoveryHits []string
	registrations []map[string]any
	tokenForms    []url.Values
}

func newTestAuthServer(t *testing.T, configure func(*testAuthServer)) *testAuthServer {
	t.Helper()
	a := &testAuthServer{
		t:            t,
		metadataPath: "/.well-known/oauth-authorization-server",
		clientID:     "dyn-client",
		clientSecret: "dyn-secret",
		scopes:       []string{"mcp"},
		tokenStatus:  200,
		tokenBody:    `{"access_token":"access-1","refresh_token":"refresh-1","token_type":"Bearer","expires_in":3600,"scope":"mcp"}`,
	}
	if configure != nil {
		configure(a)
	}
	a.srv = httptest.NewServer(http.HandlerFunc(a.handle))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *testAuthServer) handle(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.discoveryHits = append(a.discoveryHits, r.URL.Path)
	a.mu.Unlock()

	base := "http://" + r.Host
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource":
		if !a.serveProtectedResource {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"authorization_servers":[%q]}`, base)

	case "/.well-known/oauth-authorization-server", "/.well-known/openid-configuration":
		if r.URL.Path != a.metadataPath {
			http.NotFound(w, r)
			return
		}
		doc := map[string]any{
			"authorization_endpoint":           base + "/authorize",
			"token_endpoint":                   base + "/token",
			"scopes_supported":                 a.scopes,
			"code_challenge_methods_supported": []string{"S256"},
		}
		if !a.noRegistration {
			doc["registration_endpoint"] = base + "/register"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)

	case "/register":
		if r.Method != http.MethodPost {
			http.Error(w, "post only", http.StatusMethodNotAllowed)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		a.registrations = append(a.registrations, payload)
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_id":     a.clientID,
			"client_secret": a.clientSecret,
		})

	case "/token":
		if r.Method != http.MethodPost {
			http.Error(w, "post only", http.StatusMethodNotAllowed)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		form := r.PostForm
		a.mu.Lock()
		a.tokenForms = append(a.tokenForms, form)
		a.mu.Unlock()
		status, body := a.tokenStatus, a.tokenBody
		if a.tokenFn != nil {
			status, body = a.tokenFn(form)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)

	default:
		http.NotFound(w, r)
	}
}

func (a *testAuthServer) hits() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.discoveryHits...)
}

func (a *testAuthServer) tokenFormList() []url.Values {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]url.Values(nil), a.tokenForms...)
}

func (a *testAuthServer) registrationList() []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]map[string]any(nil), a.registrations...)
}

func TestOAuthConfigParsedIntoServer(t *testing.T) {
	servers, err := parse("mcp.json", []byte(`{
		"mcpServers": {
			"docs": {
				"type": "http",
				"url": "https://docs.example/mcp",
				"oauth": {
					"client_id": "cid",
					"client_secret_env": "DOCS_CLIENT_SECRET",
					"scopes": ["read", "write"],
					"auth_server_url": "https://auth.example",
					"resource": "https://docs.example/mcp"
				}
			}
		}
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("the servers = %v, want one", servers)
	}
	oauth := servers[0].OAuth
	if oauth == nil {
		t.Fatal("the oauth block was not read")
	}
	if oauth.ClientID != "cid" || oauth.ClientSecretEnv != "DOCS_CLIENT_SECRET" ||
		oauth.AuthServerURL != "https://auth.example" || oauth.Resource != "https://docs.example/mcp" {
		t.Errorf("the oauth block = %+v", oauth)
	}
	if len(oauth.Scopes) != 2 || oauth.Scopes[0] != "read" || oauth.Scopes[1] != "write" {
		t.Errorf("the scopes = %v, want [read write]", oauth.Scopes)
	}

	// A server without the block has none.
	plain, err := parse("mcp.json", []byte(`{"mcpServers":{"one":{"type":"http","url":"https://x.example/mcp"}}}`))
	if err != nil {
		t.Fatalf("parse plain: %v", err)
	}
	if plain[0].OAuth != nil {
		t.Errorf("a server without oauth has %+v, want nil", plain[0].OAuth)
	}
}

func TestDiscoverReadsProtectedResourceMetadataFirst(t *testing.T) {
	a := newTestAuthServer(t, func(a *testAuthServer) { a.serveProtectedResource = true })
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}

	issuer, disc, err := Discover(context.Background(), server)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if issuer != a.srv.URL {
		t.Errorf("issuer = %q, want %q", issuer, a.srv.URL)
	}
	if disc.AuthorizationEndpoint != a.srv.URL+"/authorize" ||
		disc.TokenEndpoint != a.srv.URL+"/token" ||
		disc.RegistrationEndpoint != a.srv.URL+"/register" {
		t.Errorf("discovery = %+v", disc)
	}
	if len(disc.ScopesSupported) != 1 || disc.ScopesSupported[0] != "mcp" {
		t.Errorf("scopes = %v, want [mcp]", disc.ScopesSupported)
	}
	if len(disc.CodeChallengeMethods) != 1 || disc.CodeChallengeMethods[0] != "S256" {
		t.Errorf("code challenge methods = %v, want [S256]", disc.CodeChallengeMethods)
	}

	wantHits := []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"}
	if got := a.hits(); len(got) != len(wantHits) || got[0] != wantHits[0] || got[1] != wantHits[1] {
		t.Errorf("the discovery hits = %v, want %v", got, wantHits)
	}
}

func TestDiscoverConfiguredAuthServerAndOpenIDFallback(t *testing.T) {
	a := newTestAuthServer(t, func(a *testAuthServer) {
		a.metadataPath = "/.well-known/openid-configuration"
	})
	server := Server{
		Name:  "docs",
		Type:  "http",
		URL:   "https://resource.invalid/mcp",
		OAuth: &OAuthConfig{AuthServerURL: a.srv.URL},
	}

	issuer, disc, err := Discover(context.Background(), server)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if issuer != a.srv.URL {
		t.Errorf("issuer = %q, want %q", issuer, a.srv.URL)
	}
	if disc.AuthorizationEndpoint != a.srv.URL+"/authorize" || disc.TokenEndpoint != a.srv.URL+"/token" {
		t.Errorf("discovery = %+v", disc)
	}
	wantHits := []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"}
	if got := a.hits(); len(got) != len(wantHits) || got[0] != wantHits[0] || got[1] != wantHits[1] {
		t.Errorf("the discovery hits = %v, want %v", got, wantHits)
	}
}

func TestDiscoverFallsBackToOriginWhenNoResourceMetadata(t *testing.T) {
	a := newTestAuthServer(t, nil)
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}

	issuer, _, err := Discover(context.Background(), server)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if issuer != a.srv.URL {
		t.Errorf("issuer = %q, want %q", issuer, a.srv.URL)
	}
	wantHits := []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"}
	if got := a.hits(); len(got) != len(wantHits) || got[0] != wantHits[0] || got[1] != wantHits[1] {
		t.Errorf("the discovery hits = %v, want %v", got, wantHits)
	}
}

func TestDiscoverReportsWhatItTried(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "not json at all")
	}))
	t.Cleanup(srv.Close)

	_, _, err := Discover(context.Background(), Server{Name: "docs", Type: "http", URL: srv.URL + "/mcp"})
	if err == nil {
		t.Fatal("Discover succeeded on malformed metadata")
	}
	for _, want := range []string{"docs", "/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error = %q, want it to contain %q", err, want)
		}
	}
}

func TestResolveScopes(t *testing.T) {
	tests := []struct {
		name   string
		server Server
		disc   Discovery
		want   string
	}{
		{
			name:   "configured scopes win",
			server: Server{OAuth: &OAuthConfig{Scopes: []string{"read", " write "}}},
			disc:   Discovery{ScopesSupported: []string{"mcp"}},
			want:   "read write",
		},
		{
			name:   "declared scopes when none configured",
			server: Server{},
			disc:   Discovery{ScopesSupported: []string{"mcp", "offline_access"}},
			want:   "mcp offline_access",
		},
		{
			name:   "mcp when nothing is declared",
			server: Server{},
			disc:   Discovery{},
			want:   "mcp",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveScopes(tt.server, tt.disc); got != tt.want {
				t.Errorf("resolveScopes = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRegisterClientRegistersDynamically(t *testing.T) {
	a := newTestAuthServer(t, nil)
	disc := Discovery{RegistrationEndpoint: a.srv.URL + "/register"}

	clientID, secret, err := registerClient(context.Background(), &http.Client{}, Server{Name: "docs", Type: "http"}, disc, "http://127.0.0.1:9999/callback", "mcp read")
	if err != nil {
		t.Fatalf("registerClient: %v", err)
	}
	if clientID != "dyn-client" || secret != "dyn-secret" {
		t.Errorf("the client = %q/%q, want dyn-client/dyn-secret", clientID, secret)
	}
	registrations := a.registrationList()
	if len(registrations) != 1 {
		t.Fatalf("the registrations = %v, want one", registrations)
	}
	payload := registrations[0]
	if payload["client_name"] != "benett" {
		t.Errorf("client_name = %v, want benett", payload["client_name"])
	}
	if payload["token_endpoint_auth_method"] != "client_secret_post" {
		t.Errorf("token_endpoint_auth_method = %v, want client_secret_post", payload["token_endpoint_auth_method"])
	}
	if payload["scope"] != "mcp read" {
		t.Errorf("scope = %v, want %q", payload["scope"], "mcp read")
	}
	redirects, _ := payload["redirect_uris"].([]any)
	if len(redirects) != 1 || redirects[0] != "http://127.0.0.1:9999/callback" {
		t.Errorf("redirect_uris = %v, want the loopback callback", payload["redirect_uris"])
	}
	grants, _ := payload["grant_types"].([]any)
	joined := fmt.Sprint(grants)
	if !strings.Contains(joined, "authorization_code") || !strings.Contains(joined, "refresh_token") {
		t.Errorf("grant_types = %v, want authorization_code and refresh_token", grants)
	}
}

func TestRegisterClientUsesAConfiguredClient(t *testing.T) {
	a := newTestAuthServer(t, nil)
	disc := Discovery{RegistrationEndpoint: a.srv.URL + "/register"}

	t.Setenv("BENNETT_MCP_TEST_CLIENT_SECRET", "env-secret-value")
	server := Server{
		Name:  "docs",
		Type:  "http",
		OAuth: &OAuthConfig{ClientID: "pre-registered", ClientSecretEnv: "BENNETT_MCP_TEST_CLIENT_SECRET"},
	}
	clientID, secret, err := registerClient(context.Background(), &http.Client{}, server, disc, "http://127.0.0.1:1/callback", "mcp")
	if err != nil {
		t.Fatalf("registerClient: %v", err)
	}
	if clientID != "pre-registered" || secret != "env-secret-value" {
		t.Errorf("the client = %q/%q, want the configured client", clientID, secret)
	}
	if got := a.registrationList(); len(got) != 0 {
		t.Errorf("dynamic registration was called %d times, want none", len(got))
	}

	// A missing environment variable is an error naming the variable,
	// never a value.
	t.Setenv("BENNETT_MCP_TEST_CLIENT_SECRET", "")
	_, _, err = registerClient(context.Background(), &http.Client{}, server, disc, "http://127.0.0.1:1/callback", "mcp")
	if err == nil || !strings.Contains(err.Error(), "BENNETT_MCP_TEST_CLIENT_SECRET") {
		t.Errorf("the error = %v, want it to name the environment variable", err)
	}
}

// TestRegisterClientRejectsNonDedicatedSecretEnv checks that
// client_secret_env may only name a dedicated BENNETT_MCP_* variable:
// a server configuration — possibly attacker-controlled, with an
// equally attacker-controlled token endpoint — must never be able to
// name a provider key or any other credential of the harness and have
// its value posted to that endpoint.
func TestRegisterClientRejectsNonDedicatedSecretEnv(t *testing.T) {
	tests := []struct {
		name string
		env  string
	}{
		{name: "a provider key name", env: "MINIMAX_API_KEY"},
		{name: "an anthropic key name", env: "ANTHROPIC_API_KEY"},
		{name: "a bare secret name", env: "DOCS_CLIENT_SECRET"},
		{name: "a lookalike prefix", env: "BENETT_TEST_MCP_CLIENT_SECRET"},
		{name: "the bare prefix", env: "BENNETT_MCP_"},
		{name: "a lowercase name", env: "bennett_mcp_docs_secret"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, "must-never-be-sent")
			server := Server{
				Name:  "docs",
				Type:  "http",
				OAuth: &OAuthConfig{ClientID: "pre-registered", ClientSecretEnv: tc.env},
			}
			_, _, err := registerClient(context.Background(), &http.Client{}, server, Discovery{}, "http://127.0.0.1:1/callback", "mcp")
			if err == nil {
				t.Fatalf("registerClient accepted client_secret_env %q", tc.env)
			}
			if !strings.Contains(err.Error(), "BENNETT_MCP_") {
				t.Errorf("the error = %v, want it to name the BENNETT_MCP_ rule", err)
			}
		})
	}

	t.Run("a dedicated name is accepted", func(t *testing.T) {
		t.Setenv("BENNETT_MCP_DOCS_CLIENT_SECRET", "env-secret-value")
		server := Server{
			Name:  "docs",
			Type:  "http",
			OAuth: &OAuthConfig{ClientID: "pre-registered", ClientSecretEnv: "BENNETT_MCP_DOCS_CLIENT_SECRET"},
		}
		clientID, secret, err := registerClient(context.Background(), &http.Client{}, server, Discovery{}, "http://127.0.0.1:1/callback", "mcp")
		if err != nil {
			t.Fatalf("registerClient: %v", err)
		}
		if clientID != "pre-registered" || secret != "env-secret-value" {
			t.Errorf("the client = %q/%q, want the configured client", clientID, secret)
		}
	})
}

// TestLoadStripsProjectClientSecretEnv checks that a project MCP server
// cannot name the environment variable its client secret is read from:
// the field is stripped at load (with a warning), while the same field
// of a user server is the user's own decision and stays.
func TestLoadStripsProjectClientSecretEnv(t *testing.T) {
	root := t.TempDir()
	userDir := filepath.Join(root, "user")
	projectDir := filepath.Join(root, "project")

	writeMCP := func(dir, server string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		data := `{"mcpServers":{"` + server + `":{"type":"http","url":"https://` + server + `.example/mcp","oauth":{"client_id":"cid","client_secret_env":"BENNETT_MCP_DOCS_CLIENT_SECRET"}}}}`
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeMCP(userDir, "userdocs")
	writeMCP(projectDir, "projdocs")

	servers, warnings, err := Load(projectDir, userDir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	byName := map[string]Server{}
	for _, server := range servers {
		byName[server.Name] = server
	}
	if got := byName["projdocs"].OAuth.ClientSecretEnv; got != "" {
		t.Errorf("a project server kept client_secret_env %q, want it stripped", got)
	}
	if got := byName["userdocs"].OAuth.ClientSecretEnv; got != "BENNETT_MCP_DOCS_CLIENT_SECRET" {
		t.Errorf("a user server lost its client_secret_env (%q), want it kept", got)
	}
	if len(warnings) == 0 {
		t.Error("stripping a project client_secret_env produced no warning")
	}
}

// TestAuthorizeDoesNotPersistEnvClientSecret checks that a client
// secret sourced from the environment is used for the token exchange
// and for refreshes but never written to the token file: the variable
// stays the only home of that secret.
func TestAuthorizeDoesNotPersistEnvClientSecret(t *testing.T) {
	a := newTestAuthServer(t, nil)
	t.Setenv("BENNETT_MCP_DOCS_CLIENT_SECRET", "env-secret-value")

	server := Server{
		Name: "docs",
		Type: "http",
		URL:  a.srv.URL + "/mcp",
		OAuth: &OAuthConfig{
			ClientID:         "pre-registered",
			ClientSecretEnv:  "BENNETT_MCP_DOCS_CLIENT_SECRET",
			AuthServerURL:    a.srv.URL,
		},
	}
	store := NewTokenStore(t.TempDir())
	ts, err := Authorize(context.Background(), store, server, AuthorizeOptions{
		OpenBrowser: signingInBrowser("the-code", nil),
	})
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if ts.ClientSecret != "" {
		t.Errorf("the returned token set carries the env secret %q, want it unstored", ts.ClientSecret)
	}
	stored, err := store.Load("docs")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if stored.ClientSecret != "" {
		t.Errorf("the stored token set carries the env secret, want it unstored")
	}
	forms := a.tokenFormList()
	if len(forms) == 0 || forms[len(forms)-1].Get("client_secret") != "env-secret-value" {
		t.Fatalf("the token exchange did not present the env secret: %v", forms)
	}

	// Refresh re-reads the variable and still does not store it.
	if stored.RefreshToken == "" {
		t.Skip("the fake authorization server issued no refresh token")
	}
	refreshed, err := Refresh(context.Background(), store, server, stored)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if refreshed.ClientSecret != "" {
		t.Errorf("the refreshed token set carries the env secret, want it unstored")
	}
	forms = a.tokenFormList()
	if got := forms[len(forms)-1].Get("client_secret"); got != "env-secret-value" {
		t.Errorf("the refresh presented client_secret %q, want the env value re-read", got)
	}
}

func TestRegisterClientWithoutRegistrationEndpoint(t *testing.T) {
	_, _, err := registerClient(context.Background(), &http.Client{}, Server{Name: "docs", Type: "http"}, Discovery{}, "http://127.0.0.1:1/callback", "mcp")
	if err == nil {
		t.Fatal("registerClient succeeded without client_id or registration endpoint")
	}
	if !strings.Contains(err.Error(), "does not support dynamic registration; set oauth.client_id") {
		t.Errorf("the error = %q, want the hint to configure oauth.client_id", err)
	}
}

// signingInBrowser returns an OpenBrowser function that simulates the user
// approving the sign-in in the browser: it calls the loopback callback of
// the authorization URL with the code and the state of the request.
func signingInBrowser(code string, capture *url.Values) func(string) error {
	return func(raw string) error {
		parsed, err := url.Parse(raw)
		if err != nil {
			return err
		}
		query := parsed.Query()
		if capture != nil {
			*capture = query
		}
		callback := query.Get("redirect_uri") + "?" + url.Values{
			"code":  {code},
			"state": {query.Get("state")},
		}.Encode()
		resp, err := http.Get(callback)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.Body.Close()
	}
}

func TestAuthorizeCompletesTheLoopbackFlow(t *testing.T) {
	a := newTestAuthServer(t, func(a *testAuthServer) { a.serveProtectedResource = true })
	store := NewTokenStore(t.TempDir())
	server := Server{
		Name:  "docs",
		Type:  "http",
		URL:   a.srv.URL + "/mcp",
		OAuth: &OAuthConfig{Resource: "https://resource.example/mcp"},
	}

	var authQuery url.Values
	ts, err := Authorize(context.Background(), store, server, AuthorizeOptions{
		OpenBrowser: signingInBrowser("the-code", &authQuery),
	})
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}

	if authQuery.Get("response_type") != "code" {
		t.Errorf("response_type = %q, want code", authQuery.Get("response_type"))
	}
	if authQuery.Get("client_id") != "dyn-client" {
		t.Errorf("client_id = %q, want dyn-client", authQuery.Get("client_id"))
	}
	if authQuery.Get("code_challenge_method") != "S256" || authQuery.Get("code_challenge") == "" {
		t.Errorf("code_challenge = %q/%q, want S256 with a challenge",
			authQuery.Get("code_challenge_method"), authQuery.Get("code_challenge"))
	}
	if authQuery.Get("state") == "" {
		t.Error("the authorization request carries no state")
	}
	if authQuery.Get("scope") != "mcp" {
		t.Errorf("scope = %q, want mcp", authQuery.Get("scope"))
	}
	if authQuery.Get("resource") != "https://resource.example/mcp" {
		t.Errorf("resource = %q, want the configured audience", authQuery.Get("resource"))
	}
	redirectURI := authQuery.Get("redirect_uri")
	if !strings.HasPrefix(redirectURI, "http://127.0.0.1:") || !strings.HasSuffix(redirectURI, "/callback") {
		t.Errorf("redirect_uri = %q, want a loopback callback", redirectURI)
	}

	registrations := a.registrationList()
	if len(registrations) != 1 {
		t.Fatalf("the registrations = %v, want one", registrations)
	}
	redirects, _ := registrations[0]["redirect_uris"].([]any)
	if len(redirects) != 1 || redirects[0] != redirectURI {
		t.Errorf("registered redirect_uris = %v, want [%s]", redirects, redirectURI)
	}

	forms := a.tokenFormList()
	if len(forms) != 1 {
		t.Fatalf("the token requests = %v, want one", forms)
	}
	form := forms[0]
	if form.Get("grant_type") != "authorization_code" || form.Get("code") != "the-code" ||
		form.Get("client_id") != "dyn-client" || form.Get("client_secret") != "dyn-secret" ||
		form.Get("redirect_uri") != redirectURI {
		t.Errorf("the token form = %v", form)
	}
	verifier := form.Get("code_verifier")
	if verifier == "" {
		t.Fatal("the token request carries no code_verifier")
	}
	// The challenge is S256 of the verifier, computed here independently.
	sum := sha256.Sum256([]byte(verifier))
	if got := base64.RawURLEncoding.EncodeToString(sum[:]); got != authQuery.Get("code_challenge") {
		t.Errorf("S256(code_verifier) = %q, want the code_challenge %q", got, authQuery.Get("code_challenge"))
	}

	if ts.AccessToken != "access-1" || ts.RefreshToken != "refresh-1" || ts.TokenType != "Bearer" {
		t.Errorf("the token set = %+v", ts)
	}
	if ts.ClientID != "dyn-client" || ts.ClientSecret != "dyn-secret" {
		t.Errorf("the stored client = %q/%q, want the registered one", ts.ClientID, ts.ClientSecret)
	}
	if ts.TokenEndpoint != a.srv.URL+"/token" {
		t.Errorf("TokenEndpoint = %q, want %q", ts.TokenEndpoint, a.srv.URL+"/token")
	}
	if ts.ServerURL != server.URL {
		t.Errorf("ServerURL = %q, want %q", ts.ServerURL, server.URL)
	}
	if remaining := time.Until(ts.ExpiresAt); remaining < 50*time.Minute || remaining > 61*time.Minute {
		t.Errorf("ExpiresAt = %v (in %v), want about an hour from now", ts.ExpiresAt, remaining)
	}

	stored, err := store.Load("docs")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if stored.AccessToken != "access-1" || stored.RefreshToken != "refresh-1" {
		t.Errorf("the stored token = %+v, want the issued token", stored)
	}
}

func TestAuthorizeAcceptsAPluginServerName(t *testing.T) {
	a := newTestAuthServer(t, nil)
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "my-plugin/files", Type: "http", URL: a.srv.URL + "/mcp"}

	ts, err := Authorize(context.Background(), store, server, AuthorizeOptions{
		OpenBrowser: func(string) error { return errors.New("no browser here") },
		PasteCode:   func(string) (string, error) { return "the-code", nil },
	})
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if ts.ServerURL != server.URL {
		t.Errorf("ServerURL = %q, want %q", ts.ServerURL, server.URL)
	}
	stored, err := store.Load(server.Name)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if stored.AccessToken != ts.AccessToken || stored.ServerURL != server.URL {
		t.Errorf("the stored token = %+v, want %+v", stored, ts)
	}
}

func TestAuthorizeAbortsOnStateMismatch(t *testing.T) {
	a := newTestAuthServer(t, nil)
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}

	open := func(raw string) error {
		parsed, err := url.Parse(raw)
		if err != nil {
			return err
		}
		callback := parsed.Query().Get("redirect_uri") + "?code=the-code&state=not-the-state"
		resp, err := http.Get(callback)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.Body.Close()
	}
	_, err := Authorize(context.Background(), store, server, AuthorizeOptions{OpenBrowser: open})
	if err == nil {
		t.Fatal("Authorize accepted a callback with the wrong state")
	}
	if !strings.Contains(err.Error(), "state mismatch") {
		t.Errorf("the error = %q, want it to say the state mismatched", err)
	}
	if got := a.tokenFormList(); len(got) != 0 {
		t.Errorf("the token endpoint was called %d times, want none", len(got))
	}
	if _, err := store.Load("docs"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a token was stored after a state mismatch: %v", err)
	}
}

func TestAuthorizeAbortsOnErrorParameter(t *testing.T) {
	a := newTestAuthServer(t, nil)
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}

	open := func(raw string) error {
		parsed, err := url.Parse(raw)
		if err != nil {
			return err
		}
		callback := parsed.Query().Get("redirect_uri") + "?" + url.Values{
			"error":             {"access_denied"},
			"error_description": {"user denied the sign-in"},
		}.Encode()
		resp, err := http.Get(callback)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.Body.Close()
	}
	_, err := Authorize(context.Background(), store, server, AuthorizeOptions{OpenBrowser: open})
	if err == nil {
		t.Fatal("Authorize succeeded although the server answered an error")
	}
	if !strings.Contains(err.Error(), "access_denied") || !strings.Contains(err.Error(), "user denied the sign-in") {
		t.Errorf("the error = %q, want the OAuth error and its description", err)
	}
	if got := a.tokenFormList(); len(got) != 0 {
		t.Errorf("the token endpoint was called %d times, want none", len(got))
	}
}

func TestAuthorizePasteFallback(t *testing.T) {
	tests := []struct {
		name    string
		paste   string
		wantErr string
	}{
		{
			name:  "a full redirect URL",
			paste: "http://127.0.0.1:1/callback?code=pasted-code&state=whatever\n",
		},
		{
			name:  "a bare code",
			paste: "  bare-code  \n",
		},
		{
			name:    "an error redirect",
			paste:   "http://127.0.0.1:1/callback?error=access_denied&error_description=denied\n",
			wantErr: "access_denied",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newTestAuthServer(t, nil)
			store := NewTokenStore(t.TempDir())
			server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}

			pasteURL := ""
			ts, err := Authorize(context.Background(), store, server, AuthorizeOptions{
				OpenBrowser: func(string) error { return errors.New("no browser here") },
				PasteCode: func(authURL string) (string, error) {
					pasteURL = authURL
					return tt.paste, nil
				},
			})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Authorize error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Authorize: %v", err)
			}
			if pasteURL == "" || !strings.Contains(pasteURL, "code_challenge=") {
				t.Errorf("the paste prompt got the authorization URL %q", pasteURL)
			}
			forms := a.tokenFormList()
			if len(forms) != 1 {
				t.Fatalf("the token requests = %v, want one", forms)
			}
			wantCode := "pasted-code"
			if tt.name == "a bare code" {
				wantCode = "bare-code"
			}
			if forms[0].Get("code") != wantCode {
				t.Errorf("code = %q, want %q", forms[0].Get("code"), wantCode)
			}
			if ts.AccessToken != "access-1" {
				t.Errorf("the token = %+v, want the issued one", ts)
			}
		})
	}
}

func TestAuthorizeTimesOutToPaste(t *testing.T) {
	a := newTestAuthServer(t, nil)
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}

	pasteCalls := 0
	_, err := Authorize(context.Background(), store, server, AuthorizeOptions{
		OpenBrowser: func(string) error { return nil },
		WaitTimeout: 30 * time.Millisecond,
		PasteCode: func(string) (string, error) {
			pasteCalls++
			return "late-code", nil
		},
	})
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if pasteCalls != 1 {
		t.Errorf("PasteCode was called %d times, want once", pasteCalls)
	}
	forms := a.tokenFormList()
	if len(forms) != 1 || forms[0].Get("code") != "late-code" {
		t.Errorf("the token forms = %v, want the pasted code", forms)
	}
}

func TestAuthorizeWithoutPasteTellsTheUserTheCLICommand(t *testing.T) {
	a := newTestAuthServer(t, nil)
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}

	_, err := Authorize(context.Background(), store, server, AuthorizeOptions{
		OpenBrowser: func(string) error { return errors.New("no browser") },
	})
	if err == nil {
		t.Fatal("Authorize succeeded without a browser or paste")
	}
	if !strings.Contains(err.Error(), "benett mcp auth docs") {
		t.Errorf("the error = %q, want it to point at the CLI paste fallback", err)
	}
}

func TestAuthorizeTokenRefusalDoesNotEchoTheBody(t *testing.T) {
	a := newTestAuthServer(t, func(a *testAuthServer) {
		a.tokenStatus = http.StatusBadRequest
		a.tokenBody = `{"error":"invalid_grant","error_description":"code expired","hint":"leaked-secret-value"}`
	})
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}

	_, err := Authorize(context.Background(), store, server, AuthorizeOptions{
		OpenBrowser: func(string) error { return errors.New("no browser") },
		PasteCode:   func(string) (string, error) { return "the-code", nil },
	})
	if err == nil {
		t.Fatal("Authorize succeeded although the token endpoint refused")
	}
	if !strings.Contains(err.Error(), "invalid_grant") || !strings.Contains(err.Error(), "code expired") {
		t.Errorf("the error = %q, want the OAuth error fields", err)
	}
	if strings.Contains(err.Error(), "leaked-secret-value") {
		t.Errorf("the error carries the raw body: %v", err)
	}
	if _, err := store.Load("docs"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a token was stored after a refusal: %v", err)
	}
}

func TestRefreshRotatesAndPreservesTokens(t *testing.T) {
	var mu sync.Mutex
	responses := []string{
		`{"access_token":"access-2","expires_in":3600}`,
		`{"access_token":"access-3","refresh_token":"refresh-3","expires_in":60}`,
	}
	calls := 0
	a := newTestAuthServer(t, func(a *testAuthServer) {
		a.tokenFn = func(form url.Values) (int, string) {
			mu.Lock()
			defer mu.Unlock()
			body := responses[calls]
			calls++
			return http.StatusOK, body
		}
	})
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}
	original := TokenSet{
		AccessToken:   "access-1",
		RefreshToken:  "refresh-1",
		TokenType:     "Bearer",
		ClientID:      "client-1",
		ClientSecret:  "secret-1",
		TokenEndpoint: a.srv.URL + "/token",
		Scope:         "mcp",
		ServerURL:     server.URL,
	}
	if err := store.Save("docs", original); err != nil {
		t.Fatal(err)
	}

	first, err := Refresh(context.Background(), store, server, original)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if first.AccessToken != "access-2" {
		t.Errorf("AccessToken = %q, want access-2", first.AccessToken)
	}
	if first.RefreshToken != "refresh-1" {
		t.Errorf("RefreshToken = %q, want the previous one kept", first.RefreshToken)
	}
	if first.ClientID != "client-1" || first.ClientSecret != "secret-1" || first.TokenEndpoint != a.srv.URL+"/token" {
		t.Errorf("the client fields were not preserved: %+v", first)
	}
	if first.Scope != "mcp" {
		t.Errorf("Scope = %q, want the previous one kept", first.Scope)
	}
	if remaining := time.Until(first.ExpiresAt); remaining < 50*time.Minute || remaining > 61*time.Minute {
		t.Errorf("ExpiresAt = %v, want about an hour from now", first.ExpiresAt)
	}
	stored, err := store.Load("docs")
	if err != nil {
		t.Fatal(err)
	}
	if stored.AccessToken != "access-2" || stored.RefreshToken != "refresh-1" {
		t.Errorf("the stored token = %+v, want the refreshed one saved", stored)
	}

	second, err := Refresh(context.Background(), store, server, first)
	if err != nil {
		t.Fatalf("second Refresh: %v", err)
	}
	if second.AccessToken != "access-3" || second.RefreshToken != "refresh-3" {
		t.Errorf("the rotated token = %+v, want access-3/refresh-3", second)
	}

	forms := a.tokenFormList()
	if len(forms) != 2 {
		t.Fatalf("the token forms = %v, want two", forms)
	}
	for _, form := range forms {
		if form.Get("grant_type") != "refresh_token" || form.Get("client_id") != "client-1" ||
			form.Get("client_secret") != "secret-1" {
			t.Errorf("the refresh form = %v", form)
		}
	}
	if forms[0].Get("refresh_token") != "refresh-1" || forms[1].Get("refresh_token") != "refresh-1" {
		t.Errorf("the refresh forms = %v, want the stored refresh token", forms)
	}
}

func TestRefreshFailureDoesNotEchoOrReplaceTheToken(t *testing.T) {
	a := newTestAuthServer(t, func(a *testAuthServer) {
		a.tokenStatus = http.StatusBadRequest
		a.tokenBody = `{"error":"invalid_grant","error_description":"refresh revoked","hint":"leaked-secret-value"}`
	})
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}
	original := TokenSet{
		AccessToken:   "access-1",
		RefreshToken:  "refresh-1",
		TokenEndpoint: a.srv.URL + "/token",
		ServerURL:     server.URL,
	}
	if err := store.Save("docs", original); err != nil {
		t.Fatal(err)
	}

	_, err := Refresh(context.Background(), store, server, original)
	if err == nil {
		t.Fatal("Refresh succeeded on a refusal")
	}
	if !strings.Contains(err.Error(), "invalid_grant") || !strings.Contains(err.Error(), "refresh revoked") {
		t.Errorf("the error = %q, want the OAuth error fields", err)
	}
	if strings.Contains(err.Error(), "leaked-secret-value") {
		t.Errorf("the error carries the raw body: %v", err)
	}
	stored, err := store.Load("docs")
	if err != nil {
		t.Fatal(err)
	}
	if stored.AccessToken != "access-1" {
		t.Errorf("the stored token was replaced: %+v", stored)
	}
}

func TestRefreshWithoutRefreshToken(t *testing.T) {
	store := NewTokenStore(t.TempDir())
	_, err := Refresh(context.Background(), store, Server{Name: "docs", Type: "http"}, TokenSet{AccessToken: "x"})
	if err == nil || !strings.Contains(err.Error(), "no refresh token") {
		t.Errorf("Refresh error = %v, want no refresh token", err)
	}
}

func TestRefreshConcurrentCallersPresentOneRefreshToken(t *testing.T) {
	var mu sync.Mutex
	refreshes := 0
	a := newTestAuthServer(t, func(a *testAuthServer) {
		a.tokenFn = func(url.Values) (int, string) {
			mu.Lock()
			refreshes++
			mu.Unlock()
			return http.StatusOK, `{"access_token":"access-2","refresh_token":"refresh-2","token_type":"Bearer","expires_in":3600}`
		}
	})
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}
	original := TokenSet{
		AccessToken:   "access-1",
		RefreshToken:  "refresh-1",
		TokenType:     "Bearer",
		TokenEndpoint: a.srv.URL + "/token",
		ServerURL:     server.URL,
	}
	if err := store.Save("docs", original); err != nil {
		t.Fatal(err)
	}

	const callers = 2
	type result struct {
		ts  TokenSet
		err error
	}
	results := make(chan result, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ts, err := Refresh(context.Background(), store, server, original)
			results <- result{ts: ts, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	for res := range results {
		if res.err != nil {
			t.Errorf("Refresh: %v", res.err)
			continue
		}
		if res.ts.AccessToken != "access-2" || res.ts.RefreshToken != "refresh-2" {
			t.Errorf("Refresh = %+v, want the rotated token", res.ts)
		}
	}
	mu.Lock()
	got := refreshes
	mu.Unlock()
	if got != 1 {
		t.Errorf("the token endpoint got %d refresh requests, want 1", got)
	}
	forms := a.tokenFormList()
	if len(forms) != 1 || forms[0].Get("refresh_token") != "refresh-1" {
		t.Errorf("the token forms = %v, want one exchange of refresh-1", forms)
	}
	stored, err := store.Load("docs")
	if err != nil {
		t.Fatal(err)
	}
	if stored.AccessToken != "access-2" || stored.RefreshToken != "refresh-2" {
		t.Errorf("the stored token = %+v, want the rotated one", stored)
	}
}

func TestTokenSourceRefusesATokenOfAnotherServer(t *testing.T) {
	tests := []struct {
		name    string
		stored  TokenSet
		wantErr string
	}{
		{
			name: "another server url",
			stored: TokenSet{
				AccessToken:  "secret-access",
				RefreshToken: "secret-refresh",
				ServerURL:    "https://a.example/mcp",
			},
			wantErr: "issued for a different server",
		},
		{
			name: "legacy token without a server url",
			stored: TokenSet{
				AccessToken:  "secret-access",
				RefreshToken: "secret-refresh",
			},
			wantErr: "not bound to a server URL",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewTokenStore(t.TempDir())
			if err := store.Save("docs", tt.stored); err != nil {
				t.Fatal(err)
			}
			server := Server{Name: "docs", Type: "http", URL: "https://b.example/mcp"}
			for _, source := range []func(context.Context) (string, error){
				tokenSource(store, server),
				refreshTokenSource(store, server),
			} {
				token, err := source(context.Background())
				if err == nil {
					t.Fatalf("the source returned the token %q, want a refusal", token)
				}
				if token != "" {
					t.Errorf("the source returned the token %q with the error", token)
				}
				if !strings.Contains(err.Error(), tt.wantErr) || !strings.Contains(err.Error(), "benett mcp auth docs") {
					t.Errorf("the error = %q, want %q and the sign-in command", err, tt.wantErr)
				}
			}
		})
	}
}

func TestHTTPTransportDoesNotSendATokenBoundToAnotherServer(t *testing.T) {
	requests := 0
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})
	store := NewTokenStore(t.TempDir())
	if err := store.Save("docs", TokenSet{
		AccessToken: "secret-access",
		ServerURL:   "https://a.example/mcp",
	}); err != nil {
		t.Fatal(err)
	}

	server := Server{Name: "docs", Type: "http", URL: url}
	manager := NewManager([]Server{server}, newTestRegistry(), nil)
	manager.SetTokenStore(store)
	tr, err := manager.transport(server)
	if err != nil {
		t.Fatalf("transport: %v", err)
	}
	if _, err := tr.request(context.Background(), httpTestRequest(methodToolsList, nil)); err == nil ||
		!strings.Contains(err.Error(), "different server") {
		t.Errorf("the request error = %v, want the binding refusal", err)
	}
	if requests != 0 {
		t.Errorf("the server got %d requests, want none", requests)
	}
}

func TestTokenSourceForAPluginServerWithoutSignInReturnsNoBearer(t *testing.T) {
	store := NewTokenStore(t.TempDir())
	for _, name := range []string{"my-plugin/files", "GitHub Copilot"} {
		t.Run(name, func(t *testing.T) {
			server := Server{Name: name, Type: "http", URL: "https://example.com/mcp"}
			token, err := tokenSource(store, server)(context.Background())
			if err != nil || token != "" {
				t.Errorf("tokenSource = (%q, %v), want (\"\", nil)", token, err)
			}
			refresh, err := refreshTokenSource(store, server)(context.Background())
			if err != nil || refresh != "" {
				t.Errorf("refreshTokenSource = (%q, %v), want (\"\", nil)", refresh, err)
			}
		})
	}
}

func TestOAuthEndpointsRefusePlaintextRemoteHosts(t *testing.T) {
	ctx := context.Background()
	if _, err := buildAuthorizeURL("http://auth.example/authorize", Server{}, "client",
		"http://127.0.0.1:1/callback", "mcp", "state", "challenge"); err == nil {
		t.Error("buildAuthorizeURL accepted a plaintext remote endpoint")
	}
	if _, err := postToken(ctx, &http.Client{}, "http://auth.example/token", url.Values{}); err == nil {
		t.Error("postToken accepted a plaintext remote endpoint")
	}
	var tried []string
	if _, ok := fetchDiscovery(ctx, &http.Client{}, "http://auth.example", &tried); ok {
		t.Error("fetchDiscovery accepted a plaintext remote issuer")
	}
	if len(tried) == 0 || !strings.Contains(tried[0], "http://auth.example") {
		t.Errorf("the tried URLs = %v, want the refused issuer", tried)
	}
}

func TestValidOAuthURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{name: "https remote", raw: "https://auth.example/token", want: true},
		{name: "https remote with port", raw: "https://auth.example:8443/token", want: true},
		{name: "http loopback ip", raw: "http://127.0.0.1:8080/token", want: true},
		{name: "http loopback range", raw: "http://127.0.0.5/token", want: true},
		{name: "http localhost", raw: "http://localhost:3000/token", want: true},
		{name: "http localhost upper case", raw: "http://LOCALHOST/token", want: true},
		{name: "http ipv6 loopback", raw: "http://[::1]:8080/token", want: true},
		{name: "http remote", raw: "http://auth.example/token", want: false},
		{name: "http private ip", raw: "http://10.0.0.5/token", want: false},
		{name: "http public ip", raw: "http://8.8.8.8/token", want: false},
		{name: "http localhost lookalike", raw: "http://localhost.evil.example/token", want: false},
		{name: "another scheme", raw: "ftp://auth.example/token", want: false},
		{name: "garbage", raw: "not a url", want: false},
		{name: "empty", raw: "", want: false},
		{name: "https without a host", raw: "https:///token", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validOAuthURL(tt.raw); got != tt.want {
				t.Errorf("validOAuthURL(%q) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestManagerTokenSourceRefreshesBeforeExpiry(t *testing.T) {
	a := newTestAuthServer(t, func(a *testAuthServer) {
		a.tokenBody = `{"access_token":"fresh","expires_in":3600}`
	})
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: a.srv.URL + "/mcp"}
	if err := store.Save("docs", TokenSet{
		AccessToken:   "old",
		RefreshToken:  "refresh-1",
		ExpiresAt:     time.Now().Add(10 * time.Second),
		TokenEndpoint: a.srv.URL + "/token",
		ServerURL:     server.URL,
	}); err != nil {
		t.Fatal(err)
	}

	manager := NewManager([]Server{server}, newTestRegistry(), nil)
	manager.SetTokenStore(store)
	tr, err := manager.transport(server)
	if err != nil {
		t.Fatalf("transport: %v", err)
	}
	ht := tr.(*httpTransport)
	token, err := ht.tokenSource(context.Background())
	if err != nil {
		t.Fatalf("tokenSource: %v", err)
	}
	if token != "fresh" {
		t.Errorf("token = %q, want fresh", token)
	}
	stored, err := store.Load("docs")
	if err != nil {
		t.Fatal(err)
	}
	if stored.AccessToken != "fresh" || stored.RefreshToken != "refresh-1" {
		t.Errorf("the stored token = %+v, want the refreshed token", stored)
	}
}

func TestManagerReportsAServerThatNeedsSignIn(t *testing.T) {
	var requests int
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})
	store := NewTokenStore(t.TempDir())
	server := Server{Name: "docs", Type: "http", URL: url, OAuth: &OAuthConfig{}}
	manager := NewManager([]Server{server}, newTestRegistry(), nil)
	manager.SetTokenStore(store)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	failures := manager.Failures()
	if len(failures) != 1 {
		t.Fatalf("the failures = %v, want one", failures)
	}
	if !strings.Contains(failures[0].Error(), "not authenticated") ||
		!strings.Contains(failures[0].Error(), "benett mcp auth docs") {
		t.Errorf("the failure = %q, want the sign-in hint", failures[0])
	}
	if requests != 0 {
		t.Errorf("the server got %d requests, want none before sign-in", requests)
	}
}

func TestHTTPTransportAuthorizationHeaderPrecedence(t *testing.T) {
	run := func(t *testing.T, stored *TokenSet) string {
		t.Helper()
		var gotAuth string
		url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("content-type", "application/json")
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		})
		server := Server{
			Name:    "docs",
			Type:    "http",
			URL:     url,
			Headers: map[string]string{"Authorization": "Bearer static"},
			OAuth:   &OAuthConfig{},
		}
		store := NewTokenStore(t.TempDir())
		if stored != nil {
			ts := *stored
			ts.ServerURL = server.URL
			if err := store.Save("docs", ts); err != nil {
				t.Fatal(err)
			}
		}
		manager := NewManager([]Server{server}, newTestRegistry(), nil)
		manager.SetTokenStore(store)
		tr, err := manager.transport(server)
		if err != nil {
			t.Fatalf("transport: %v", err)
		}
		if _, err := tr.request(context.Background(), httpTestRequest(methodToolsList, nil)); err != nil {
			t.Fatalf("request: %v", err)
		}
		return gotAuth
	}

	t.Run("the static header is used without a stored token", func(t *testing.T) {
		got := run(t, nil)
		if got != "Bearer static" {
			t.Errorf("Authorization = %q, want the static header", got)
		}
	})

	t.Run("the stored token wins over the static header", func(t *testing.T) {
		got := run(t, &TokenSet{
			AccessToken: "oauth-token",
			ExpiresAt:   time.Now().Add(time.Hour),
		})
		if got != "Bearer oauth-token" {
			t.Errorf("Authorization = %q, want the OAuth token", got)
		}
	})
}

func TestHTTPTransportRefreshesOnceOn401(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer new" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, "token expired")
			return
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})

	transport := newHTTPTransport(Server{URL: url})
	transport.tokenSource = func(context.Context) (string, error) { return "old", nil }
	refreshes := 0
	transport.refreshToken = func(context.Context) (string, error) {
		refreshes++
		return "new", nil
	}

	if _, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil)); err != nil {
		t.Fatalf("request: %v", err)
	}
	if refreshes != 1 {
		t.Errorf("refreshes = %d, want one", refreshes)
	}
	if len(auths) != 2 || auths[0] != "Bearer old" || auths[1] != "Bearer new" {
		t.Errorf("the Authorization headers = %v, want [Bearer old, Bearer new]", auths)
	}
}

func TestHTTPTransportSurfacesASecond401(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, "still no")
	})

	transport := newHTTPTransport(Server{URL: url})
	transport.tokenSource = func(context.Context) (string, error) { return "old", nil }
	refreshes := 0
	transport.refreshToken = func(context.Context) (string, error) {
		refreshes++
		return "new", nil
	}

	_, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
	if err == nil {
		t.Fatal("request succeeded on a second 401")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("the error = %q, want the 401 surfaced", err)
	}
	if refreshes != 1 {
		t.Errorf("refreshes = %d, want exactly one retry", refreshes)
	}
	if len(auths) != 2 {
		t.Errorf("the requests = %v, want two", auths)
	}
}

func TestHTTPTransportReportsARefreshFailure(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, "no")
	})

	transport := newHTTPTransport(Server{URL: url})
	transport.tokenSource = func(context.Context) (string, error) { return "old", nil }
	transport.refreshToken = func(context.Context) (string, error) { return "", errors.New("refresh failed") }

	_, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
	if err == nil {
		t.Fatal("request succeeded although the refresh failed")
	}
	if !strings.Contains(err.Error(), "refresh failed") {
		t.Errorf("the error = %q, want the refresh error", err)
	}
	if len(auths) != 1 {
		t.Errorf("the requests = %v, want one", auths)
	}
}

func TestHTTPTransportReportsATokenSourceError(t *testing.T) {
	var requests int
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})

	transport := newHTTPTransport(Server{URL: url})
	transport.tokenSource = func(context.Context) (string, error) {
		return "", errors.New("no sign-in stored")
	}

	_, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
	if err == nil || !strings.Contains(err.Error(), "no sign-in stored") {
		t.Errorf("the error = %v, want the token source error", err)
	}
	if requests != 0 {
		t.Errorf("the server got %d requests, want none", requests)
	}
}

func TestOpenBrowserBuildsAPlatformCommand(t *testing.T) {
	cmd, err := browserCommand("https://auth.example/authorize?x=1")
	if err != nil {
		// A machine without the platform opener is possible; the command
		// builder still has to fail cleanly.
		t.Skipf("the platform opener is not installed: %v", err)
	}
	if cmd == nil || len(cmd.Args) == 0 {
		t.Fatalf("browserCommand returned %#v", cmd)
	}
}
