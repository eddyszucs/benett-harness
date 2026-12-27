package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
)

// TestProviderServesWebSearch checks which web search a provider uses,
// including the catalog providers and the explicit configuration override.
func TestProviderServesWebSearch(t *testing.T) {
	tests := []struct {
		name         string
		providerName string
		pc           config.ProviderConfig
		want         bool
	}{
		{
			name:         "anthropic searches on its own servers",
			providerName: "anthropic",
			pc:           config.ProviderConfig{APIType: config.APITypeAnthropic},
			want:         true,
		},
		{
			name:         "minimax searches on its own servers",
			providerName: "minimax",
			pc:           config.ProviderConfig{APIType: config.APITypeAnthropic},
			want:         true,
		},
		{
			name:         "zai uses the search of the harness",
			providerName: "zai",
			pc:           config.ProviderConfig{APIType: config.APITypeAnthropic},
			want:         false,
		},
		{
			name:         "moonshot uses the search of the harness",
			providerName: "moonshot",
			pc:           config.ProviderConfig{APIType: config.APITypeAnthropic},
			want:         false,
		},
		{
			name:         "a custom anthropic provider searches on its own servers by default",
			providerName: "custom",
			pc:           config.ProviderConfig{APIType: config.APITypeAnthropic},
			want:         true,
		},
		{
			name:         "explicit provider wins on an openai provider",
			providerName: "openai",
			pc:           config.ProviderConfig{APIType: config.APITypeOpenAI, WebSearch: config.WebSearchProvider},
			want:         true,
		},
		{
			name:         "explicit provider wins on a catalog provider",
			providerName: "zai",
			pc:           config.ProviderConfig{APIType: config.APITypeAnthropic, WebSearch: config.WebSearchProvider},
			want:         true,
		},
		{
			name:         "explicit harness wins on an anthropic provider",
			providerName: "anthropic",
			pc:           config.ProviderConfig{APIType: config.APITypeAnthropic, WebSearch: config.WebSearchHarness},
			want:         false,
		},
		{
			name:         "explicit harness wins on minimax",
			providerName: "minimax",
			pc:           config.ProviderConfig{APIType: config.APITypeAnthropic, WebSearch: config.WebSearchHarness},
			want:         false,
		},
		{
			name:         "an openai provider uses the search of the harness",
			providerName: "openai",
			pc:           config.ProviderConfig{APIType: config.APITypeOpenAI},
			want:         false,
		},
		{
			name:         "a broken value of the search falls back to the type",
			providerName: "anthropic",
			pc:           config.ProviderConfig{APIType: config.APITypeAnthropic, WebSearch: "nonsense"},
			want:         true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := providerServesWebSearch(tt.providerName, tt.pc); got != tt.want {
				t.Errorf("providerServesWebSearch(%q, %+v) = %v, want %v",
					tt.providerName, tt.pc, got, tt.want)
			}
		})
	}
}

// TestBuildRegistersHarnessWebSearchForAProviderThatSearchesOnItsOwn checks
// that the harness search tool is registered when its key is configured,
// even when the initial provider searches on its own servers: the provider
// can switch mid-session and the loop omits the harness tool on requests
// where the server search is active.
func TestBuildRegistersHarnessWebSearchForAProviderThatSearchesOnItsOwn(t *testing.T) {
	appTestEnv(t)
	clearOtherProviderKeys(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	t.Setenv("BRAVE_SEARCH_API_KEY", "the-search-key")

	work := t.TempDir()
	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	hasTool := false
	for _, name := range sess.Tools.Names() {
		if name == "web_search" {
			hasTool = true
		}
	}
	if !hasTool {
		t.Error("web_search is not registered although the harness search key is configured")
	}
	if len(sess.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", sess.Warnings)
	}
}

// TestBuildHandlesBrokenHarnessSearchConfiguration checks that a broken
// configuration of the harness web search fails the build only when the
// initial provider relies on the harness search. A provider that searches on
// its own servers keeps its server search and reports the misconfiguration as
// a warning, and no web_search tool is registered.
func TestBuildHandlesBrokenHarnessSearchConfiguration(t *testing.T) {
	t.Run("provider with its own server search warns and continues", func(t *testing.T) {
		appTestEnv(t)
		clearOtherProviderKeys(t)
		t.Setenv("MINIMAX_API_KEY", "test-key")

		work := t.TempDir()
		writeProjectConfig(t, work, `{"web":{"search":{"provider":"nonsense"}}}`)

		sess, err := Build(Options{
			Model:          "minimax/MiniMax-M3.1-Flash",
			WorkDir:        work,
			TrustedProject: true,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		defer sess.Close("test")

		for _, name := range sess.Tools.Names() {
			if name == "web_search" {
				t.Error("web_search is registered although the harness search is misconfigured")
			}
		}
		if len(sess.Warnings) != 1 {
			t.Fatalf("warnings = %v, want one warning", sess.Warnings)
		}
		if !strings.Contains(sess.Warnings[0].Error(), "unknown provider") {
			t.Errorf("warning = %q, want it to report the unknown search provider", sess.Warnings[0])
		}
	})

	t.Run("provider relying on the harness search fails the build", func(t *testing.T) {
		home, work := appTestEnv(t)
		clearOtherProviderKeys(t)

		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
		  "providers": {
		    "local": {"api_type": "openai", "base_url": "http://127.0.0.1:1/v1", "auth": "none", "models": {"m": {"context_window": 1000}}}
		  }
		}`)
		writeProjectConfig(t, work, `{
		  "web": {"search": {"provider": "nonsense"}}
		}`)

		_, err := Build(Options{
			Model:          "local/m",
			WorkDir:        work,
			TrustedProject: true,
		})
		if err == nil {
			t.Fatal("Build succeeded although the harness search is misconfigured")
		}
		if !strings.Contains(err.Error(), "unknown provider") {
			t.Errorf("error = %q, want it to report the unknown search provider", err)
		}
	})
}
