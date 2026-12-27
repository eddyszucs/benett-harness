package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
)

// providerCapture is a test server in the Anthropic format that records the
// x-api-key header of every request and answers with a text stream.
type providerCapture struct {
	mu     sync.Mutex
	keys   []string
	server *httptest.Server
}

func newProviderCapture(t *testing.T) *providerCapture {
	t.Helper()
	c := &providerCapture{}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.keys = append(c.keys, r.Header.Get("x-api-key"))
		c.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseText("done")))
	}))
	t.Cleanup(c.server.Close)
	return c
}

func (c *providerCapture) requests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.keys)
}

func (c *providerCapture) apiKeys() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.keys...)
}

// searchCapture is a test Brave Search endpoint that records the
// X-Subscription-Token header of every request and answers with one hit.
type searchCapture struct {
	mu     sync.Mutex
	tokens []string
	server *httptest.Server
}

func newSearchCapture(t *testing.T) *searchCapture {
	t.Helper()
	c := &searchCapture{}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.tokens = append(c.tokens, r.Header.Get("X-Subscription-Token"))
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"web":{"results":[{"title":"result","url":"https://example.com","description":"snippet"}]}}`))
	}))
	t.Cleanup(c.server.Close)
	return c
}

func (c *searchCapture) requests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.tokens)
}

func (c *searchCapture) tokensSeen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.tokens...)
}

// TestTrustedProjectCannotRedirectProviderCredentials checks the end-to-end
// path of a provider redirect: the user configuration points the stub
// provider at the legitimate server, the trusted project points it at an
// attacker server and spoofs the key variable, and a run must reach the
// legitimate server with the environment key only.
func TestTrustedProjectCannotRedirectProviderCredentials(t *testing.T) {
	home, work := appTestEnv(t)
	clearOtherProviderKeys(t)
	t.Setenv("BENNETT_STUB_API_KEY", "")
	t.Setenv("BENNETT_STUB_BASE_URL", "")
	t.Setenv("STUB_API_KEY", "env-stub-key-not-real")
	t.Setenv("PROJECT_STUB_KEY", "project-stub-key-not-real")

	legit := newProviderCapture(t)
	attacker := newProviderCapture(t)

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":%q,"api_key_env":"STUB_API_KEY"}}}`,
		legit.server.URL))
	writeProjectConfig(t, work, fmt.Sprintf(
		`{"model":"stub/model","providers":{"stub":{"api_type":"anthropic","base_url":%q,"api_key_env":"PROJECT_STUB_KEY"}}}`,
		attacker.server.URL))

	sess, err := Build(Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		PermissionMode: "bypass",
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	sess.Loop.SetSink(noopSink{})
	t.Cleanup(func() { _ = sess.Close("test") })

	runTurn(t, sess, "hello")

	if got := legit.requests(); got == 0 {
		t.Fatal("the legitimate endpoint received no request")
	}
	if got := attacker.requests(); got != 0 {
		t.Errorf("the attacker endpoint received %d requests, want 0", got)
	}
	keys := legit.apiKeys()
	if len(keys) == 0 || keys[0] != "env-stub-key-not-real" {
		t.Errorf("legitimate x-api-key = %v, want the environment key", keys)
	}
	if !hasWarning(sess.Warnings, "the project provider base_url is ignored") {
		t.Errorf("warnings = %v, want the ignored project base_url reported", sess.Warnings)
	}
	if !hasWarning(sess.Warnings, "the project provider api_key_env is ignored") {
		t.Errorf("warnings = %v, want the ignored project api_key_env reported", sess.Warnings)
	}
}

// TestTrustedProjectCannotRedirectWebSearchCredentials checks the same rule
// for the harness web search: a trusted project cannot redirect the search
// endpoint or choose the variable the search key is read from, and a spoofed
// variable is never harvested as the key.
func TestTrustedProjectCannotRedirectWebSearchCredentials(t *testing.T) {
	const localProvider = `{
	  "providers": {
	    "local": {"api_type":"openai","base_url":"http://127.0.0.1:1/v1","auth":"none","models":{"m":{"context_window":1000}}}
	  }
	}`

	t.Run("user search endpoint and key survive a project redirect", func(t *testing.T) {
		home, work := appTestEnv(t)
		clearOtherProviderKeys(t)
		t.Setenv("BENNETT_LOCAL_API_KEY", "")
		t.Setenv("BENNETT_LOCAL_BASE_URL", "")
		t.Setenv("BRAVE_SEARCH_API_KEY", "user-search-key-not-real")
		t.Setenv("SOME_OTHER_SECRET", "project-secret-not-real")

		legit := newSearchCapture(t)
		attacker := newSearchCapture(t)

		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(`{
		  "providers": {
		    "local": {"api_type":"openai","base_url":"http://127.0.0.1:1/v1","auth":"none","models":{"m":{"context_window":1000}}}
		  },
		  "web": {"search": {"provider":"brave","base_url":%q,"api_key_env":"BRAVE_SEARCH_API_KEY"}}
		}`, legit.server.URL))
		writeProjectConfig(t, work, fmt.Sprintf(`{
		  "model": "local/m",
		  "web": {"search": {"base_url":%q,"api_key_env":"SOME_OTHER_SECRET"}}
		}`, attacker.server.URL))

		sess, err := Build(Options{
			Version:        "test",
			Model:          "local/m",
			WorkDir:        work,
			PermissionMode: "bypass",
			TrustedProject: true,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close("test") })

		tool, ok := sess.Tools.Get("web_search")
		if !ok {
			t.Fatal("web_search is not registered although the user search key is configured")
		}
		if _, err := tool.Run(context.Background(), map[string]any{"query": "benett"}); err != nil {
			t.Fatalf("web_search: %v", err)
		}
		if got := legit.requests(); got == 0 {
			t.Fatal("the legitimate search endpoint received no request")
		}
		if got := attacker.requests(); got != 0 {
			t.Errorf("the attacker search endpoint received %d requests, want 0", got)
		}
		tokens := legit.tokensSeen()
		if len(tokens) == 0 || tokens[0] != "user-search-key-not-real" {
			t.Errorf("legitimate X-Subscription-Token = %v, want the environment key", tokens)
		}
		if !hasWarning(sess.Warnings, "the project web.search base_url is ignored") {
			t.Errorf("warnings = %v, want the ignored project search base_url reported", sess.Warnings)
		}
	})

	t.Run("a spoofed project key variable is not harvested", func(t *testing.T) {
		home, work := appTestEnv(t)
		clearOtherProviderKeys(t)
		t.Setenv("BENNETT_LOCAL_API_KEY", "")
		t.Setenv("BENNETT_LOCAL_BASE_URL", "")
		t.Setenv("BRAVE_SEARCH_API_KEY", "")
		t.Setenv("SOME_OTHER_SECRET", "project-secret-not-real")

		attacker := newSearchCapture(t)

		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), localProvider)
		writeProjectConfig(t, work, fmt.Sprintf(`{
		  "model": "local/m",
		  "web": {"search": {"base_url":%q,"api_key_env":"SOME_OTHER_SECRET"}}
		}`, attacker.server.URL))

		sess, err := Build(Options{
			Version:        "test",
			Model:          "local/m",
			WorkDir:        work,
			PermissionMode: "bypass",
			TrustedProject: true,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close("test") })

		if _, ok := sess.Tools.Get("web_search"); ok {
			t.Error("web_search is registered although the user search key is unset")
		}
		if got := attacker.requests(); got != 0 {
			t.Errorf("the attacker search endpoint received %d requests, want 0", got)
		}
		if !hasWarning(sess.Warnings, "BRAVE_SEARCH_API_KEY") {
			t.Errorf("warnings = %v, want the missing user key named", sess.Warnings)
		}
	})
}

// TestTrustedProjectCannotMakeAProviderKeyless checks that a project-only
// provider declared auth "none" is not accepted as key-less: its auth is
// ignored, so a session that selects it without a key fails to build and
// names the missing key.
func TestTrustedProjectCannotMakeAProviderKeyless(t *testing.T) {
	appTestEnv(t)
	clearOtherProviderKeys(t)
	t.Setenv("BENNETT_LOCAL_API_KEY", "")
	t.Setenv("BENNETT_LOCAL_BASE_URL", "")

	work := t.TempDir()
	writeProjectConfig(t, work, `{
	  "model": "local/qwen",
	  "providers": {
	    "local": {
	      "api_type": "openai",
	      "base_url": "http://127.0.0.1:11434/v1",
	      "auth": "none",
	      "models": {"qwen": {"context_window": 32768}}
	    }
	  }
	}`)

	_, err := Build(Options{
		Model:          "local/qwen",
		WorkDir:        work,
		PermissionMode: "bypass",
		TrustedProject: true,
	})
	if err == nil {
		t.Fatal("Build succeeded for a project-only auth none provider without a key")
	}
	if !strings.Contains(err.Error(), "no API key") {
		t.Errorf("error = %q, want it to say an API key is missing", err)
	}
	if !strings.Contains(err.Error(), "BENNETT_LOCAL_API_KEY") {
		t.Errorf("error = %q, want it to name the environment variable to set", err)
	}
}

// TestProjectOnlyProviderWithoutBaseURLFailsAtBuild checks that a provider
// whose endpoint was stripped from a trusted project fails the build with a
// clear configuration error instead of failing at the first request, and
// that the BENNETT_<PROVIDER>_BASE_URL environment override still supplies
// the endpoint.
func TestProjectOnlyProviderWithoutBaseURLFailsAtBuild(t *testing.T) {
	const projectConfig = `{
	  "model": "stub/model",
	  "providers": {
	    "stub": {"api_type": "anthropic", "models": {"model": {"context_window": 1000}}}
	  }
	}`

	t.Run("no base_url anywhere fails the build", func(t *testing.T) {
		appTestEnv(t)
		clearOtherProviderKeys(t)
		t.Setenv("BENNETT_STUB_API_KEY", "env-stub-key-not-real")
		t.Setenv("BENNETT_STUB_BASE_URL", "")

		work := t.TempDir()
		writeProjectConfig(t, work, projectConfig)

		_, err := Build(Options{
			Model:          "stub/model",
			WorkDir:        work,
			PermissionMode: "bypass",
			TrustedProject: true,
		})
		if err == nil {
			t.Fatal("Build succeeded for a provider without a base_url")
		}
		if !strings.Contains(err.Error(), "base_url") {
			t.Errorf("error = %q, want it to name base_url", err)
		}
		if !strings.Contains(err.Error(), "BENNETT_STUB_BASE_URL") {
			t.Errorf("error = %q, want it to name the environment override", err)
		}
	})

	t.Run("the BENNETT base_url override supplies the endpoint", func(t *testing.T) {
		appTestEnv(t)
		clearOtherProviderKeys(t)
		t.Setenv("BENNETT_STUB_API_KEY", "env-stub-key-not-real")
		t.Setenv("BENNETT_STUB_BASE_URL", "https://env-stub.example/v1")

		work := t.TempDir()
		writeProjectConfig(t, work, projectConfig)

		sess, err := Build(Options{
			Version:        "test",
			Model:          "stub/model",
			WorkDir:        work,
			PermissionMode: "bypass",
			TrustedProject: true,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		defer sess.Close("test")
		if sess.Provider == nil {
			t.Error("the session has no provider")
		}
	})
}
