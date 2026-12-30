package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/httpguard"
)

// The limits of the OAuth flow.
const (
	// discoveryTimeout bounds one metadata or registration request.
	discoveryTimeout = 10 * time.Second

	// authorizeTimeout is how long the loopback callback is awaited
	// before the paste-the-code fallback is offered.
	authorizeTimeout = 120 * time.Second

	// maxOAuthBodyBytes is the largest metadata or token response read.
	maxOAuthBodyBytes = 64 * 1024
)

// Discovery is the OAuth metadata of an authorization server.
type Discovery struct {
	// AuthorizationEndpoint is where the browser sign-in starts.
	AuthorizationEndpoint string

	// TokenEndpoint is where a code or a refresh token becomes a token.
	TokenEndpoint string

	// RegistrationEndpoint is where a client registers dynamically. It is
	// optional.
	RegistrationEndpoint string

	// ScopesSupported are the scopes the server declares. Empty when it
	// declares none.
	ScopesSupported []string

	// CodeChallengeMethods are the PKCE methods the server declares.
	CodeChallengeMethods []string
}

// resourceMetadata is the protected-resource metadata of an MCP server
// (RFC 9728): the list of authorization servers that issue its tokens.
type resourceMetadata struct {
	AuthorizationServers []string `json:"authorization_servers"`
}

// metadataDocument is the authorization-server metadata (RFC 8414 and the
// OpenID Connect discovery document). Unknown fields are ignored.
type metadataDocument struct {
	AuthorizationEndpoint         string   `json:"authorization_endpoint"`
	TokenEndpoint                 string   `json:"token_endpoint"`
	RegistrationEndpoint          string   `json:"registration_endpoint"`
	ScopesSupported               []string `json:"scopes_supported"`
	CodeChallengeMethodsSupported []string `json:"code_challenge_methods_supported"`
}

// tokenResponse is the answer of a token endpoint.
type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int64  `json:"expires_in"`
	RefreshToken     string `json:"refresh_token"`
	Scope            string `json:"scope"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// Discover finds the authorization server of an MCP server and reads its
// metadata.
//
// With an oauth.auth_server_url the configured issuer is used directly.
// Otherwise the protected-resource metadata of the MCP server is read first
// and its first authorization server is used; when that is absent the origin
// of the MCP server is tried as the issuer. For an issuer the metadata is
// fetched from /.well-known/oauth-authorization-server and then from
// /.well-known/openid-configuration. A candidate that does not answer with a
// 2xx JSON document that carries both endpoints is skipped, and the final
// error names every URL that was tried.
func Discover(ctx context.Context, server Server) (string, Discovery, error) {
	// Discovery runs through the SSRF-safe redirect policy of
	// internal/httpguard like the token calls: a metadata document
	// that redirects to another origin (a private or link-local host
	// included) is refused, never followed.
	client := &http.Client{Timeout: discoveryTimeout, CheckRedirect: httpguard.CheckRedirect}
	var tried []string

	configured := ""
	if server.OAuth != nil {
		configured = strings.TrimSpace(server.OAuth.AuthServerURL)
	}

	if configured == "" {
		origin := urlOrigin(server.URL)
		if origin != "" {
			resourceURL := origin + "/.well-known/oauth-protected-resource"
			tried = append(tried, resourceURL)
			data, err := getJSON(ctx, client, resourceURL)
			if err == nil {
				var meta resourceMetadata
				if json.Unmarshal(data, &meta) == nil {
					for _, candidate := range meta.AuthorizationServers {
						candidate = strings.TrimSpace(candidate)
						if candidate == "" {
							continue
						}
						if disc, ok := fetchDiscovery(ctx, client, candidate, &tried); ok {
							return candidate, disc, nil
						}
						break
					}
				}
			}
		}
	}

	issuer := configured
	if issuer == "" {
		issuer = urlOrigin(server.URL)
	}
	if issuer == "" {
		return "", Discovery{}, fmt.Errorf("the MCP server %q has no http URL to discover OAuth from", server.Name)
	}
	if disc, ok := fetchDiscovery(ctx, client, issuer, &tried); ok {
		return issuer, disc, nil
	}
	return "", Discovery{}, fmt.Errorf(
		"could not discover the OAuth authorization server of the MCP server %q (tried %s)",
		server.Name, strings.Join(tried, ", "))
}

// fetchDiscovery tries the well-known metadata URLs of an issuer in order.
//
// A candidate that would send credentials over plaintext to a remote host is
// skipped before any request is made, and so is a metadata document whose
// authorization or token endpoint fails the same rule.
func fetchDiscovery(ctx context.Context, client *http.Client, issuer string, tried *[]string) (Discovery, bool) {
	base := strings.TrimRight(issuer, "/")
	if !validOAuthURL(base) {
		*tried = append(*tried, issuer)
		return Discovery{}, false
	}
	for _, suffix := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		candidate := base + suffix
		*tried = append(*tried, candidate)
		if !validOAuthURL(candidate) {
			continue
		}
		data, err := getJSON(ctx, client, candidate)
		if err != nil {
			continue
		}
		var doc metadataDocument
		if err := json.Unmarshal(data, &doc); err != nil {
			continue
		}
		authorizationEndpoint := strings.TrimSpace(doc.AuthorizationEndpoint)
		tokenEndpoint := strings.TrimSpace(doc.TokenEndpoint)
		if authorizationEndpoint == "" || tokenEndpoint == "" {
			continue
		}
		if !validOAuthURL(authorizationEndpoint) || !validOAuthURL(tokenEndpoint) {
			continue
		}
		return Discovery{
			AuthorizationEndpoint: authorizationEndpoint,
			TokenEndpoint:         tokenEndpoint,
			RegistrationEndpoint:  strings.TrimSpace(doc.RegistrationEndpoint),
			ScopesSupported:       doc.ScopesSupported,
			CodeChallengeMethods:  doc.CodeChallengeMethodsSupported,
		}, true
	}
	return Discovery{}, false
}

// getJSON reads a JSON document from a URL. Any non-2xx answer is an error.
func getJSON(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GET %s answered %s", rawURL, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxOAuthBodyBytes))
}

// urlOrigin returns scheme://host of a URL, or "" when it is not an http(s)
// URL with a host.
func urlOrigin(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return scheme + "://" + parsed.Host
}

// validHTTPURL reports whether raw is an absolute http or https URL.
func validHTTPURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return false
	}
	return parsed.Scheme == "http" || parsed.Scheme == "https"
}

// validOAuthURL reports whether raw is a URL an OAuth credential may be sent
// to.
//
// https is accepted for any host. Plain http is accepted only for a loopback
// host (localhost, 127.0.0.0/8 or ::1): the authorization code, its verifier,
// the client secret and the refresh token must not cross the network in the
// clear, while a loopback authorization server is a local server the user
// runs and its traffic never leaves the machine.
func validOAuthURL(raw string) bool {
	if !validHTTPURL(raw) {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		return true
	case "http":
	default:
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// resolveScopes returns the scope string to request: the configured scopes,
// else the scopes the server declares, else "mcp".
func resolveScopes(server Server, disc Discovery) string {
	if server.OAuth != nil && len(server.OAuth.Scopes) > 0 {
		var scopes []string
		for _, scope := range server.OAuth.Scopes {
			if scope = strings.TrimSpace(scope); scope != "" {
				scopes = append(scopes, scope)
			}
		}
		if len(scopes) > 0 {
			return strings.Join(scopes, " ")
		}
	}
	var declared []string
	for _, scope := range disc.ScopesSupported {
		if scope = strings.TrimSpace(scope); scope != "" {
			declared = append(declared, scope)
		}
	}
	if len(declared) > 0 {
		return strings.Join(declared, " ")
	}
	return "mcp"
}

// registrationRequest is the body of a dynamic client registration (RFC
// 7591).
type registrationRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	Scope                   string   `json:"scope,omitempty"`
}

// registrationResponse is the answer of a registration endpoint.
type registrationResponse struct {
	ClientID         string `json:"client_id"`
	ClientSecret     string `json:"client_secret"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// registerClient returns the client id and secret for a flow.
//
// A configured client_id is used and its secret read from the environment
// variable named by client_secret_env. Without one, the registration
// endpoint of the discovery document is called; when there is none either,
// the server cannot be used without a configured client.
func registerClient(ctx context.Context, client *http.Client, server Server, disc Discovery, redirectURI, scope string) (string, string, error) {
	if server.OAuth != nil && strings.TrimSpace(server.OAuth.ClientID) != "" {
		clientID := strings.TrimSpace(server.OAuth.ClientID)
		secret, _, err := envClientSecret(server)
		if err != nil {
			return "", "", err
		}
		return clientID, secret, nil
	}

	if disc.RegistrationEndpoint == "" {
		return "", "", fmt.Errorf("the MCP server %q does not support dynamic registration; set oauth.client_id", server.Name)
	}

	body, err := json.Marshal(registrationRequest{
		ClientName:              "benett",
		RedirectURIs:            []string{redirectURI},
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		TokenEndpointAuthMethod: "client_secret_post",
		Scope:                   scope,
	})
	if err != nil {
		return "", "", fmt.Errorf("encode the client registration: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, disc.RegistrationEndpoint, bytes.NewReader(body))
	if err != nil {
		return "", "", fmt.Errorf("register the client: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("register the client: %w", err)
	}
	defer resp.Body.Close()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxOAuthBodyBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var answer registrationResponse
		_ = json.Unmarshal(data, &answer)
		return "", "", fmt.Errorf("the registration endpoint refused the client: %s",
			oauthErrorDetail(resp.Status, answer.Error, answer.ErrorDescription))
	}
	if readErr != nil {
		return "", "", fmt.Errorf("register the client: %w", readErr)
	}
	var answer registrationResponse
	if err := json.Unmarshal(data, &answer); err != nil {
		return "", "", fmt.Errorf("register the client: parse the answer: %w", err)
	}
	if strings.TrimSpace(answer.ClientID) == "" {
		errText := oauthErrorDetail(resp.Status, answer.Error, answer.ErrorDescription)
		if errText == "" {
			errText = "the answer carries no client_id"
		}
		return "", "", fmt.Errorf("the registration endpoint refused the client: %s", errText)
	}
	return answer.ClientID, answer.ClientSecret, nil
}

// envClientSecret reads the client secret named by
// oauth.client_secret_env, validating the dedicated BENNETT_MCP_*
// namespace. The bool reports whether a variable named a secret at
// all: an env-sourced secret is used for the exchange and re-read on
// refresh, but never persisted to the token file.
func envClientSecret(server Server) (string, bool, error) {
	if server.OAuth == nil {
		return "", false, nil
	}
	env := strings.TrimSpace(server.OAuth.ClientSecretEnv)
	if env == "" {
		return "", false, nil
	}
	if !dedicatedMCPSecretEnv(env) {
		return "", true, fmt.Errorf("oauth.client_secret_env of the MCP server %q names %q: only a dedicated BENNETT_MCP_* variable may hold a client secret (never a provider key or another credential of the harness)", server.Name, env)
	}
	secret := os.Getenv(env)
	if secret == "" {
		return "", true, fmt.Errorf("the environment variable %s is empty (oauth.client_secret_env of the MCP server %q)", env, server.Name)
	}
	return secret, true, nil
}

// dedicatedMCPSecretEnv reports whether a client_secret_env name is a
// dedicated MCP credential variable: the BENNETT_MCP_ prefix and an
// upper-case suffix. The token endpoint a secret is posted to is named
// by discovery, possibly by a third party, so the variable it may draw
// from is confined to a namespace no provider key, search key or other
// credential of the harness lives in.
func dedicatedMCPSecretEnv(name string) bool {
	rest, ok := strings.CutPrefix(name, "BENNETT_MCP_")
	if !ok || rest == "" {
		return false
	}
	for _, r := range rest {
		if r != '_' && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// Authorize performs the browser sign-in of an HTTP MCP server.
//
// The flow is OAuth 2.1 authorization code with PKCE (S256): a loopback
// listener on 127.0.0.1 receives the redirect, the browser is opened on the
// authorization URL, and the code is exchanged at the token endpoint. When
// the browser cannot be opened, or the callback does not arrive in time,
// the paste-the-code fallback asks PasteCode for the redirect URL or the
// bare code. The resulting token is saved in store before it is returned.
func Authorize(ctx context.Context, store *TokenStore, server Server, opts AuthorizeOptions) (TokenSet, error) {
	if store == nil {
		return TokenSet{}, fmt.Errorf("sign in to the MCP server %q: no token store is configured", server.Name)
	}

	client := &http.Client{Timeout: discoveryTimeout, CheckRedirect: httpguard.CheckRedirect}

	_, disc, err := Discover(ctx, server)
	if err != nil {
		return TokenSet{}, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return TokenSet{}, fmt.Errorf("listen for the sign-in callback: %w", err)
	}
	defer ln.Close()

	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return TokenSet{}, fmt.Errorf("the sign-in listener has no TCP address")
	}
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", tcpAddr.Port)

	verifier, err := randomURLToken(32)
	if err != nil {
		return TokenSet{}, fmt.Errorf("generate the PKCE verifier: %w", err)
	}
	challenge := pkceChallenge(verifier)
	state, err := randomHex(32)
	if err != nil {
		return TokenSet{}, fmt.Errorf("generate the sign-in state: %w", err)
	}

	scope := resolveScopes(server, disc)
	clientID, clientSecret, err := registerClient(ctx, client, server, disc, redirectURI, scope)
	if err != nil {
		return TokenSet{}, err
	}

	authURL, err := buildAuthorizeURL(disc.AuthorizationEndpoint, server, clientID, redirectURI, scope, state, challenge)
	if err != nil {
		return TokenSet{}, err
	}

	type callbackResult struct {
		code string
		err  error
	}
	results := make(chan callbackResult, 1)
	deliver := func(res callbackResult) {
		select {
		case results <- res:
		default:
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if errCode := query.Get("error"); errCode != "" {
			writeCallbackPage(w, http.StatusBadRequest, "benett: sign-in failed. You may close this window.")
			deliver(callbackResult{err: fmt.Errorf("the authorization server refused the sign-in: %s",
				oauthErrorDetail("", errCode, query.Get("error_description")))})
			return
		}
		if query.Get("state") != state {
			writeCallbackPage(w, http.StatusBadRequest, "benett: sign-in failed (state mismatch). You may close this window.")
			deliver(callbackResult{err: fmt.Errorf("the sign-in callback did not match this request: state mismatch")})
			return
		}
		code := query.Get("code")
		if code == "" {
			writeCallbackPage(w, http.StatusBadRequest, "benett: sign-in failed (no code). You may close this window.")
			deliver(callbackResult{err: fmt.Errorf("the sign-in callback carried no code")})
			return
		}
		writeCallbackPage(w, http.StatusOK, "benett: signed in. You may close this window.")
		deliver(callbackResult{code: code})
	})

	serverHTTP := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = serverHTTP.Serve(ln) }()
	defer func() { _ = serverHTTP.Close() }()

	var browserErr error
	if opts.OpenBrowser == nil {
		browserErr = fmt.Errorf("no browser opener")
	} else {
		browserErr = opts.OpenBrowser(authURL)
	}

	code := ""
	if browserErr == nil {
		wait := opts.WaitTimeout
		if wait <= 0 {
			wait = authorizeTimeout
		}
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case res := <-results:
			if res.err != nil {
				return TokenSet{}, res.err
			}
			code = res.code
		case <-timer.C:
		case <-ctx.Done():
			return TokenSet{}, ctx.Err()
		}
	}

	if code == "" {
		if opts.PasteCode == nil {
			if browserErr != nil {
				return TokenSet{}, fmt.Errorf(
					"could not open a browser for the sign-in of the MCP server %q: %w: run benett mcp auth %s in a terminal to paste the code",
					server.Name, browserErr, server.Name)
			}
			return TokenSet{}, fmt.Errorf(
				"timed out waiting for the sign-in callback of the MCP server %q: run benett mcp auth %s in a terminal to paste the code",
				server.Name, server.Name)
		}
		pasted, err := opts.PasteCode(authURL)
		if err != nil {
			return TokenSet{}, fmt.Errorf("read the pasted sign-in code: %w", err)
		}
		code, err = codeFromPasted(pasted)
		if err != nil {
			return TokenSet{}, err
		}
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", clientID)
	form.Set("code_verifier", verifier)
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}

	answer, err := postToken(ctx, client, disc.TokenEndpoint, form)
	if err != nil {
		return TokenSet{}, err
	}
	if strings.TrimSpace(answer.AccessToken) == "" {
		return TokenSet{}, fmt.Errorf("the token endpoint returned no access token: %s",
			oauthErrorDetail("", answer.Error, answer.ErrorDescription))
	}

	// An env-sourced secret is never persisted: Refresh re-reads the
	// variable. Only the configured-client branch sources it from the
	// environment — a dynamically registered secret (no client_id
	// configured) is stored beside the token (docs/mcp.md, Storage).
	storedSecret := clientSecret
	if server.OAuth != nil && strings.TrimSpace(server.OAuth.ClientID) != "" && strings.TrimSpace(server.OAuth.ClientSecretEnv) != "" {
		storedSecret = ""
	}
	base := TokenSet{
		ClientID:      clientID,
		ClientSecret:  storedSecret,
		TokenEndpoint: disc.TokenEndpoint,
		Scope:         scope,
		ServerURL:     server.URL,
	}
	ts := tokenSetFromResponse(answer, time.Now(), base)
	if err := store.Save(server.Name, ts); err != nil {
		return TokenSet{}, err
	}
	return ts, nil
}

// AuthorizeOptions are the interactive parts of the sign-in flow.
type AuthorizeOptions struct {
	// OpenBrowser opens the authorization URL in the browser of the user.
	// An error (or nil) falls back to the paste-the-code flow.
	OpenBrowser func(url string) error

	// PasteCode asks the user for the redirect URL or the code once the
	// browser cannot be used or the callback did not arrive. It receives
	// the authorization URL to show. nil disables the fallback.
	PasteCode func(authURL string) (string, error)

	// WaitTimeout is how long the loopback callback is awaited. Zero
	// means 120 seconds.
	WaitTimeout time.Duration
}

// buildAuthorizeURL builds the authorization request of the code flow.
func buildAuthorizeURL(endpoint string, server Server, clientID, redirectURI, scope, state, challenge string) (string, error) {
	if !validOAuthURL(endpoint) {
		return "", fmt.Errorf("the authorization endpoint %q is not an https URL or a loopback http URL", endpoint)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("the authorization endpoint %q is not an https URL or a loopback http URL", endpoint)
	}
	query := parsed.Query()
	query.Set("response_type", "code")
	query.Set("client_id", clientID)
	query.Set("redirect_uri", redirectURI)
	query.Set("state", state)
	query.Set("code_challenge", challenge)
	query.Set("code_challenge_method", "S256")
	if scope != "" {
		query.Set("scope", scope)
	}
	if server.OAuth != nil && strings.TrimSpace(server.OAuth.Resource) != "" {
		query.Set("resource", strings.TrimSpace(server.OAuth.Resource))
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// codeFromPasted extracts the code from a pasted redirect URL or accepts a
// bare code. The state of a pasted redirect is not checked: the user copied
// it from the address bar of their own browser; the PKCE verifier still
// binds the code to this client at the token endpoint.
func codeFromPasted(pasted string) (string, error) {
	pasted = strings.TrimSpace(pasted)
	if pasted == "" {
		return "", fmt.Errorf("no sign-in code was pasted")
	}
	parsed, err := url.Parse(pasted)
	if err == nil && (strings.EqualFold(parsed.Scheme, "http") || strings.EqualFold(parsed.Scheme, "https")) {
		query := parsed.Query()
		if errCode := query.Get("error"); errCode != "" {
			return "", fmt.Errorf("the authorization server refused the sign-in: %s",
				oauthErrorDetail("", errCode, query.Get("error_description")))
		}
		code := query.Get("code")
		if code == "" {
			return "", fmt.Errorf("the pasted redirect URL carries no code")
		}
		return code, nil
	}
	return pasted, nil
}

// tokenServerError explains that a stored sign-in cannot be used for server.
//
// A token without a server URL predates the binding: one re-authentication
// binds it, and refusing it is the safe default because it is not known
// which server it was issued for.
func tokenServerError(server Server, ts TokenSet) error {
	if ts.ServerURL == "" {
		return fmt.Errorf("the sign-in of the MCP server %q is not bound to a server URL (it may have been issued for a different server); run benett mcp auth %s", server.Name, server.Name)
	}
	return fmt.Errorf("the sign-in of the MCP server %q was issued for a different server; run benett mcp auth %s", server.Name, server.Name)
}

// Refresh exchanges the refresh token of a sign-in for a fresh access token.
//
// A refresh token the answer omits is kept: a server may rotate refresh
// tokens or may not. The new token set is saved before it is returned.
//
// The exchange is serialized on the token store. Under the lock the stored
// set is reloaded: when another caller already rotated the refresh token,
// the stored set is returned without calling the endpoint again. A set
// without a token store is still refreshed but is not reloaded or saved.
func Refresh(ctx context.Context, store *TokenStore, server Server, ts TokenSet) (TokenSet, error) {
	if strings.TrimSpace(ts.RefreshToken) == "" {
		return TokenSet{}, fmt.Errorf("the MCP server %q has no refresh token: run benett mcp auth %s", server.Name, server.Name)
	}
	if ts.ServerURL != "" && ts.ServerURL != server.URL {
		return TokenSet{}, tokenServerError(server, ts)
	}

	if store != nil {
		store.mu.Lock()
		defer store.mu.Unlock()

		current, err := store.Load(server.Name)
		switch {
		case err == nil:
			if current.RefreshToken != "" && current.RefreshToken != ts.RefreshToken {
				return current, nil
			}
		case errors.Is(err, os.ErrNotExist):
			// No stored set yet: the caller's set is the one to refresh.
		default:
			return TokenSet{}, err
		}
	}

	endpoint := strings.TrimSpace(ts.TokenEndpoint)
	if endpoint == "" || !validOAuthURL(endpoint) {
		_, disc, err := Discover(ctx, server)
		if err != nil {
			return TokenSet{}, err
		}
		endpoint = disc.TokenEndpoint
	}

	// An env-sourced secret was never stored with the token: re-read
	// it from its BENNETT_MCP_* variable for this exchange. Only a
	// configured client (client_id and client_secret_env both set)
	// sources its secret that way; a dynamically registered client's
	// stored secret is used as-is. A legacy stored value from before
	// the no-persist guarantee is superseded by the variable when it
	// is set and cleared below when saved again.
	clientSecret := ts.ClientSecret
	clearStoredSecret := false
	if server.OAuth != nil && strings.TrimSpace(server.OAuth.ClientID) != "" && strings.TrimSpace(server.OAuth.ClientSecretEnv) != "" {
		clearStoredSecret = true
		if secret, _, err := envClientSecret(server); err == nil && secret != "" {
			clientSecret = secret
		} else if clientSecret == "" && err != nil {
			return TokenSet{}, err
		}
	}

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", ts.RefreshToken)
	if ts.ClientID != "" {
		form.Set("client_id", ts.ClientID)
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}

	client := &http.Client{Timeout: discoveryTimeout, CheckRedirect: httpguard.CheckRedirect}
	answer, err := postToken(ctx, client, endpoint, form)
	if err != nil {
		return TokenSet{}, err
	}
	if strings.TrimSpace(answer.AccessToken) == "" {
		return TokenSet{}, fmt.Errorf("the token endpoint returned no access token: %s",
			oauthErrorDetail("", answer.Error, answer.ErrorDescription))
	}

	next := tokenSetFromResponse(answer, time.Now(), ts)
	if clearStoredSecret {
		next.ClientSecret = ""
	}
	next.TokenEndpoint = endpoint
	next.ServerURL = server.URL
	if store != nil {
		if err := store.Save(server.Name, next); err != nil {
			return TokenSet{}, err
		}
	}
	return next, nil
}

// postToken posts a form to a token endpoint and decodes its answer.
//
// Only the OAuth error code and description of a refusal are reported: the
// body of the answer is never echoed, so a server that reflects a secret
// into its error page cannot leak it into a log line.
func postToken(ctx context.Context, client *http.Client, endpoint string, form url.Values) (tokenResponse, error) {
	if !validOAuthURL(endpoint) {
		return tokenResponse{}, fmt.Errorf("the token endpoint %q is not an https URL or a loopback http URL", endpoint)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, fmt.Errorf("call the token endpoint: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("call the token endpoint: %w", err)
	}
	defer resp.Body.Close()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxOAuthBodyBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var answer tokenResponse
		_ = json.Unmarshal(data, &answer)
		return tokenResponse{}, fmt.Errorf("the token endpoint refused the request: %s",
			oauthErrorDetail(resp.Status, answer.Error, answer.ErrorDescription))
	}
	if readErr != nil {
		return tokenResponse{}, fmt.Errorf("read the token answer: %w", readErr)
	}
	var answer tokenResponse
	if err := json.Unmarshal(data, &answer); err != nil {
		return tokenResponse{}, fmt.Errorf("parse the token answer: %w", err)
	}
	if answer.Error != "" {
		return tokenResponse{}, fmt.Errorf("the token endpoint refused the request: %s",
			oauthErrorDetail("", answer.Error, answer.ErrorDescription))
	}
	return answer, nil
}

// oauthErrorDetail renders the safe fields of an OAuth error: the status,
// the error code and its description, capped. It never includes the raw
// body of the answer.
func oauthErrorDetail(status, code, description string) string {
	var parts []string
	if strings.TrimSpace(status) != "" {
		parts = append(parts, strings.TrimSpace(status))
	}
	code = strings.TrimSpace(code)
	description = strings.TrimSpace(description)
	if code != "" && description != "" {
		parts = append(parts, code+": "+description)
	} else if code != "" {
		parts = append(parts, code)
	} else if description != "" {
		parts = append(parts, description)
	}
	text := strings.Join(parts, " ")
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	return text
}

// tokenSetFromResponse builds the stored token set from a token answer,
// keeping the fields of base the answer does not replace.
func tokenSetFromResponse(answer tokenResponse, now time.Time, base TokenSet) TokenSet {
	ts := base
	ts.AccessToken = answer.AccessToken
	if answer.RefreshToken != "" {
		ts.RefreshToken = answer.RefreshToken
	}
	if answer.TokenType != "" {
		ts.TokenType = answer.TokenType
	} else if ts.TokenType == "" {
		ts.TokenType = "Bearer"
	}
	if answer.Scope != "" {
		ts.Scope = answer.Scope
	}
	if answer.ExpiresIn > 0 {
		ts.ExpiresAt = now.Add(time.Duration(answer.ExpiresIn) * time.Second)
	} else {
		ts.ExpiresAt = time.Time{}
	}
	return ts
}

// randomURLToken returns n random bytes encoded as base64url without
// padding.
func randomURLToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// randomHex returns n random bytes encoded as hex.
func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// pkceChallenge returns the S256 challenge of a verifier.
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// writeCallbackPage writes the tiny page the browser shows after the
// redirect. It echoes nothing it received.
func writeCallbackPage(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<!doctype html><html><body><p>"+text+"</p></body></html>\n")
}

// OpenBrowser opens a URL in the default browser of the platform.
//
// The browser is started and not waited for: the command that opened the
// process is the sign-in flow, not the browser session. On Windows the URL
// is handed to rundll32 (FileProtocolHandler), on macOS to open and on the
// other platforms to xdg-open.
func OpenBrowser(rawURL string) error {
	cmd, err := browserCommand(rawURL)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open browser: %w", err)
	}
	return nil
}

// browserCommand returns the command that opens a URL in the browser.
func browserCommand(rawURL string) (*exec.Cmd, error) {
	switch runtime.GOOS {
	case "windows":
		path, err := exec.LookPath("rundll32")
		if err != nil {
			return nil, fmt.Errorf("open browser: rundll32 not found: %w", err)
		}
		return exec.Command(path, "url.dll,FileProtocolHandler", rawURL), nil

	case "darwin":
		path, err := exec.LookPath("open")
		if err != nil {
			return nil, fmt.Errorf("open browser: open not found: %w", err)
		}
		return exec.Command(path, rawURL), nil

	default:
		path, err := exec.LookPath("xdg-open")
		if err != nil {
			return nil, fmt.Errorf("open browser: xdg-open not found: %w", err)
		}
		return exec.Command(path, rawURL), nil
	}
}
