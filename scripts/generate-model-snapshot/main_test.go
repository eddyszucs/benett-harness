package main

import (
	"slices"
	"testing"
)

// TestReasoningMapping checks the models.dev reasoning options to the
// harness ReasoningKind and effort levels mapping.
func TestReasoningMapping(t *testing.T) {
	cases := []struct {
		name       string
		model      apiModel
		wantKind   string
		wantLevels []string
	}{
		{
			name: "effort values are canonicalized sorted deduped and unknown dropped",
			model: apiModel{ReasoningOptions: []apiReasonOpt{{
				Type:   "effort",
				Values: []string{"HIGH", " low ", "medium", "turbo", "high", "xhigh", " NONE "},
			}}},
			wantKind:   "effort",
			wantLevels: []string{"none", "low", "medium", "high", "xhigh"},
		},
		{
			name: "effort option with only unknown values keeps effort and no levels",
			model: apiModel{ReasoningOptions: []apiReasonOpt{{
				Type:   "effort",
				Values: []string{"turbo", "bogus"},
			}}},
			wantKind:   "effort",
			wantLevels: nil,
		},
		{
			name: "toggle with effort and budget_tokens maps to budget with levels kept",
			model: apiModel{ReasoningOptions: []apiReasonOpt{
				{Type: "toggle"},
				{Type: "effort", Values: []string{"high", "low", "high"}},
				{Type: "budget_tokens"},
			}},
			wantKind:   "budget",
			wantLevels: []string{"low", "high"},
		},
		{
			name: "budget_tokens alone is budget without levels",
			model: apiModel{ReasoningOptions: []apiReasonOpt{{
				Type:   "budget_tokens",
				Values: []string{"4096"},
			}}},
			wantKind:   "budget",
			wantLevels: nil,
		},
		{
			name:       "toggle alone is toggle",
			model:      apiModel{ReasoningOptions: []apiReasonOpt{{Type: "toggle"}}},
			wantKind:   "toggle",
			wantLevels: nil,
		},
		{
			name:       "reasoning true with no options is toggle",
			model:      apiModel{Reasoning: true},
			wantKind:   "toggle",
			wantLevels: nil,
		},
		{
			name:       "reasoning false with no options is none",
			model:      apiModel{Reasoning: false},
			wantKind:   "none",
			wantLevels: nil,
		},
		{
			name: "reasoning true with only unknown option type falls back to toggle",
			model: apiModel{
				Reasoning:        true,
				ReasoningOptions: []apiReasonOpt{{Type: "unknown"}},
			},
			wantKind:   "toggle",
			wantLevels: nil,
		},
		{
			name: "reasoning false with only unknown option type falls back to none",
			model: apiModel{
				Reasoning:        false,
				ReasoningOptions: []apiReasonOpt{{Type: "unknown"}},
			},
			wantKind:   "none",
			wantLevels: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, levels := reasoning(tc.model)
			if kind != tc.wantKind {
				t.Errorf("kind = %q, want %q", kind, tc.wantKind)
			}
			if !slices.Equal(levels, tc.wantLevels) {
				t.Errorf("levels = %v, want %v", levels, tc.wantLevels)
			}
		})
	}
}

// TestKeepModelFilter checks the snapshot filter for deprecated, non-chat
// and audio/generation entries and that missing metadata is kept.
func TestKeepModelFilter(t *testing.T) {
	cases := []struct {
		name           string
		model          apiModel
		want           bool
		wantDeprecated int
		wantFiltered   int
	}{
		{
			name:           "deprecated status excluded",
			model:          apiModel{Status: "deprecated"},
			want:           false,
			wantDeprecated: 1,
		},
		{
			name:         "embedding type excluded",
			model:        apiModel{Type: "embedding"},
			want:         false,
			wantFiltered: 1,
		},
		{
			name:  "type chat kept",
			model: apiModel{Type: "chat"},
			want:  true,
		},
		{
			name: "audio-only output without tool calling excluded",
			model: apiModel{
				Modalities: &apiModalities{Output: []string{"audio"}},
				ToolCall:   false,
			},
			want:         false,
			wantFiltered: 1,
		},
		{
			name: "text and audio output with tool calling kept",
			model: apiModel{
				Modalities: &apiModalities{Output: []string{"text", "audio"}},
				ToolCall:   true,
			},
			want: true,
		},
		{
			name: "text and audio output without tool calling excluded",
			model: apiModel{
				Modalities: &apiModalities{Output: []string{"text", "audio"}},
				ToolCall:   false,
			},
			want:         false,
			wantFiltered: 1,
		},
		{
			name: "text-only output without tool calling kept",
			model: apiModel{
				Modalities: &apiModalities{Output: []string{"text"}},
				ToolCall:   false,
			},
			want: true,
		},
		{
			name:  "missing metadata kept",
			model: apiModel{},
			want:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stats := &buildStats{}
			got := keepModel(tc.model, stats)
			if got != tc.want {
				t.Errorf("keepModel = %v, want %v", got, tc.want)
			}
			if stats.deprecated != tc.wantDeprecated {
				t.Errorf("stats.deprecated = %d, want %d", stats.deprecated, tc.wantDeprecated)
			}
			if stats.filtered != tc.wantFiltered {
				t.Errorf("stats.filtered = %d, want %d", stats.filtered, tc.wantFiltered)
			}
		})
	}
}

// TestCanonicalKey checks the deduplication key for native entries,
// OpenRouter mirrors and an explicit canonical_model_id.
func TestCanonicalKey(t *testing.T) {
	cases := []struct {
		name   string
		source string
		id     string
		model  apiModel
		want   string
	}{
		{
			name:   "explicit canonical_model_id is trimmed",
			source: "openrouter",
			id:     "vendor/model",
			model:  apiModel{CanonicalModelID: "  anthropic/claude-sonnet-4-5  "},
			want:   "anthropic/claude-sonnet-4-5",
		},
		{
			name:   "openrouter without canonical uses its own id",
			source: "openrouter",
			id:     "anthropic/claude-sonnet-4.5",
			model:  apiModel{},
			want:   "anthropic/claude-sonnet-4.5",
		},
		{
			name:   "native without canonical uses source slash id",
			source: "anthropic",
			id:     "claude-sonnet-4-6",
			model:  apiModel{},
			want:   "anthropic/claude-sonnet-4-6",
		},
		{
			name:   "native with canonical uses the canonical id",
			source: "google",
			id:     "gemini-4-carbon",
			model:  apiModel{CanonicalModelID: "google/gemini-4-carbon"},
			want:   "google/gemini-4-carbon",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := canonicalKey(tc.source, tc.id, tc.model); got != tc.want {
				t.Errorf("canonicalKey(%q, %q) = %q, want %q", tc.source, tc.id, got, tc.want)
			}
		})
	}
}

// TestBuildDeduplicatesOpenRouterMirrors checks that build drops an
// OpenRouter mirror when a kept native model has the same canonical key and
// keeps the mirror when no native model matches. The fixture carries only
// the provider keys build requires, so no network call is made.
func TestBuildDeduplicatesOpenRouterMirrors(t *testing.T) {
	const fixture = `{
	  "anthropic": {"models": {
	    "claude-native": {"id": "claude-native", "limit": {"context": 1000000}},
	    "claude-sonnet-x": {"id": "claude-sonnet-x"},
	    "claude-old": {"id": "claude-old", "status": "deprecated"}
	  }},
	  "openai": {"models": {}},
	  "google": {"models": {}},
	  "deepseek": {"models": {}},
	  "xai": {"models": {}},
	  "zai": {"models": {}},
	  "alibaba": {"models": {}},
	  "moonshotai": {"models": {}},
	  "minimax": {"models": {}},
	  "openrouter": {"models": {
	    "anthropic/claude-native": {
	      "id": "anthropic/claude-native",
	      "canonical_model_id": "anthropic/claude-native"
	    },
	    "anthropic/claude-sonnet-x": {"id": "anthropic/claude-sonnet-x"},
	    "anthropic/claude-mirror-only": {"id": "anthropic/claude-mirror-only"}
	  }}
	}`

	catalog, stats, err := build([]byte(fixture))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if stats.deprecated != 1 {
		t.Errorf("stats.deprecated = %d, want 1 (claude-old)", stats.deprecated)
	}
	if stats.deduped != 2 {
		t.Errorf("stats.deduped = %d, want 2 (both native mirrors dropped)", stats.deduped)
	}
	if stats.filtered != 0 {
		t.Errorf("stats.filtered = %d, want 0", stats.filtered)
	}

	got := make([]string, 0, len(catalog))
	for _, entry := range catalog {
		got = append(got, entry.Provider+"/"+entry.Model)
	}
	want := []string{
		"anthropic/claude-native",
		"anthropic/claude-sonnet-x",
		"openrouter/anthropic/claude-mirror-only",
	}
	if !slices.Equal(got, want) {
		t.Errorf("catalog entries = %v, want %v", got, want)
	}
}

// TestToSnapshotModelMapsCostLimitsAndCapabilities checks the field mapping
// of one upstream apiModel to the snapshot model shape.
func TestToSnapshotModelMapsCostLimitsAndCapabilities(t *testing.T) {
	model := apiModel{
		ID:               "claude-sonnet-4-6",
		CanonicalModelID: " anthropic/claude-sonnet-4-6 ",
		Limit:            apiLimit{Context: 1_000_000, Input: 922_000, Output: 128_000},
		Cost:             &apiCost{Input: 3, Output: 15},
		ReasoningOptions: []apiReasonOpt{{Type: "effort", Values: []string{"high", "low"}}},
	}
	got := toSnapshotModel("anthropic", "claude-sonnet-4-6", model)
	if got.Provider != "anthropic" || got.Model != "claude-sonnet-4-6" {
		t.Errorf("provider/model = %q/%q, want anthropic/claude-sonnet-4-6", got.Provider, got.Model)
	}
	if got.ContextWindow != 1_000_000 || got.InputTokens != 922_000 || got.OutputTokens != 128_000 {
		t.Errorf("limits = %d/%d/%d, want 1000000/922000/128000",
			got.ContextWindow, got.InputTokens, got.OutputTokens)
	}
	if got.PriceInputPerMTok != 3 || got.PriceOutputPerMTok != 15 {
		t.Errorf("price = %v/%v, want 3/15", got.PriceInputPerMTok, got.PriceOutputPerMTok)
	}
	if got.CanonicalModelID != "anthropic/claude-sonnet-4-6" {
		t.Errorf("canonical id = %q, want it trimmed", got.CanonicalModelID)
	}
	if got.ReasoningKind != "effort" || !slices.Equal(got.EffortLevels, []string{"low", "high"}) {
		t.Errorf("reasoning = %q %v, want effort [low high]", got.ReasoningKind, got.EffortLevels)
	}

	t.Run("missing cost maps to zero prices", func(t *testing.T) {
		entry := toSnapshotModel("x", "y", apiModel{})
		if entry.PriceInputPerMTok != 0 || entry.PriceOutputPerMTok != 0 {
			t.Errorf("price = %v/%v, want 0/0", entry.PriceInputPerMTok, entry.PriceOutputPerMTok)
		}
		if entry.ReasoningKind != "none" || entry.EffortLevels != nil {
			t.Errorf("reasoning = %q %v, want none nil", entry.ReasoningKind, entry.EffortLevels)
		}
	})
}
