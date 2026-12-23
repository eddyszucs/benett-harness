package app

import (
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
