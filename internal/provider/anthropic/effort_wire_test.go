package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestBuildRequestEffortWire(t *testing.T) {
	cases := []struct {
		name         string
		providerName string // empty means the client default ("anthropic")
		model        string
		effort       string

		wantThinking bool
		wantBudget   int
		wantEffort   string
		// wantCapAbove, when nonzero, asserts that max_tokens was raised
		// above a Claude thinking budget.
		wantCapAbove int
	}{
		// Snapshot-path cases: the record found in the snapshot drives the
		// wire, with the clamped level sent verbatim.
		{
			name:         "snapshot claude high keeps the thinking budget",
			model:        "claude-sonnet-4-6",
			effort:       "high",
			wantThinking: true,
			wantBudget:   32768,
			wantCapAbove: 32768,
		},
		{
			name:   "snapshot claude without effort sends nothing",
			model:  "claude-sonnet-4-6",
			effort: "",
		},
		{
			name:         "snapshot zai glm medium clamps to low verbatim with thinking enabled",
			providerName: "zai",
			model:        "glm-5.4",
			effort:       "medium",
			wantThinking: true,
			wantEffort:   "low",
		},
		{
			name:         "snapshot zai glm high clamps to high verbatim",
			providerName: "zai",
			model:        "glm-5.4",
			effort:       "high",
			wantThinking: true,
			wantEffort:   "high",
		},
		{
			name:         "snapshot zai glm-5.3 low keeps low",
			providerName: "zai",
			model:        "glm-5.3",
			effort:       "low",
			wantThinking: true,
			wantEffort:   "low",
		},
		{
			name:         "snapshot zai glm without effort sends nothing",
			providerName: "zai",
			model:        "glm-5.4",
			effort:       "",
		},
		{
			name:         "snapshot moonshot kimi high clamps to high verbatim",
			providerName: "moonshot",
			model:        "kimi-k3.1-pro",
			effort:       "high",
			wantEffort:   "high",
		},
		{
			name:         "snapshot moonshot kimi medium clamps to low verbatim",
			providerName: "moonshot",
			model:        "kimi-k3",
			effort:       "medium",
			wantEffort:   "low",
		},
		{
			name:         "snapshot minimax toggle model sends nothing",
			providerName: "minimax",
			model:        "MiniMax-M3",
			effort:       "high",
		},
		{
			name:         "snapshot minimax effort model sends output_config medium",
			providerName: "minimax",
			model:        "MiniMax-M3.1-Flash",
			effort:       "medium",
			wantEffort:   "medium",
		},
		{
			name:         "snapshot zai toggle glm high sends thinking enabled",
			providerName: "zai",
			model:        "glm-5.1",
			effort:       "high",
			wantThinking: true,
		},
		{
			name:         "snapshot zai toggle glm none sends nothing",
			providerName: "zai",
			model:        "glm-5.1",
			effort:       "none",
		},
		{
			name:         "snapshot zai toggle glm off sends nothing",
			providerName: "zai",
			model:        "glm-5.1",
			effort:       "off",
		},
		// Heuristic-path cases: unknown model ids miss the snapshot and keep
		// the legacy prefix-based translation byte for byte.
		{
			name:         "heuristic claude high uses the legacy budget map",
			model:        "claude-foo",
			effort:       "high",
			wantThinking: true,
			wantBudget:   32768,
			wantCapAbove: 32768,
		},
		{
			name:   "heuristic claude without effort sends nothing",
			model:  "claude-foo",
			effort: "",
		},
		{
			name:         "heuristic glm medium maps to high effort",
			model:        "glm-foo",
			effort:       "medium",
			wantThinking: true,
			wantEffort:   "high",
		},
		{
			name:         "heuristic glm high maps to max effort",
			model:        "glm-foo",
			effort:       "high",
			wantThinking: true,
			wantEffort:   "max",
		},
		{
			name:         "heuristic glm low maps to low effort",
			model:        "glm-foo",
			effort:       "low",
			wantThinking: true,
			wantEffort:   "low",
		},
		{
			name:   "heuristic glm without effort sends nothing",
			model:  "glm-foo",
			effort: "",
		},
		{
			name:       "heuristic kimi high maps to max effort",
			model:      "kimi-foo",
			effort:     "high",
			wantEffort: "max",
		},
		{
			name:       "heuristic kimi medium maps to high effort",
			model:      "kimi-foo",
			effort:     "medium",
			wantEffort: "high",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opts []Option
			if tc.providerName != "" {
				opts = append(opts, WithProviderName(tc.providerName))
			}
			client := New("test-key", "https://api.anthropic.com", opts...)
			payload, err := client.buildRequest(provider.Request{Model: tc.model, Effort: tc.effort}, false)
			if err != nil {
				t.Fatalf("buildRequest: %v", err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(payload, &decoded); err != nil {
				t.Fatalf("decode payload: %v", err)
			}

			thinking, hasThinking := decoded["thinking"].(map[string]any)
			if !tc.wantThinking {
				if hasThinking {
					t.Errorf("thinking = %v, want it absent", thinking)
				}
			} else {
				if !hasThinking {
					t.Fatal("thinking is absent, want it present")
				}
				if thinking["type"] != "enabled" {
					t.Errorf("thinking.type = %v, want enabled", thinking["type"])
				}
			}

			if tc.wantBudget > 0 {
				raw, ok := thinking["budget_tokens"]
				if !ok {
					t.Fatalf("thinking.budget_tokens is absent, want %d", tc.wantBudget)
				}
				if got := int(raw.(float64)); got != tc.wantBudget {
					t.Errorf("thinking.budget_tokens = %d, want %d", got, tc.wantBudget)
				}
			} else if hasThinking {
				if raw, ok := thinking["budget_tokens"]; ok {
					t.Errorf("thinking.budget_tokens = %v, want it absent", raw)
				}
			}

			if tc.wantCapAbove > 0 {
				maxTokens := int(decoded["max_tokens"].(float64))
				if maxTokens <= tc.wantCapAbove {
					t.Errorf("max_tokens = %d, want it above the budget %d", maxTokens, tc.wantCapAbove)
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
