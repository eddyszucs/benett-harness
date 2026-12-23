package config

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// TestModelCapabilityFieldsParseFromConfiguration checks the JSON keys
// effort_levels and default_effort decode into ModelConfig.
func TestModelCapabilityFieldsParseFromConfiguration(t *testing.T) {
	var cfg Config
	body := `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
		`"context_window":12345,"effort_levels":["low","high"],"default_effort":"medium"}}}}}`
	if err := json.Unmarshal([]byte(body), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	mc := cfg.Providers["anthropic"].Models["claude-sonnet-4-6"]
	if mc.ContextWindow != 12345 {
		t.Errorf("context window = %d, want 12345", mc.ContextWindow)
	}
	if !slices.Equal(mc.EffortLevels, []string{"low", "high"}) {
		t.Errorf("effort levels = %v, want [low high]", mc.EffortLevels)
	}
	if mc.DefaultEffort != "medium" {
		t.Errorf("default effort = %q, want medium", mc.DefaultEffort)
	}
}

// TestModelCapabilityFieldsNormalizeOnLoad checks that Load normalizes the
// effort vocabulary of a declared model and that "off" clears the default
// effort.
func TestModelCapabilityFieldsNormalizeOnLoad(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		model       string
		wantLevels  []string
		wantDefault string
	}{
		{
			name: "levels lowercased trimmed deduped and ordered by first appearance",
			body: `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
				`"effort_levels":["HIGH"," low ","high","max"],"default_effort":" HIGH "}}}}}`,
			model:       "claude-sonnet-4-6",
			wantLevels:  []string{"high", "low", "max"},
			wantDefault: "high",
		},
		{
			name: "extended vocabulary accepted and none stays distinct",
			body: `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
				`"effort_levels":["none","minimal","xhigh","max"],"default_effort":"none"}}}}}`,
			model:       "claude-sonnet-4-6",
			wantLevels:  []string{"none", "minimal", "xhigh", "max"},
			wantDefault: "none",
		},
		{
			name: "default effort off clears to empty",
			body: `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
				`"effort_levels":["low","high"],"default_effort":"off"}}}}}`,
			model:       "claude-sonnet-4-6",
			wantLevels:  []string{"low", "high"},
			wantDefault: "",
		},
		{
			name: "default effort empty stays empty",
			body: `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
				`"effort_levels":["low"],"default_effort":""}}}}}`,
			model:       "claude-sonnet-4-6",
			wantLevels:  []string{"low"},
			wantDefault: "",
		},
		{
			name: "omitted capability fields stay omitted",
			body: `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
				`"context_window":12345}}}}}`,
			model:       "claude-sonnet-4-6",
			wantLevels:  nil,
			wantDefault: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			paths := effortTestPaths(t)
			writeUserConfig(t, paths, tc.body)
			cfg, err := Load(paths)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			mc := cfg.Providers["anthropic"].Models[tc.model]
			if !slices.Equal(mc.EffortLevels, tc.wantLevels) {
				t.Errorf("effort levels = %v, want %v", mc.EffortLevels, tc.wantLevels)
			}
			if mc.DefaultEffort != tc.wantDefault {
				t.Errorf("default effort = %q, want %q", mc.DefaultEffort, tc.wantDefault)
			}
		})
	}
}

// TestInvalidModelCapabilityFieldsFailLoad checks that an unknown effort
// word in default_effort or effort_levels, and "off" inside effort_levels,
// fail the load loudly instead of silently dropping the capability.
func TestInvalidModelCapabilityFieldsFailLoad(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantText []string
	}{
		{
			name: "unknown default effort",
			body: `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
				`"default_effort":"turbo"}}}}}`,
			wantText: []string{"default_effort", "turbo"},
		},
		{
			name: "off in an effort level list",
			body: `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
				`"effort_levels":["low","off"]}}}}}`,
			wantText: []string{"effort_levels", `"off"`},
		},
		{
			name: "empty entry in an effort level list",
			body: `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
				`"effort_levels":["low"," "]}}}}}`,
			wantText: []string{"effort_levels", "is not a level"},
		},
		{
			name: "unknown effort in an effort level list",
			body: `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{` +
				`"effort_levels":["low","turbo"]}}}}}`,
			wantText: []string{"effort_levels", "turbo"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			paths := effortTestPaths(t)
			writeUserConfig(t, paths, tc.body)
			_, err := Load(paths)
			if err == nil {
				t.Fatal("Load returned no error for an invalid model capability")
			}
			for _, want := range tc.wantText {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to contain %q", err, want)
				}
			}
		})
	}
}

// TestCapabilityOverrideFor checks the declaration lookup of the capability
// override: qualified and bare-unambiguous models resolve, ambiguous bare
// declarations return false, and a declaration that sets no capability field
// is not an override.
func TestCapabilityOverrideFor(t *testing.T) {
	newCfg := func() Config {
		cfg := Default()
		pc := cfg.Providers["anthropic"]
		pc.Models = map[string]ModelConfig{
			"claude-sonnet-4-6": {
				ContextWindow: 12345,
				EffortLevels:  []string{"low", "high"},
				DefaultEffort: "medium",
			},
			"claude-plain":  {},
			"claude-hinted": {DefaultEffort: "high"},
		}
		cfg.Providers["anthropic"] = pc
		openrouter := cfg.Providers["openrouter"]
		openrouter.Models = map[string]ModelConfig{
			"openrouter/anthropic/claude-sonnet-4.5": {
				EffortLevels: []string{"low", "high"},
			},
			"openrouter/anthropic/claude-sonnet-4-5": {
				ContextWindow: 4321,
			},
		}
		cfg.Providers["openrouter"] = openrouter
		return cfg
	}

	type wantOverride struct {
		contextWindow int
		effortLevels  []string
		defaultEffort string
	}
	cases := []struct {
		name         string
		providerName string
		model        string
		want         wantOverride
		ok           bool
	}{
		{
			name:  "qualified model resolves",
			model: "anthropic/claude-sonnet-4-6",
			want:  wantOverride{contextWindow: 12345, effortLevels: []string{"low", "high"}, defaultEffort: "medium"},
			ok:    true,
		},
		{
			name:         "explicit provider and bare model resolves",
			providerName: "anthropic",
			model:        "claude-sonnet-4-6",
			want:         wantOverride{contextWindow: 12345, effortLevels: []string{"low", "high"}, defaultEffort: "medium"},
			ok:           true,
		},
		{
			name:         "explicit provider with qualified model resolves",
			providerName: "anthropic",
			model:        "anthropic/claude-sonnet-4-6",
			want:         wantOverride{contextWindow: 12345, effortLevels: []string{"low", "high"}, defaultEffort: "medium"},
			ok:           true,
		},
		{
			name:         "explicit provider slash model resolves provider-qualified effort key",
			providerName: "openrouter",
			model:        "anthropic/claude-sonnet-4.5",
			want:         wantOverride{effortLevels: []string{"low", "high"}},
			ok:           true,
		},
		{
			name:         "explicit provider slash model resolves provider-qualified window key",
			providerName: "openrouter",
			model:        "anthropic/claude-sonnet-4-5",
			want:         wantOverride{contextWindow: 4321},
			ok:           true,
		},
		{
			name:  "bare model declared by one provider resolves",
			model: "claude-sonnet-4-6",
			want:  wantOverride{contextWindow: 12345, effortLevels: []string{"low", "high"}, defaultEffort: "medium"},
			ok:    true,
		},
		{
			name:  "default effort alone is a declared override",
			model: "anthropic/claude-hinted",
			want:  wantOverride{defaultEffort: "high"},
			ok:    true,
		},
		{
			name:  "declaration without capability fields is not an override",
			model: "anthropic/claude-plain",
			ok:    false,
		},
		{
			name:         "explicit provider with declaration without capability fields",
			providerName: "anthropic",
			model:        "claude-plain",
			ok:           false,
		},
		{
			name:  "unknown bare model",
			model: "claude-absent",
			ok:    false,
		},
		{
			name:  "unknown qualified provider",
			model: "nope/some-model",
			ok:    false,
		},
		{
			name:         "unknown explicit provider",
			providerName: "nope",
			model:        "some-model",
			ok:           false,
		},
	}

	cfg := newCfg()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := cfg.CapabilityOverrideFor(tc.providerName, tc.model)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (override %+v)", ok, tc.ok, got)
			}
			if !ok {
				return
			}
			if got.ContextWindow != tc.want.contextWindow {
				t.Errorf("context window = %d, want %d", got.ContextWindow, tc.want.contextWindow)
			}
			if !slices.Equal(got.EffortLevels, tc.want.effortLevels) {
				t.Errorf("effort levels = %v, want %v", got.EffortLevels, tc.want.effortLevels)
			}
			if got.DefaultEffort != tc.want.defaultEffort {
				t.Errorf("default effort = %q, want %q", got.DefaultEffort, tc.want.defaultEffort)
			}
		})
	}

	// An ambiguous bare declaration resolves to neither provider.
	ambiguous := Default()
	pc := ambiguous.Providers["minimax"]
	pc.Models = map[string]ModelConfig{}
	ambiguous.Providers["minimax"] = pc
	ambiguous.Providers["other"] = ProviderConfig{
		APIType: APITypeOpenAI,
		BaseURL: "http://localhost:11434/v1",
		Models:  map[string]ModelConfig{"shared": {ContextWindow: 999, EffortLevels: []string{"low"}}},
	}
	ambiguous.Providers["third"] = ProviderConfig{
		APIType: APITypeAnthropic,
		BaseURL: "https://third.example",
		Models:  map[string]ModelConfig{"shared": {ContextWindow: 1000, EffortLevels: []string{"high"}}},
	}
	t.Run("ambiguous bare model returns false", func(t *testing.T) {
		if got, ok := ambiguous.CapabilityOverrideFor("", "shared"); ok {
			t.Errorf("ambiguous bare override = %+v, want false", got)
		}
		if got, ok := ambiguous.CapabilityOverrideFor("", "shared"); ok {
			t.Errorf("second ambiguous lookup = %+v, want false", got)
		}
	})
	t.Run("explicit provider disambiguates", func(t *testing.T) {
		got, ok := ambiguous.CapabilityOverrideFor("other", "shared")
		if !ok || got.ContextWindow != 999 || !slices.Equal(got.EffortLevels, []string{"low"}) {
			t.Errorf("other override = %+v, %v; want window 999 levels [low]", got, ok)
		}
		got, ok = ambiguous.CapabilityOverrideFor("third", "shared")
		if !ok || got.ContextWindow != 1000 || !slices.Equal(got.EffortLevels, []string{"high"}) {
			t.Errorf("third override = %+v, %v; want window 1000 levels [high]", got, ok)
		}
	})
}

// TestModelCapabilitiesSurviveAndReplaceAcrossLoadLayers checks the merge of
// the two new model fields through Load: a higher layer that omits them
// inherits the lower layer, and a higher layer that names them replaces it.
func TestModelCapabilitiesSurviveAndReplaceAcrossLoadLayers(t *testing.T) {
	t.Run("higher layer omitting them inherits the lower layer", func(t *testing.T) {
		paths := effortTestPaths(t)
		writeUserConfig(t, paths, `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{`+
			`"effort_levels":["LOW","high"],"default_effort":"MEDIUM"}}}}}`)
		writeProjectConfig(t, paths, `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{`+
			`"context_window":12345}}}}}`)

		cfg, err := Load(paths)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		mc := cfg.Providers["anthropic"].Models["claude-sonnet-4-6"]
		if mc.ContextWindow != 12345 {
			t.Errorf("context window = %d, want 12345 from the project", mc.ContextWindow)
		}
		if !slices.Equal(mc.EffortLevels, []string{"low", "high"}) {
			t.Errorf("effort levels = %v, want [low high] inherited from the user", mc.EffortLevels)
		}
		if mc.DefaultEffort != "medium" {
			t.Errorf("default effort = %q, want medium inherited from the user", mc.DefaultEffort)
		}
	})

	t.Run("higher layer naming them replaces the lower layer", func(t *testing.T) {
		paths := effortTestPaths(t)
		writeUserConfig(t, paths, `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{`+
			`"effort_levels":["low","high"],"default_effort":"medium"}}}}}`)
		writeProjectConfig(t, paths, `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{`+
			`"effort_levels":["MAX"],"default_effort":"XHIGH"}}}}}`)

		cfg, err := Load(paths)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		mc := cfg.Providers["anthropic"].Models["claude-sonnet-4-6"]
		if !slices.Equal(mc.EffortLevels, []string{"max"}) {
			t.Errorf("effort levels = %v, want [max] from the project", mc.EffortLevels)
		}
		if mc.DefaultEffort != "xhigh" {
			t.Errorf("default effort = %q, want xhigh from the project", mc.DefaultEffort)
		}
	})
}
