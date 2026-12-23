package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestBuildRequestThinking(t *testing.T) {
	cases := []struct {
		name         string
		providerName string // empty means the client default ("anthropic")
		req          provider.Request
		wantThinking bool
		wantBudget   int
		wantEffort   string
	}{
		{
			name:         "claude with high effort",
			req:          provider.Request{Model: "claude-sonnet-4-6", Effort: "high"},
			wantThinking: true,
			wantBudget:   32768,
		},
		{
			name:         "claude with low effort",
			req:          provider.Request{Model: "claude-haiku-4-5", Effort: "low"},
			wantThinking: true,
			wantBudget:   2048,
		},
		{
			name:         "claude with medium effort",
			req:          provider.Request{Model: "claude-opus-4-1", Effort: "medium"},
			wantThinking: true,
			wantBudget:   8192,
		},
		{
			name:         "claude with no effort",
			req:          provider.Request{Model: "claude-sonnet-4-6"},
			wantThinking: false,
		},
		{
			name:         "minimax toggle model with effort sends nothing",
			providerName: "minimax",
			req:          provider.Request{Model: "MiniMax-M3", Effort: "high"},
			wantThinking: false,
		},
		{
			name:         "minimax effort model with effort sends output_config only",
			providerName: "minimax",
			req:          provider.Request{Model: "MiniMax-M3.1-Flash", Effort: "medium"},
			wantThinking: false,
			wantEffort:   "medium",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opts []Option
			if tc.providerName != "" {
				opts = append(opts, WithProviderName(tc.providerName))
			}
			client := New("test-key", "https://api.anthropic.com", opts...)
			payload, err := client.buildRequest(tc.req, false)
			if err != nil {
				t.Fatalf("buildRequest: %v", err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(payload, &decoded); err != nil {
				t.Fatalf("decode payload: %v", err)
			}
			thinking, ok := decoded["thinking"].(map[string]any)
			if !tc.wantThinking {
				if ok {
					t.Errorf("thinking = %v, want it absent", thinking)
				}
			} else {
				if !ok {
					t.Fatal("thinking is absent, want it present")
				}
				if thinking["type"] != "enabled" {
					t.Errorf("thinking.type = %v, want enabled", thinking["type"])
				}
				if got := int(thinking["budget_tokens"].(float64)); got != tc.wantBudget {
					t.Errorf("budget_tokens = %d, want %d", got, tc.wantBudget)
				}
				maxTokens := int(decoded["max_tokens"].(float64))
				if maxTokens <= tc.wantBudget {
					t.Errorf("max_tokens = %d, want it above the budget %d", maxTokens, tc.wantBudget)
				}
			}
			config, hasConfig := decoded["output_config"].(map[string]any)
			if tc.wantEffort == "" {
				if hasConfig {
					t.Errorf("output_config = %v, want it absent", config)
				}
			} else {
				if !hasConfig {
					t.Fatalf("output_config is absent, want effort %q", tc.wantEffort)
				}
				if config["effort"] != tc.wantEffort {
					t.Errorf("output_config.effort = %v, want %q", config["effort"], tc.wantEffort)
				}
			}
		})
	}
}

// TestBuildRequestConfiguredRecordsUseCapabilityPath checks that a
// configuration override moves even an unknown (heuristic) model onto the
// capability path: a Claude budget record derives its budget from the
// clamped override level, and an unknown model promoted to effort sends the
// clamped level verbatim in output_config.
func TestBuildRequestConfiguredRecordsUseCapabilityPath(t *testing.T) {
	override := func(model string) (provider.CapabilityOverride, bool) {
		switch model {
		case "claude-foo-9", "weird-1":
			return provider.CapabilityOverride{EffortLevels: []string{"low"}}, true
		default:
			return provider.CapabilityOverride{}, false
		}
	}
	client := New("test-key", "https://api.anthropic.com", WithCapabilityOverride(override))

	t.Run("configured heuristic claude budget uses the clamped override level", func(t *testing.T) {
		payload, err := client.buildRequest(provider.Request{Model: "claude-foo-9", Effort: "high"}, false)
		if err != nil {
			t.Fatalf("buildRequest: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(payload, &decoded); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		thinking, ok := decoded["thinking"].(map[string]any)
		if !ok {
			t.Fatal("thinking is absent, want a thinking block")
		}
		if got := int(thinking["budget_tokens"].(float64)); got != 2048 {
			t.Errorf("thinking.budget_tokens = %d, want 2048 (clamped to override level low)", got)
		}
		if config, ok := decoded["output_config"]; ok {
			t.Errorf("output_config = %v, want it absent for a budget record", config)
		}
	})

	t.Run("configured unknown effort model sends output_config clamped verbatim", func(t *testing.T) {
		payload, err := client.buildRequest(provider.Request{Model: "weird-1", Effort: "high"}, false)
		if err != nil {
			t.Fatalf("buildRequest: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(payload, &decoded); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		if thinking, ok := decoded["thinking"]; ok {
			t.Errorf("thinking = %v, want it absent", thinking)
		}
		config, ok := decoded["output_config"].(map[string]any)
		if !ok {
			t.Fatal("output_config is absent, want effort low")
		}
		if config["effort"] != "low" {
			t.Errorf("output_config.effort = %v, want low", config["effort"])
		}
	})
}

// TestBuildRequestOllamaNeverSendsReasoning checks that a provider named
// ollama receives neither thinking nor output_config, even when a config
// override marks the model Configured or a qualified model id resolves a
// snapshot record. The OpenAI client guards reasoning_effort the same way.
// The snapshot contains no record for the provider "ollama" itself; the
// qualified-id subtest covers the found=true path.
func TestBuildRequestOllamaNeverSendsReasoning(t *testing.T) {
	override := func(model string) (provider.CapabilityOverride, bool) {
		if model == "local-effort" {
			return provider.CapabilityOverride{EffortLevels: []string{"low", "high"}}, true
		}
		return provider.CapabilityOverride{}, false
	}
	cases := []struct {
		name  string
		model string
		opts  []Option
	}{
		{
			name:  "configured override record is skipped",
			model: "local-effort",
			opts:  []Option{WithProviderName("ollama"), WithCapabilityOverride(override)},
		},
		{
			name:  "qualified snapshot record is skipped",
			model: "anthropic/claude-sonnet-4-6",
			opts:  []Option{WithProviderName("ollama")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := New("test-key", "http://localhost:11434", tc.opts...)
			payload, err := client.buildRequest(provider.Request{Model: tc.model, Effort: "high"}, false)
			if err != nil {
				t.Fatalf("buildRequest: %v", err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(payload, &decoded); err != nil {
				t.Fatalf("decode payload: %v", err)
			}
			if thinking, ok := decoded["thinking"]; ok {
				t.Errorf("thinking = %v, want it absent for ollama", thinking)
			}
			if config, ok := decoded["output_config"]; ok {
				t.Errorf("output_config = %v, want it absent for ollama", config)
			}
		})
	}
}

func TestBuildRequestRaisesMaxTokensForAThinkingBudget(t *testing.T) {
	client := New("test-key", "https://api.anthropic.com")
	payload, err := client.buildRequest(provider.Request{
		Model:     "claude-sonnet-4-6",
		Effort:    "high",
		MaxTokens: 1024,
	}, false)
	if err != nil {
		t.Fatalf("buildRequest: %v", err)
	}
	var decoded struct {
		MaxTokens int `json:"max_tokens"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.MaxTokens <= 32768 {
		t.Errorf("max_tokens = %d, want it above the high-effort budget", decoded.MaxTokens)
	}
}
