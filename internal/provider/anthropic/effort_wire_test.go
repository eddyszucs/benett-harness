package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestBuildRequestEffortWire(t *testing.T) {
	cases := []struct {
		name   string
		model  string
		effort string

		wantThinking bool
		wantBudget   int
		wantEffort   string
		// wantCapAbove, when nonzero, asserts that max_tokens was raised
		// above a Claude thinking budget.
		wantCapAbove int
	}{
		{
			name:         "claude high keeps the thinking budget",
			model:        "claude-sonnet-4-5",
			effort:       "high",
			wantThinking: true,
			wantBudget:   32768,
			wantCapAbove: 32768,
		},
		{
			name:   "claude without effort sends nothing",
			model:  "claude-sonnet-4-5",
			effort: "",
		},
		{
			name:         "glm medium maps to high effort",
			model:        "glm-5.4",
			effort:       "medium",
			wantThinking: true,
			wantEffort:   "high",
		},
		{
			name:         "glm high maps to max effort",
			model:        "glm-5.4",
			effort:       "high",
			wantThinking: true,
			wantEffort:   "max",
		},
		{
			name:         "glm low maps to low effort",
			model:        "glm-5.3",
			effort:       "low",
			wantThinking: true,
			wantEffort:   "low",
		},
		{
			name:   "glm without effort sends nothing",
			model:  "glm-5.4",
			effort: "",
		},
		{
			name:       "kimi high maps to max effort",
			model:      "kimi-k3.1-pro",
			effort:     "high",
			wantEffort: "max",
		},
		{
			name:       "kimi medium maps to high effort",
			model:      "kimi-k3",
			effort:     "medium",
			wantEffort: "high",
		},
		{
			name:   "minimax sends nothing",
			model:  "MiniMax-M3",
			effort: "high",
		},
	}

	client := New("test-key", "https://api.anthropic.com")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
