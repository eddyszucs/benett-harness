package provider

import (
	"slices"
	"testing"
)

// TestResolveCapabilitiesPrecedence checks the resolution order of the
// capability record: the embedded snapshot record (including the OpenRouter
// mirror alias) wins, the configuration override replaces the fields it
// names on top of the resolved record, and the legacy family heuristic is
// only a demoted fallback with ok false.
func TestResolveCapabilitiesPrecedence(t *testing.T) {
	type wantRecord struct {
		kind          string
		window        int
		levels        []string
		defaultEffort string
	}
	cases := []struct {
		name     string
		provider string
		model    string
		override *CapabilityOverride
		want     wantRecord
		found    bool
	}{
		{
			// Snapshot: anthropic/claude-sonnet-4-6 kind budget, window
			// 1000000, levels [low, medium, high, max].
			name:     "snapshot record wins over the heuristic",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			want:     wantRecord{kind: "budget", window: 1_000_000, levels: []string{"low", "medium", "high", "max"}},
			found:    true,
		},
		{
			// Snapshot: minimax/MiniMax-M3 kind toggle, window 1000000,
			// no effort levels.
			name:     "snapshot toggle record",
			provider: "minimax",
			model:    "MiniMax-M3",
			want:     wantRecord{kind: "toggle", window: 1_000_000},
			found:    true,
		},
		{
			name:     "override context window effort levels and default effort win over snapshot",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			override: &CapabilityOverride{
				ContextWindow: 12345,
				EffortLevels:  []string{"high", " medium ", "HIGH"},
				DefaultEffort: " HIGH ",
			},
			// The budget kind is preserved; levels are canonicalized and
			// sorted in canonical order.
			want:  wantRecord{kind: "budget", window: 12345, levels: []string{"medium", "high"}, defaultEffort: "high"},
			found: true,
		},
		{
			// Snapshot: zai/glm-4-32b-0414-128k kind none, window 128000.
			name:     "override levels turn a none record into effort",
			provider: "zai",
			model:    "glm-4-32b-0414-128k",
			override: &CapabilityOverride{EffortLevels: []string{"high", "low"}},
			want:     wantRecord{kind: "effort", window: 128_000, levels: []string{"low", "high"}},
			found:    true,
		},
		{
			name:     "heuristic fallback for a custom claude",
			provider: "anthropic",
			model:    "claude-foo-9",
			want:     wantRecord{kind: "budget", window: 0, levels: []string{"low", "medium", "high"}},
			found:    false,
		},
		{
			// Snapshot has no native anthropic/claude-sonnet-4-5 (only
			// the openrouter mirror); an explicit anthropic provider must
			// not resolve through the mirror record.
			name:     "explicit deprecated anthropic id is not served by the openrouter mirror",
			provider: "anthropic",
			model:    "claude-sonnet-4-5",
			want:     wantRecord{kind: "budget", window: 0, levels: []string{"low", "medium", "high"}},
			found:    false,
		},
		{
			// A qualified model names anthropic even when the provider
			// argument is empty; the openrouter mirror must not stand in.
			// The lookup falls through to the legacy family heuristic.
			name:     "qualified deprecated anthropic id with empty provider is heuristic",
			provider: "",
			model:    "anthropic/claude-sonnet-4-5",
			want:     wantRecord{kind: "budget", window: 0, levels: []string{"low", "medium", "high"}},
			found:    false,
		},
		{
			// Snapshot: openrouter/anthropic/claude-sonnet-4.5 mirror is
			// kind toggle, window 1000000.
			name:     "openrouter mirror resolves the toggle record",
			provider: "openrouter",
			model:    "anthropic/claude-sonnet-4-5",
			want:     wantRecord{kind: "toggle", window: 1_000_000},
			found:    true,
		},
		{
			name:     "unknown model is none and not found",
			provider: "anthropic",
			model:    "foo-1",
			want:     wantRecord{kind: "none", window: 0},
			found:    false,
		},
		{
			name:     "ollama model is none and not found",
			provider: "ollama",
			model:    "qwen3:8b",
			want:     wantRecord{kind: "none", window: 0},
			found:    false,
		},
		{
			name:     "override on an unknown model does not make ok true",
			provider: "anthropic",
			model:    "foo-1",
			override: &CapabilityOverride{ContextWindow: 50000, EffortLevels: []string{"low"}},
			want:     wantRecord{kind: "effort", window: 50000, levels: []string{"low"}},
			found:    false,
		},
		{
			name:     "override default effort off normalizes to empty",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			override: &CapabilityOverride{DefaultEffort: "off"},
			want:     wantRecord{kind: "budget", window: 1_000_000, levels: []string{"low", "medium", "high", "max"}},
			found:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, found := ResolveCapabilities(tc.provider, tc.model, tc.override)
			if found != tc.found {
				t.Errorf("found = %v, want %v", found, tc.found)
			}
			if got.ReasoningKind != tc.want.kind {
				t.Errorf("reasoning kind = %q, want %q", got.ReasoningKind, tc.want.kind)
			}
			if got.ContextWindow != tc.want.window {
				t.Errorf("context window = %d, want %d", got.ContextWindow, tc.want.window)
			}
			if !slices.Equal(got.EffortLevels, tc.want.levels) {
				t.Errorf("effort levels = %v, want %v", got.EffortLevels, tc.want.levels)
			}
			if got.DefaultEffort != tc.want.defaultEffort {
				t.Errorf("default effort = %q, want %q", got.DefaultEffort, tc.want.defaultEffort)
			}
		})
	}
}

// TestClampEffortTable checks the highest level the snapshot supports at or
// below the requested level for each reasoning kind and vocabulary word.
func TestClampEffortTable(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		model    string
		request  string
		want     string
	}{
		// Snapshot: deepseek/deepseek-flash levels [low, high, max].
		{name: "deepseek medium clamps to low", provider: "deepseek", model: "deepseek-flash", request: "medium", want: "low"},
		{name: "deepseek high", provider: "deepseek", model: "deepseek-flash", request: "high", want: "high"},
		{name: "deepseek max", provider: "deepseek", model: "deepseek-flash", request: "max", want: "max"},
		{name: "deepseek minimal is below low", provider: "deepseek", model: "deepseek-flash", request: "minimal", want: ""},
		{name: "deepseek none is below low", provider: "deepseek", model: "deepseek-flash", request: "none", want: ""},
		{name: "deepseek xhigh clamps to high", provider: "deepseek", model: "deepseek-flash", request: "xhigh", want: "high"},

		// Snapshot: anthropic/claude-opus-4-8 levels [low, medium, high, xhigh, max].
		{name: "opus xhigh", provider: "anthropic", model: "claude-opus-4-8", request: "xhigh", want: "xhigh"},
		{name: "opus max", provider: "anthropic", model: "claude-opus-4-8", request: "max", want: "max"},

		// Snapshot: anthropic/claude-sonnet-4-6 levels [low, medium, high, max].
		{name: "sonnet minimal is below low", provider: "anthropic", model: "claude-sonnet-4-6", request: "minimal", want: ""},
		{name: "sonnet max", provider: "anthropic", model: "claude-sonnet-4-6", request: "max", want: "max"},

		// Snapshot: openai/gpt-5.6 levels [none, low, medium, high, xhigh, max].
		{name: "gpt none stays none", provider: "openai", model: "gpt-5.6", request: "none", want: "none"},
		{name: "gpt minimal clamps to none", provider: "openai", model: "gpt-5.6", request: "minimal", want: "none"},

		// Normalization of the requested value.
		{name: "empty request is off", provider: "anthropic", model: "claude-sonnet-4-6", request: "", want: ""},
		{name: "off request is off", provider: "anthropic", model: "claude-sonnet-4-6", request: "off", want: ""},
		{name: "padded upper request is normalized", provider: "anthropic", model: "claude-sonnet-4-6", request: " HIGH ", want: "high"},
		{name: "unknown request is off", provider: "anthropic", model: "claude-sonnet-4-6", request: "turbo", want: ""},

		// Snapshot: minimax/MiniMax-M3 and zai/glm-5.1 are kind toggle
		// with no effort levels.
		{name: "minimax toggle sends no level", provider: "minimax", model: "MiniMax-M3", request: "high", want: ""},
		{name: "minimax toggle max sends no level", provider: "minimax", model: "MiniMax-M3", request: "max", want: ""},
		{name: "glm toggle sends no level", provider: "zai", model: "glm-5.1", request: "high", want: ""},
		{name: "glm toggle xhigh sends no level", provider: "zai", model: "glm-5.1", request: "xhigh", want: ""},

		// Snapshot: zai/glm-4-32b-0414-128k is kind none with no levels.
		{name: "none-kind model sends no level", provider: "zai", model: "glm-4-32b-0414-128k", request: "high", want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClampEffort(tc.provider, tc.model, tc.request); got != tc.want {
				t.Errorf("ClampEffort(%q, %q, %q) = %q, want %q",
					tc.provider, tc.model, tc.request, got, tc.want)
			}
		})
	}
}

// TestClampEffortWithOverride checks that a configuration override replaces
// the snapshot levels for clamping and that a recorded default effort is
// never sent in place of an empty request.
func TestClampEffortWithOverride(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		model    string
		request  string
		override *CapabilityOverride
		want     string
	}{
		{
			name:     "override levels clamp the request",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			request:  "high",
			override: &CapabilityOverride{EffortLevels: []string{"low", "medium"}},
			want:     "medium",
		},
		{
			name:     "override levels are canonicalized before clamping",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			request:  "max",
			override: &CapabilityOverride{EffortLevels: []string{"high", "low", "high"}},
			want:     "high",
		},
		{
			name:     "override levels above the request send nothing",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			request:  "low",
			override: &CapabilityOverride{EffortLevels: []string{"medium", "high"}},
			want:     "",
		},
		{
			name:     "override default effort is never auto-sent on an empty request",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			request:  "",
			override: &CapabilityOverride{DefaultEffort: "high"},
			want:     "",
		},
		{
			name:     "override default effort is never auto-sent on off",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			request:  "off",
			override: &CapabilityOverride{DefaultEffort: "high"},
			want:     "",
		},
		{
			name:     "override default effort does not replace a requested level",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			request:  "high",
			override: &CapabilityOverride{DefaultEffort: "low"},
			want:     "high",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClampEffortWithOverride(tc.provider, tc.model, tc.request, tc.override); got != tc.want {
				t.Errorf("ClampEffortWithOverride(%q, %q, %q) = %q, want %q",
					tc.provider, tc.model, tc.request, got, tc.want)
			}
		})
	}

	// The default effort is recorded on the resolved record even though it
	// is never sent for an empty request.
	record, found := ResolveCapabilities("anthropic", "claude-sonnet-4-6", &CapabilityOverride{DefaultEffort: "high"})
	if !found {
		t.Fatal("the snapshot model was not found")
	}
	if record.DefaultEffort != "high" {
		t.Errorf("recorded default effort = %q, want high", record.DefaultEffort)
	}
	if got := ClampEffortFor(record, ""); got != "" {
		t.Errorf("ClampEffortFor(record, \"\") = %q, want empty", got)
	}
}

// TestEffortSendableFor checks whether the wire layer would send a reasoning
// setting for a requested level on a resolved snapshot record, inferring the
// wire format from the embedded catalog.
func TestEffortSendableFor(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		model    string
		request  string
		override *CapabilityOverride
		want     bool
	}{
		// Snapshot: deepseek/deepseek-flash levels [low, high, max].
		{name: "deepseek medium clamps low and is sendable", provider: "deepseek", model: "deepseek-flash", request: "medium", want: true},
		{name: "deepseek minimal clamps to nothing and is not sendable", provider: "deepseek", model: "deepseek-flash", request: "minimal", want: false},

		// Snapshot: anthropic/claude-haiku-4-5 budget with no levels.
		{name: "haiku low derives a budget and is sendable", provider: "anthropic", model: "claude-haiku-4-5", request: "low", want: true},
		{name: "haiku none sends no block", provider: "anthropic", model: "claude-haiku-4-5", request: "none", want: false},
		{name: "haiku off is always sendable", provider: "anthropic", model: "claude-haiku-4-5", request: "off", want: true},
		// Both records clamp: haiku has no levels, qwen has budget-with-no-
		// levels on its OpenAI wire (sends nothing), gpt-5.6 is OpenAI format.
		{name: "qwen budget without levels on the openai wire sends nothing", provider: "qwen", model: "qwen3.6-flash", request: "high", want: false},
		{name: "gpt-5.6 none is sent by the openai wire", provider: "openai", model: "gpt-5.6", request: "none", want: true},

		// Snapshot: anthropic/claude-sonnet-4-6 budget with levels [low, medium, high, max].
		{name: "sonnet minimal misses the budget-with-levels clamp", provider: "anthropic", model: "claude-sonnet-4-6", request: "minimal", want: false},
		{name: "sonnet medium is sendable", provider: "anthropic", model: "claude-sonnet-4-6", request: "medium", want: true},
		{name: "sonnet empty is off and sendable", provider: "anthropic", model: "claude-sonnet-4-6", request: "", want: true},

		// Snapshot: zai/glm-5.1 kind toggle, no levels: Z.ai forces thinking on.
		{name: "zai toggle high is sendable", provider: "zai", model: "glm-5.1", request: "high", want: true},
		{name: "zai toggle none sends nothing", provider: "zai", model: "glm-5.1", request: "none", want: false},

		// Snapshot: minimax/MiniMax-M3 kind toggle, no levels, non-Z.ai provider.
		{name: "minimax toggle high is not sendable", provider: "minimax", model: "MiniMax-M3", request: "high", want: false},
		{name: "minimax toggle off is sendable", provider: "minimax", model: "MiniMax-M3", request: "off", want: true},
		// Snapshot: minimax/MiniMax-M3.1-Flash effort kind on the Anthropic wire.
		{name: "minimax effort record high is sendable", provider: "minimax", model: "MiniMax-M3.1-Flash", request: "high", want: true},

		// Ollama never receives an effort except off.
		{name: "ollama high is not sendable", provider: "ollama", model: "qwen3:8b", request: "high", want: false},
		{name: "ollama off is sendable", provider: "ollama", model: "qwen3:8b", request: "off", want: true},

		// Unknown heuristic none model.
		{name: "unknown high is not sendable", provider: "anthropic", model: "foo-1", request: "high", want: false},
		{name: "unknown off is sendable", provider: "anthropic", model: "foo-1", request: "off", want: true},

		// Heuristic model absent from the snapshot: the legacy wire mappings.
		{name: "heuristic anthropic claude high is sendable", provider: "anthropic", model: "claude-foo-9", request: "high", want: true},
		{name: "heuristic anthropic claude max is not sendable", provider: "anthropic", model: "claude-foo-9", request: "max", want: false},
		{name: "heuristic anthropic glm high maps to max and is sendable", provider: "zai", model: "glm-foo-9", request: "high", want: true},
		{name: "heuristic anthropic glm max is not sendable", provider: "zai", model: "glm-foo-9", request: "max", want: false},
		{name: "heuristic openai deepseek high is sent verbatim", provider: "deepseek", model: "deepseek-v9", request: "high", want: true},
		{name: "heuristic openai deepseek none is sent verbatim", provider: "deepseek", model: "deepseek-v9", request: "none", want: true},
		{name: "heuristic openai deepseek minimal is sent verbatim", provider: "deepseek", model: "deepseek-v9", request: "minimal", want: true},
		{name: "heuristic openai deepseek xhigh is sent verbatim", provider: "deepseek", model: "deepseek-v9", request: "xhigh", want: true},

		// Override-aware resolution.
		{name: "override levels make a high request sendable through the clamp", provider: "anthropic", model: "claude-sonnet-4-6", request: "high", override: &CapabilityOverride{EffortLevels: []string{"low", "medium"}}, want: true},
		{name: "override levels without a level at or below the request are not sendable", provider: "anthropic", model: "claude-sonnet-4-6", request: "minimal", override: &CapabilityOverride{EffortLevels: []string{"low", "medium"}}, want: false},
		{name: "override default effort leaves an empty request off", provider: "anthropic", model: "claude-sonnet-4-6", request: "", override: &CapabilityOverride{DefaultEffort: "high"}, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffortSendableFor(tc.provider, tc.model, tc.request, tc.override); got != tc.want {
				t.Errorf("EffortSendableFor(%q, %q, %q) = %v, want %v",
					tc.provider, tc.model, tc.request, got, tc.want)
			}
		})
	}
}

// TestEffortSendableForFormat checks the explicit wire-format path: a
// capability record is judged by the format of the provider that serves it,
// not by the catalog name alone (a custom provider's api_type is known only
// to the configuration).
func TestEffortSendableForFormat(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		apiType  string
		model    string
		request  string
		override *CapabilityOverride
		want     bool
	}{
		// anthropic/claude-haiku-4-5 is a budget record without levels.
		{name: "budget without levels sends on the anthropic wire", provider: "anthropic", apiType: "anthropic", model: "claude-haiku-4-5", request: "high", want: true},
		{name: "budget without levels sends nothing on the openai wire", provider: "anthropic", apiType: "openai", model: "claude-haiku-4-5", request: "high", want: false},
		{name: "budget without levels sends nothing on an unknown format", provider: "anthropic", apiType: "", model: "claude-haiku-4-5", request: "high", want: false},
		{name: "heuristic claude on an openai-format custom provider sends nothing", provider: "custom", apiType: "openai", model: "claude-haiku-4-5", request: "high", want: false},
		{name: "heuristic claude max on the anthropic wire sends nothing", provider: "anthropic", apiType: "anthropic", model: "claude-foo-9", request: "max", want: false},
		{name: "heuristic openai deepseek none is sent verbatim", provider: "deepseek", apiType: "openai", model: "deepseek-v9", request: "none", want: true},
		{name: "heuristic openai deepseek minimal is sent verbatim", provider: "deepseek", apiType: "openai", model: "deepseek-v9", request: "minimal", want: true},
		{name: "heuristic openai deepseek xhigh is sent verbatim", provider: "deepseek", apiType: "openai", model: "deepseek-v9", request: "xhigh", want: true},
		{name: "heuristic deepseek on the anthropic wire sends nothing", provider: "deepseek", apiType: "anthropic", model: "deepseek-v9", request: "high", want: false},
		{name: "heuristic unknown format sends nothing", provider: "anthropic", apiType: "", model: "claude-foo-9", request: "high", want: false},
		{name: "configured heuristic record uses the capability path", provider: "custom", apiType: "openai", model: "weird-1", request: "high", override: &CapabilityOverride{EffortLevels: []string{"low", "high"}}, want: true},
		// Snapshot zai toggle: only anthropic + zai + non-none sends.
		{name: "zai toggle sends on the anthropic wire", provider: "zai", apiType: "anthropic", model: "glm-5.1", request: "high", want: true},
		{name: "zai toggle sends nothing on the openai wire", provider: "zai", apiType: "openai", model: "glm-5.1", request: "high", want: false},
		{name: "zai toggle none sends nothing", provider: "zai", apiType: "anthropic", model: "glm-5.1", request: "none", want: false},
		// Snapshot gpt-5.6 has an explicit none level; the openai wire sends it.
		{name: "gpt-5.6 none sends on the openai wire", provider: "openai", apiType: "openai", model: "gpt-5.6", request: "none", want: true},
		{name: "gpt-5.6 none sends nothing on the anthropic wire", provider: "openai", apiType: "anthropic", model: "gpt-5.6", request: "none", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffortSendableForFormat(tc.provider, tc.apiType, tc.model, tc.request, tc.override); got != tc.want {
				t.Errorf("EffortSendableForFormat(%q, %q, %q, %q) = %v, want %v",
					tc.provider, tc.apiType, tc.model, tc.request, got, tc.want)
			}
		})
	}
}

// TestEffortSendableDirect checks EffortSendable against a resolved record,
// its found flag and the wire format, including the demoted heuristic
// fallback.
func TestEffortSendableDirect(t *testing.T) {
	t.Run("snapshot record", func(t *testing.T) {
		record, found := CapabilitiesFor("anthropic", "claude-sonnet-4-6")
		if !found {
			t.Fatal("the snapshot model was not found")
		}
		if !EffortSendable(record, found, "anthropic", "anthropic", "claude-sonnet-4-6", "high") {
			t.Error("high on sonnet-4-6 is not sendable")
		}
		if EffortSendable(record, found, "anthropic", "anthropic", "claude-sonnet-4-6", "minimal") {
			t.Error("minimal on sonnet-4-6 should not be sendable")
		}
	})

	t.Run("heuristic budget record", func(t *testing.T) {
		record, found := CapabilitiesFor("anthropic", "claude-foo-9")
		if found {
			t.Fatal("the heuristic fallback reported found true")
		}
		if !EffortSendable(record, found, "anthropic", "anthropic", "claude-foo-9", "high") {
			t.Error("high on a heuristic budget record should be sendable")
		}
		if EffortSendable(record, found, "anthropic", "anthropic", "claude-foo-9", "minimal") {
			t.Error("minimal on a heuristic budget record should not be sendable")
		}
		if EffortSendable(record, found, "anthropic", "anthropic", "claude-foo-9", "max") {
			t.Error("max on a heuristic budget record should not be sendable")
		}
		if !EffortSendable(record, found, "anthropic", "anthropic", "claude-foo-9", "off") {
			t.Error("off should always be sendable")
		}
	})

	t.Run("heuristic none record", func(t *testing.T) {
		record, found := CapabilitiesFor("anthropic", "foo-1")
		if found {
			t.Fatal("the unknown model reported found true")
		}
		if EffortSendable(record, found, "anthropic", "anthropic", "foo-1", "high") {
			t.Error("high on a none record should not be sendable")
		}
		if !EffortSendable(record, found, "anthropic", "anthropic", "foo-1", "off") {
			t.Error("off should always be sendable")
		}
	})

	t.Run("heuristic openai record sends the level verbatim", func(t *testing.T) {
		record, found := CapabilitiesFor("deepseek", "deepseek-v9")
		if found {
			t.Fatal("deepseek-v9 should not have a snapshot record")
		}
		for _, level := range []string{"none", "minimal", "xhigh"} {
			if !EffortSendable(record, found, "deepseek", "openai", "deepseek-v9", level) {
				t.Errorf("%s on a heuristic openai record should be sendable", level)
			}
			if EffortSendable(record, found, "deepseek", "anthropic", "deepseek-v9", level) {
				t.Errorf("%s on a heuristic anthropic record should not be sendable", level)
			}
		}
	})
}
