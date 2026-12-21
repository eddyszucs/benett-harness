package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestBuildRequestThinking(t *testing.T) {
	cases := []struct {
		name         string
		req          provider.Request
		wantThinking bool
		wantBudget   int
	}{
		{
			name:         "claude with high effort",
			req:          provider.Request{Model: "claude-sonnet-4-5", Effort: "high"},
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
			req:          provider.Request{Model: "claude-sonnet-4-5"},
			wantThinking: false,
		},
		{
			name:         "minimax with effort sends nothing",
			req:          provider.Request{Model: "MiniMax-M3.1-Flash", Effort: "high"},
			wantThinking: false,
		},
	}

	client := New("test-key", "https://api.anthropic.com")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
				return
			}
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
		})
	}
}

func TestBuildRequestRaisesMaxTokensForAThinkingBudget(t *testing.T) {
	client := New("test-key", "https://api.anthropic.com")
	payload, err := client.buildRequest(provider.Request{
		Model:     "claude-sonnet-4-5",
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
