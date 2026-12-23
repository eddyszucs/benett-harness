package config

import (
	"errors"
	"slices"
	"testing"
)

// TestTheMergeTakesEveryFieldOfTheOverlay checks the merge of the layers
// field by field: a layer that names a field wins, and a layer that does
// not name it leaves the value of the layer below alone.
//
// The merge is the heart of the configuration, and a field that is not
// merged is a setting the user wrote down and the session ignores.
func TestTheMergeTakesEveryFieldOfTheOverlay(t *testing.T) {
	base := Config{
		Model:       "minimax/MiniMax-M3",
		Profile:     "home",
		Permissions: PermissionConfig{Mode: "default"},
		Agent: AgentConfig{
			MaxTurns:            10,
			ShellTimeoutMS:      20000,
			CompactionThreshold: 0.5,
			CompactionKeepTail:  4,
		},
		Sessions: SessionsConfig{MaxCount: 100},
		Web: WebConfig{
			Fetch: WebFetchConfig{
				TimeoutMS:    30000,
				MaxBytes:     1 << 20,
				MaxTextBytes: 1 << 18,
			},
			Search: WebSearchConfig{
				Provider:   "brave",
				APIKeyEnv:  "BRAVE_SEARCH_API_KEY",
				BaseURL:    "https://base.example",
				MaxResults: 5,
				TimeoutMS:  10000,
			},
		},
	}

	overlay := Config{
		Model:       "anthropic/claude-sonnet-4-5",
		Profile:     "review",
		Permissions: PermissionConfig{Mode: "plan"},
		Agent: AgentConfig{
			MaxTurns:            20,
			ShellTimeoutMS:      40000,
			CompactionThreshold: 0.75,
			CompactionKeepTail:  8,
		},
		Sessions: SessionsConfig{MaxCount: 50},
		Web: WebConfig{
			Fetch: WebFetchConfig{
				TimeoutMS:    60000,
				MaxBytes:     1 << 22,
				MaxTextBytes: 1 << 20,
			},
			Search: WebSearchConfig{
				Provider:   "other",
				APIKeyEnv:  "OTHER_SEARCH_API_KEY",
				BaseURL:    "https://overlay.example",
				MaxResults: 10,
				TimeoutMS:  20000,
			},
		},
	}

	got := base.merge(overlay, userScope)

	checks := []struct {
		name string
		got  any
		want any
	}{
		{"the model", got.Model, "anthropic/claude-sonnet-4-5"},
		{"the profile", got.Profile, "review"},
		{"the permission mode", got.Permissions.Mode, "plan"},
		{"the turn cap", got.Agent.MaxTurns, 20},
		{"the shell timeout", got.Agent.ShellTimeoutMS, 40000},
		{"the compaction threshold", got.Agent.CompactionThreshold, 0.75},
		{"the compaction tail", got.Agent.CompactionKeepTail, 8},
		{"the retention of the transcripts", got.Sessions.MaxCount, 50},
		{"the timeout of the fetch", got.Web.Fetch.TimeoutMS, 60000},
		{"the size of a fetched response", got.Web.Fetch.MaxBytes, 1 << 22},
		{"the size of a fetched text", got.Web.Fetch.MaxTextBytes, 1 << 20},
		{"the engine of the search", got.Web.Search.Provider, "other"},
		{"the variable of the key of the search", got.Web.Search.APIKeyEnv, "OTHER_SEARCH_API_KEY"},
		{"the address of the search", got.Web.Search.BaseURL, "https://overlay.example"},
		{"the number of hits of the search", got.Web.Search.MaxResults, 10},
		{"the timeout of the search", got.Web.Search.TimeoutMS, 20000},
	}

	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			if c.got != c.want {
				t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
			}
		})
	}
}

// TestTheMergeKeepsTheBaseWhenTheOverlaySaysNothing checks that a layer
// that mentions nothing changes nothing.
//
// A configuration file that names one setting must not wipe out the
// others: a file with a single key in it is a normal file.
func TestTheMergeKeepsTheBaseWhenTheOverlaySaysNothing(t *testing.T) {
	base := Default()

	got := base.merge(Config{}, userScope)

	if got.Model != base.Model {
		t.Errorf("model = %q, want the base value %q", got.Model, base.Model)
	}
	if got.Permissions.Mode != base.Permissions.Mode {
		t.Errorf("mode = %q, want the base value %q", got.Permissions.Mode, base.Permissions.Mode)
	}
	if got.Agent.MaxTurns != base.Agent.MaxTurns {
		t.Errorf("turn cap = %d, want the base value %d", got.Agent.MaxTurns, base.Agent.MaxTurns)
	}
	if got.Sessions.MaxCount != base.Sessions.MaxCount {
		t.Errorf("retention = %d, want the base value %d", got.Sessions.MaxCount, base.Sessions.MaxCount)
	}
	if got.Web.Search.Provider != base.Web.Search.Provider {
		t.Errorf("the engine of the search = %q, want the base value %q", got.Web.Search.Provider, base.Web.Search.Provider)
	}
	if len(got.Providers) != len(base.Providers) {
		t.Errorf("the session holds %d providers, want %d", len(got.Providers), len(base.Providers))
	}
}

// TestTheMergeAddsTheProviders checks that a layer may add a provider and
// that the providers of the layer below survive.
func TestTheMergeAddsTheProviders(t *testing.T) {
	base := Config{Providers: map[string]ProviderConfig{
		"anthropic": {APIType: APITypeAnthropic},
	}}

	overlay := Config{Providers: map[string]ProviderConfig{
		"local": {APIType: APITypeOpenAI, BaseURL: "http://localhost:1234"},
	}}

	got := base.merge(overlay, userScope)

	if _, ok := got.Providers["anthropic"]; !ok {
		t.Error("the provider of the base layer disappeared")
	}
	local, ok := got.Providers["local"]
	if !ok {
		t.Fatalf("the provider of the overlay was not added: %v", got.Providers)
	}
	if local.BaseURL != "http://localhost:1234" {
		t.Errorf("the base url of the new provider = %q, want the value of the overlay", local.BaseURL)
	}
}

// TestTheMergeOfAProviderTakesEveryField checks that a provider is merged
// field by field as well.
//
// A file that names a provider and one setting of it must not drop the
// other settings: naming a key may not silently drop the variable the key
// is read from.
func TestTheMergeOfAProviderTakesEveryField(t *testing.T) {
	base := ProviderConfig{
		APIType:   APITypeAnthropic,
		BaseURL:   "https://base.example",
		APIKeyEnv: "BASE_KEY",
		APIKey:    "the-key-of-the-user",
		WebSearch: WebSearchProvider,
		Models: map[string]ModelConfig{
			"m": {ContextWindow: 1000},
		},
	}

	overlay := ProviderConfig{
		APIType:   APITypeOpenAI,
		BaseURL:   "https://overlay.example",
		APIKeyEnv: "OVERLAY_KEY",
		APIKey:    "the-key-of-the-overlay",
		WebSearch: WebSearchHarness,
		Models: map[string]ModelConfig{
			"m": {ContextWindow: 2000},
			"n": {ContextWindow: 3000},
		},
	}

	got := base.mergeProvider(overlay)

	checks := []struct {
		name string
		got  any
		want any
	}{
		{"the api type", got.APIType, APITypeOpenAI},
		{"the base url", got.BaseURL, "https://overlay.example"},
		{"the variable of the key", got.APIKeyEnv, "OVERLAY_KEY"},
		{"the key itself", got.APIKey, "the-key-of-the-overlay"},
		{"the web search", got.WebSearch, WebSearchHarness},
	}

	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			if c.got != c.want {
				t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
			}
		})
	}

	if got.Models["m"].ContextWindow != 2000 {
		t.Errorf("the context window of m = %d, want 2000", got.Models["m"].ContextWindow)
	}
	if got.Models["n"].ContextWindow != 3000 {
		t.Errorf("the context window of n = %d, want 3000", got.Models["n"].ContextWindow)
	}
}

// TestTheMergeOfAProviderKeepsTheUnmentionedFields checks that a provider
// that names one field keeps the fields it does not name.
func TestTheMergeOfAProviderKeepsTheUnmentionedFields(t *testing.T) {
	base := ProviderConfig{
		APIType:   APITypeAnthropic,
		BaseURL:   "https://base.example",
		APIKeyEnv: "BASE_KEY",
		WebSearch: WebSearchProvider,
	}

	got := base.mergeProvider(ProviderConfig{BaseURL: "https://overlay.example"})

	if got.APIType != APITypeAnthropic {
		t.Errorf("the api type = %q, want it unchanged", got.APIType)
	}
	if got.APIKeyEnv != "BASE_KEY" {
		t.Errorf("the variable of the key = %q, want it unchanged", got.APIKeyEnv)
	}
	if got.WebSearch != WebSearchProvider {
		t.Errorf("the web search = %q, want it unchanged", got.WebSearch)
	}
	if got.BaseURL != "https://overlay.example" {
		t.Errorf("the base url = %q, want the overlay value", got.BaseURL)
	}
}

// TestTheContextWindowOfAModelSurvivesAMergeWithoutOne checks that a
// provider that redeclares a model without its window keeps the window the
// layer below declared.
func TestTheContextWindowOfAModelSurvivesAMergeWithoutOne(t *testing.T) {
	base := ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {ContextWindow: 1000},
		},
	}

	got := base.mergeProvider(ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {},
		},
	})

	if got.Models["m"].ContextWindow != 1000 {
		t.Errorf("the context window of m = %d, want 1000", got.Models["m"].ContextWindow)
	}
}

// TestTheEffortCapabilitiesOfAModelSurviveAMergeWithoutThem checks that a
// provider that redeclares a model without its effort_levels or
// default_effort keeps the values the layer below declared.
func TestTheEffortCapabilitiesOfAModelSurviveAMergeWithoutThem(t *testing.T) {
	base := ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {ContextWindow: 1000, EffortLevels: []string{"low", "medium"}, DefaultEffort: "medium"},
		},
	}

	got := base.mergeProvider(ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {ContextWindow: 2000},
		},
	})

	if got.Models["m"].ContextWindow != 2000 {
		t.Errorf("the context window of m = %d, want 2000", got.Models["m"].ContextWindow)
	}
	if !slices.Equal(got.Models["m"].EffortLevels, []string{"low", "medium"}) {
		t.Errorf("the effort levels of m = %v, want [low medium] kept across the merge", got.Models["m"].EffortLevels)
	}
	if got.Models["m"].DefaultEffort != "medium" {
		t.Errorf("the default effort of m = %q, want medium kept across the merge", got.Models["m"].DefaultEffort)
	}
}

// TestAnOverlayEffortCapabilityWinsOverTheLowerLayer checks that a higher
// layer naming effort_levels and default_effort replaces the lower values
// while the fields it omits are kept.
func TestAnOverlayEffortCapabilityWinsOverTheLowerLayer(t *testing.T) {
	base := ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {ContextWindow: 1000, EffortLevels: []string{"low", "medium"}, DefaultEffort: "medium"},
		},
	}

	got := base.mergeProvider(ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {EffortLevels: []string{"high", "max"}, DefaultEffort: "high"},
		},
	})

	if !slices.Equal(got.Models["m"].EffortLevels, []string{"high", "max"}) {
		t.Errorf("the effort levels of m = %v, want [high max] from the overlay", got.Models["m"].EffortLevels)
	}
	if got.Models["m"].DefaultEffort != "high" {
		t.Errorf("the default effort of m = %q, want high from the overlay", got.Models["m"].DefaultEffort)
	}
	if got.Models["m"].ContextWindow != 1000 {
		t.Errorf("the context window of m = %d, want 1000 kept", got.Models["m"].ContextWindow)
	}
}

// TestTheMergeCreatesTheMapOfTheProviders checks that a layer that adds
// a provider to a configuration without any provider works.
func TestTheMergeCreatesTheMapOfTheProviders(t *testing.T) {
	base := Config{}

	got := base.merge(Config{Providers: map[string]ProviderConfig{
		"local": {APIType: APITypeOpenAI},
	}}, userScope)

	if len(got.Providers) != 1 {
		t.Fatalf("the session holds %d providers, want one: %v", len(got.Providers), got.Providers)
	}
	if got.Providers["local"].APIType != APITypeOpenAI {
		t.Errorf("the api type = %q, want %q", got.Providers["local"].APIType, APITypeOpenAI)
	}
}

// TestTheMergeOfAProviderCreatesTheMapOfTheModels checks that a provider
// that declares a model where there was none works.
func TestTheMergeOfAProviderCreatesTheMapOfTheModels(t *testing.T) {
	base := ProviderConfig{APIType: APITypeAnthropic}

	got := base.mergeProvider(ProviderConfig{
		Models: map[string]ModelConfig{"m": {ContextWindow: 1000}},
	})

	if got.Models["m"].ContextWindow != 1000 {
		t.Errorf("the context window of m = %d, want 1000", got.Models["m"].ContextWindow)
	}
}

// TestTheTwoListsOfTheSwitchedOffPluginsKeepTheirScope checks that the
// list of the user and the list of the project do not end up in the same
// list.
//
// A merged list would let a repository switch off a plugin the user
// installed for themselves.
func TestTheTwoListsOfTheSwitchedOffPluginsKeepTheirScope(t *testing.T) {
	base := Config{Plugins: PluginsConfig{Disabled: []string{"mine"}}}

	got := base.merge(Config{Plugins: PluginsConfig{Disabled: []string{"ours"}}}, projectScope)

	if len(got.Plugins.Disabled) != 1 || got.Plugins.Disabled[0] != "mine" {
		t.Errorf("the list of the user is %v, want [mine]", got.Plugins.Disabled)
	}
	if len(got.Plugins.ProjectDisabled) != 1 || got.Plugins.ProjectDisabled[0] != "ours" {
		t.Errorf("the list of the project is %v, want [ours]", got.Plugins.ProjectDisabled)
	}
}

// TestResolveProviderWithoutAModel checks that a session without a model
// says so instead of guessing one.
func TestResolveProviderWithoutAModel(t *testing.T) {
	cfg := Config{}

	if _, _, err := cfg.ResolveProvider(""); !errors.Is(err, ErrNoModel) {
		t.Fatalf("error = %v, want ErrNoModel", err)
	}
}

// TestTheUnknownProviderIsNamed checks that the error of an unknown
// provider names it: the model wrote the name and the user has to see it.
func TestTheUnknownProviderIsNamed(t *testing.T) {
	cfg := Default()

	_, _, err := cfg.ResolveProvider("nope/some-model")
	if err == nil {
		t.Fatal("ResolveProvider returned no error, want one")
	}

	var unknown *UnknownProviderError
	if !errors.As(err, &unknown) {
		t.Fatalf("error = %v, want an UnknownProviderError", err)
	}
	if unknown.Name != "nope" {
		t.Errorf("the name in the error = %q, want %q", unknown.Name, "nope")
	}
	if unknown.Error() != "unknown provider nope" {
		t.Errorf("the message = %q, want it to name the provider", unknown.Error())
	}
}
