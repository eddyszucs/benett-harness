package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/trust"
)

// fakeMCPIdP is a fake OAuth authorization server for the mcp command
// tests: discovery through the protected-resource metadata, dynamic client
// registration and a token endpoint.
type fakeMCPIdP struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	registr   int
	tokenForm []url.Values
}

func newFakeMCPIdP(t *testing.T) *fakeMCPIdP {
	t.Helper()
	f := &fakeMCPIdP{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			fmt.Fprintf(w, `{"authorization_servers":[%q]}`, base)
		case "/.well-known/oauth-authorization-server":
			fmt.Fprintf(w, `{"authorization_endpoint":%q,"token_endpoint":%q,"registration_endpoint":%q,"scopes_supported":["mcp"]}`,
				base+"/authorize", base+"/token", base+"/register")
		case "/register":
			f.mu.Lock()
			f.registr++
			f.mu.Unlock()
			fmt.Fprint(w, `{"client_id":"test-client","client_secret":"test-secret"}`)
		case "/token":
			_ = r.ParseForm()
			f.mu.Lock()
			f.tokenForm = append(f.tokenForm, r.PostForm)
			f.mu.Unlock()
			fmt.Fprint(w, `{"access_token":"test-access-token","refresh_token":"test-refresh-token","token_type":"Bearer","expires_in":3600,"scope":"mcp"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// browser simulates the user approving the sign-in: it calls the loopback
// callback of the authorization URL with the code and state of the request.
func (f *fakeMCPIdP) browser(code string) func(string) error {
	return func(raw string) error {
		parsed, err := url.Parse(raw)
		if err != nil {
			return err
		}
		query := parsed.Query()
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

func (f *fakeMCPIdP) tokenForms() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]url.Values(nil), f.tokenForm...)
}

func TestMCPAddPreservesTheUserFile(t *testing.T) {
	home, work := appTestEnv(t)
	userDir := filepath.Join(home, config.DirName)
	path := filepath.Join(userDir, ".mcp.json")
	writeFileIn(t, path, `{
		"mcpServers": {
			"local": {"command": "node", "args": ["server.js"], "env": {"TOKEN_ENV": "kept"}}
		},
		"extra": {"kept": true}
	}`)

	var out bytes.Buffer
	if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"add", "docs", "https://docs.example/mcp"}, false); err != nil {
		t.Fatalf("RunMCPCommand add: %v", err)
	}
	if got := out.String(); got != "added docs\n" {
		t.Errorf("the output = %q, want %q", got, "added docs")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the MCP servers: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode the MCP servers: %v\n%s", err, data)
	}
	extra, _ := doc["extra"].(map[string]any)
	if extra["kept"] != true {
		t.Errorf("the unknown top-level field was dropped: %v", doc["extra"])
	}
	servers, _ := doc["mcpServers"].(map[string]any)
	local, _ := servers["local"].(map[string]any)
	if local["command"] != "node" {
		t.Errorf("the existing stdio server changed: %v", local)
	}
	env, _ := local["env"].(map[string]any)
	if env["TOKEN_ENV"] != "kept" {
		t.Errorf("the env of the existing server changed: %v", local["env"])
	}
	docs, _ := servers["docs"].(map[string]any)
	if docs["type"] != "http" || docs["url"] != "https://docs.example/mcp" {
		t.Errorf("the added server = %v, want {type:http, url:...}", docs)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("the .mcp.json mode = %o, want 600", info.Mode().Perm())
		}
	}

	// Adding the same name again is refused and leaves the file alone.
	before, _ := os.ReadFile(path)
	err = RunMCPCommand(&bytes.Buffer{}, strings.NewReader(""), work, []string{"add", "docs", "https://other.example/mcp"}, false)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("adding a duplicate = %v, want an already exists error", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("a refused add changed the MCP servers file")
	}
}

func TestMCPAddCreatesTheUserFile(t *testing.T) {
	home, work := appTestEnv(t)
	path := filepath.Join(home, config.DirName, ".mcp.json")

	if err := RunMCPCommand(&bytes.Buffer{}, strings.NewReader(""), work, []string{"add", "docs", "https://docs.example/mcp"}, false); err != nil {
		t.Fatalf("RunMCPCommand add: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the MCP servers: %v", err)
	}
	var doc struct {
		MCPServers map[string]struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, data)
	}
	if doc.MCPServers["docs"].Type != "http" || doc.MCPServers["docs"].URL != "https://docs.example/mcp" {
		t.Errorf("the added server = %+v", doc.MCPServers["docs"])
	}
}

func TestMCPListShowsStatesWithoutSecrets(t *testing.T) {
	home, work := appTestEnv(t)
	const accessToken = "crown-jewel-access-token"
	const refreshToken = "crown-jewel-refresh-token"
	const clientSecret = "crown-jewel-client-secret"

	userDir := filepath.Join(home, config.DirName)
	writeFileIn(t, filepath.Join(userDir, ".mcp.json"), `{
		"mcpServers": {
			"local": {"command": "node", "args": ["server.js"]},
			"static": {"type": "http", "url": "https://static.example/mcp", "headers": {"Authorization": "Bearer static-secret-value"}},
			"pending": {"type": "http", "url": "https://pending.example/mcp", "oauth": {}},
			"docs": {"type": "http", "url": "https://docs.example/mcp", "oauth": {}}
		}
	}`)

	store := mcp.NewTokenStore(filepath.Join(userDir, "mcp-auth"))
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if err := store.Save("docs", mcp.TokenSet{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ClientSecret: clientSecret,
		ExpiresAt:    expires,
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("text table", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"list"}, false); err != nil {
			t.Fatalf("RunMCPCommand list: %v", err)
		}
		got := out.String()
		for _, want := range []string{
			"NAME", "TYPE", "URL/CMD", "AUTH",
			"local", "node server.js", "none",
			"static", "https://static.example/mcp", "static header",
			"pending", "not authenticated",
			"docs", "authenticated (expires " + expires.Format(time.RFC3339) + ")",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("the list does not contain %q:\n%s", want, got)
			}
		}
		for _, secret := range []string{accessToken, refreshToken, clientSecret, "static-secret-value"} {
			if strings.Contains(got, secret) {
				t.Errorf("the list leaked %q:\n%s", secret, got)
			}
		}
	})

	t.Run("json", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"list"}, true); err != nil {
			t.Fatalf("RunMCPCommand list --json: %v", err)
		}
		var rows []map[string]any
		if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
			t.Fatalf("decode the list: %v\n%s", err, out.String())
		}
		if len(rows) != 4 {
			t.Fatalf("the rows = %d, want 4", len(rows))
		}
		byName := map[string]map[string]any{}
		for _, row := range rows {
			byName[fmt.Sprint(row["name"])] = row
		}
		if got := byName["docs"]; got["auth"] != "oauth" || got["status"] != "authenticated" || got["authenticated"] != true ||
			got["expires_at"] != expires.Format(time.RFC3339) {
			t.Errorf("the docs row = %v", got)
		}
		if got := byName["pending"]; got["auth"] != "oauth" || got["status"] != "not_authenticated" || got["authenticated"] != false {
			t.Errorf("the pending row = %v", got)
		}
		if got := byName["static"]; got["auth"] != "static_header" || got["status"] != "static_header" {
			t.Errorf("the static row = %v", got)
		}
		if got := byName["local"]; got["type"] != "stdio" || got["auth"] != "none" || got["status"] != "none" {
			t.Errorf("the local row = %v", got)
		}
		for _, secret := range []string{accessToken, refreshToken, clientSecret, "static-secret-value"} {
			if strings.Contains(out.String(), secret) {
				t.Errorf("the JSON list leaked %q:\n%s", secret, out.String())
			}
		}
	})

	t.Run("an expired token is reported as expired", func(t *testing.T) {
		if err := store.Save("pending", mcp.TokenSet{
			AccessToken: "expired-token",
			ExpiresAt:   time.Now().Add(-time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"list"}, true); err != nil {
			t.Fatalf("RunMCPCommand list: %v", err)
		}
		var rows []map[string]any
		if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row["name"] == "pending" {
				if row["status"] != "expired" || row["authenticated"] != false {
					t.Errorf("the expired row = %v", row)
				}
				return
			}
		}
		t.Error("the pending row is missing")
	})
}

func TestMCPAuthLogoutLifecycle(t *testing.T) {
	home, work := appTestEnv(t)
	idp := newFakeMCPIdP(t)

	// add → auth → list → logout → list.
	var out bytes.Buffer
	if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"add", "docs", idp.srv.URL + "/mcp"}, false); err != nil {
		t.Fatalf("add: %v", err)
	}

	out.Reset()
	if err := runMCPCommand(&out, strings.NewReader(""), work, []string{"auth", "docs"}, false, mcpCommandOptions{
		openBrowser: idp.browser("the-code"),
	}); err != nil {
		t.Fatalf("auth: %v", err)
	}
	got := out.String()
	if !strings.HasPrefix(got, "authenticated docs (expires ") {
		t.Errorf("the auth output = %q, want authenticated docs with an expiry", got)
	}
	for _, secret := range []string{"test-access-token", "test-refresh-token", "test-secret", "the-code"} {
		if strings.Contains(got, secret) {
			t.Errorf("the auth output leaked %q: %q", secret, got)
		}
	}
	forms := idp.tokenForms()
	if len(forms) != 1 || forms[0].Get("code") != "the-code" || forms[0].Get("grant_type") != "authorization_code" {
		t.Errorf("the token forms = %v", forms)
	}

	tokenPath := filepath.Join(home, config.DirName, "mcp-auth", "docs.json")
	data, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatalf("the token file was not saved: %v", err)
	}
	var stored mcp.TokenSet
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("decode the token file: %v", err)
	}
	if stored.AccessToken != "test-access-token" || stored.RefreshToken != "test-refresh-token" {
		t.Errorf("the stored token = %+v", stored)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(tokenPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("the token file mode = %o, want 600", info.Mode().Perm())
		}
	}

	// The list shows the sign-in and never the token values.
	out.Reset()
	if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"list"}, false); err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out.String(), "docs") || !strings.Contains(out.String(), "authenticated (expires ") {
		t.Errorf("the list after auth:\n%s", out.String())
	}
	for _, secret := range []string{"test-access-token", "test-refresh-token", "test-secret"} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("the list leaked %q:\n%s", secret, out.String())
		}
	}

	// logout removes the token file.
	out.Reset()
	if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"logout", "docs"}, false); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if got := out.String(); got != "logged out docs\n" {
		t.Errorf("the logout output = %q", got)
	}
	if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
		t.Errorf("the token file still exists after logout: %v", err)
	}

	// Logging out again is not a failure.
	out.Reset()
	if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"logout", "docs"}, false); err != nil {
		t.Fatalf("second logout: %v", err)
	}

	// The token file in the project directory must not exist: tokens
	// live in the user directory only.
	if _, err := os.Stat(filepath.Join(work, config.DirName, "mcp-auth")); !os.IsNotExist(err) {
		t.Errorf("a token directory was created in the project: %v", err)
	}
}

func TestMCPAuthPasteFallback(t *testing.T) {
	_, work := appTestEnv(t)
	idp := newFakeMCPIdP(t)

	// Add the server to the user configuration of this test.
	var out bytes.Buffer
	if err := runMCPCommand(&out, strings.NewReader(""), work, []string{"add", "docs", idp.srv.URL + "/mcp"}, false, mcpCommandOptions{}); err != nil {
		t.Fatalf("add: %v", err)
	}

	redirect := "http://127.0.0.1:1/callback?code=pasted-code&state=ignored\n"
	out.Reset()
	err := runMCPCommand(&out, strings.NewReader(redirect), work, []string{"auth", "docs"}, false, mcpCommandOptions{
		openBrowser: func(string) error { return errors.New("no browser") },
		pasteCode:   terminalPasteCode,
	})
	if err != nil {
		t.Fatalf("auth with paste: %v", err)
	}
	if !strings.Contains(out.String(), "Open this URL in your browser to sign in:") {
		t.Errorf("the paste prompt was not printed:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "authenticated docs (expires ") {
		t.Errorf("the auth output:\n%s", out.String())
	}
	forms := idp.tokenForms()
	if len(forms) != 1 || forms[0].Get("code") != "pasted-code" {
		t.Errorf("the token forms = %v, want the pasted code exchanged", forms)
	}
}

func TestMCPListHonoursProjectTrust(t *testing.T) {
	home, work := appTestEnv(t)
	idp := newFakeMCPIdP(t)
	writeFileIn(t, filepath.Join(work, config.DirName, ".mcp.json"), fmt.Sprintf(
		`{"mcpServers":{"proj":{"type":"http","url":%q,"oauth":{}}}}`, idp.srv.URL+"/mcp"))
	writeFileIn(t, filepath.Join(home, config.DirName, ".mcp.json"),
		`{"mcpServers":{"mine":{"type":"http","url":"https://mine.example/mcp"}}}`)

	listNames := func(t *testing.T) []string {
		t.Helper()
		var out bytes.Buffer
		if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"list"}, true); err != nil {
			t.Fatalf("list: %v", err)
		}
		var rows []map[string]any
		if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
			t.Fatalf("decode: %v\n%s", err, out.String())
		}
		names := make([]string, 0, len(rows))
		for _, row := range rows {
			names = append(names, fmt.Sprint(row["name"]))
		}
		return names
	}

	// An untrusted project contributes no server at all.
	names := listNames(t)
	if len(names) != 1 || names[0] != "mine" {
		t.Errorf("the untrusted list = %v, want [mine]", names)
	}
	err := runMCPCommand(&bytes.Buffer{}, strings.NewReader(""), work, []string{"auth", "proj"}, false, mcpCommandOptions{})
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Errorf("auth of an untrusted project server = %v, want not configured", err)
	}
	if _, err := os.Stat(filepath.Join(home, config.DirName, "mcp-auth")); !os.IsNotExist(err) {
		t.Errorf("an untrusted project server started a sign-in: %v", err)
	}

	// Once the project is trusted the server is listed.
	if err := trust.NewStore(filepath.Join(home, config.DirName)).Trust(work); err != nil {
		t.Fatalf("Trust: %v", err)
	}
	names = listNames(t)
	if len(names) != 2 || names[0] != "mine" || names[1] != "proj" {
		t.Errorf("the trusted list = %v, want [mine proj]", names)
	}
}

func TestMCPAddAndLogoutAcceptNamesWithSlashes(t *testing.T) {
	_, work := appTestEnv(t)

	var out bytes.Buffer
	if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"add", "plugin/server", "https://docs.example/mcp"}, false); err != nil {
		t.Fatalf("add plugin/server: %v", err)
	}
	out.Reset()
	if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"logout", "plugin/server"}, false); err != nil {
		t.Fatalf("logout plugin/server: %v", err)
	}
	if got := out.String(); got != "logged out plugin/server\n" {
		t.Errorf("the output = %q, want logged out plugin/server", got)
	}
}

func TestLoadMCPServersRunsInTheSessionDirectory(t *testing.T) {
	home, work := appTestEnv(t)
	writeFileIn(t, filepath.Join(home, config.DirName, ".mcp.json"), `{
		"mcpServers": {
			"local": {"command": "node", "args": ["server.js"]}
		}
	}`)
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}

	servers, _, err := loadMCPServers(paths, false)
	if err != nil {
		t.Fatalf("loadMCPServers: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("the servers = %v, want one", servers)
	}
	if servers[0].Dir != paths.WorkDir {
		t.Errorf("the server dir = %q, want %q", servers[0].Dir, paths.WorkDir)
	}
	if servers[0].Dir != work {
		t.Errorf("the server dir = %q, want the session directory %q", servers[0].Dir, work)
	}
}

func TestMCPUsageErrors(t *testing.T) {
	_, work := appTestEnv(t)

	usage := [][]string{
		{},
		{"nosuch"},
		{"list", "extra"},
		{"add"},
		{"add", "docs"},
		{"add", "docs", "https://x/mcp", "extra"},
		{"add", "", "https://x/mcp"},
		{"add", "docs", "not-a-url"},
		{"add", "docs", "ftp://x/mcp"},
		{"auth"},
		{"auth", "docs", "extra"},
		{"logout"},
		{"logout", "docs", "extra"},
		{"logout", ""},
	}
	for _, args := range usage {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			err := RunMCPCommand(&bytes.Buffer{}, strings.NewReader(""), work, args, false)
			if !errors.Is(err, ErrMCPUsage) {
				t.Errorf("RunMCPCommand(%v) = %v, want a usage error", args, err)
			}
			if got := strings.Count(err.Error(), "usage:"); got != 1 {
				t.Errorf("RunMCPCommand(%v) = %q, want one usage: prefix, got %d", args, err, got)
			}
		})
	}

	// --json belongs to list alone.
	err := RunMCPCommand(&bytes.Buffer{}, strings.NewReader(""), work, []string{"auth", "docs"}, true)
	if !errors.Is(err, ErrMCPUsage) {
		t.Errorf("auth --json = %v, want a usage error", err)
	}

	// An operational failure is not a usage error.
	err = RunMCPCommand(&bytes.Buffer{}, strings.NewReader(""), work, []string{"auth", "missing"}, false)
	if err == nil || errors.Is(err, ErrMCPUsage) {
		t.Errorf("auth of a missing server = %v, want an operational error", err)
	}
	if !strings.Contains(err.Error(), "not configured") {
		t.Errorf("the error = %q, want not configured", err)
	}

	var out bytes.Buffer
	if err := RunMCPCommand(&out, strings.NewReader(""), work, []string{"list"}, false); err != nil {
		t.Fatalf("list: %v", err)
	}
	if strings.TrimSpace(out.String()) != "no MCP servers" {
		t.Errorf("the empty list = %q", out.String())
	}
}
