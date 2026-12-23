package anthropic

import (
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestBudgetThinkingCaps checks the thinking-budget derivation of a budget
// record: the extended levels (minimal, xhigh, max) are capped at 32000,
// the legacy high stays 32768, and a known output limit caps the budget at
// output_tokens-1.
func TestBudgetThinkingCaps(t *testing.T) {
	cases := []struct {
		name         string
		record       provider.CatalogModel
		level        string
		wantThinking bool
		wantBudget   int
	}{
		{
			name:         "output limit caps legacy high at output minus one",
			record:       provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 4096},
			level:        "high",
			wantThinking: true,
			wantBudget:   4095,
		},
		{
			name:         "large output keeps legacy high at 32768 without the extended cap",
			record:       provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 128000},
			level:        "high",
			wantThinking: true,
			wantBudget:   32768,
		},
		{
			name:         "large output caps xhigh at the extended cap 32000",
			record:       provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 128000},
			level:        "xhigh",
			wantThinking: true,
			wantBudget:   32000,
		},
		{
			name:         "large output caps max at the extended cap 32000",
			record:       provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 128000},
			level:        "max",
			wantThinking: true,
			wantBudget:   32000,
		},
		{
			name:         "output limit smaller than the extended cap wins",
			record:       provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 20000},
			level:        "xhigh",
			wantThinking: true,
			wantBudget:   19999,
		},
		{
			name:         "legacy low is unchanged without an output limit",
			record:       provider.CatalogModel{ReasoningKind: "budget"},
			level:        "low",
			wantThinking: true,
			wantBudget:   2048,
		},
		{
			name:         "legacy medium is unchanged without an output limit",
			record:       provider.CatalogModel{ReasoningKind: "budget"},
			level:        "medium",
			wantThinking: true,
			wantBudget:   8192,
		},
		{
			name:         "none sends no thinking block",
			record:       provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 128000},
			level:        "none",
			wantThinking: false,
		},
		{
			name:         "off sends no thinking block",
			record:       provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 128000},
			level:        "",
			wantThinking: false,
		},
		{
			name:         "unknown level sends no thinking block",
			record:       provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 128000},
			level:        "turbo",
			wantThinking: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			maxTokens := 128000
			thinking := budgetThinking(tc.record, tc.level, &maxTokens)
			if !tc.wantThinking {
				if thinking != nil {
					t.Fatalf("thinking = %+v, want nil", thinking)
				}
				return
			}
			if thinking == nil {
				t.Fatal("thinking = nil, want a thinking block")
			}
			if thinking.Type != "enabled" {
				t.Errorf("thinking.type = %q, want enabled", thinking.Type)
			}
			if thinking.BudgetTokens != tc.wantBudget {
				t.Errorf("budget_tokens = %d, want %d", thinking.BudgetTokens, tc.wantBudget)
			}
		})
	}
}

// TestApplySnapshotReasoningBudgetOutputCap checks the requested-level path
// of a budget record: the budget is derived from the clamped requested
// level, an output limit caps it at output_tokens-1, and a raised
// max_tokens is clamped to the same output limit when known.
func TestApplySnapshotReasoningBudgetOutputCap(t *testing.T) {
	client := New("test-key", "https://api.anthropic.com")
	cases := []struct {
		name          string
		record        provider.CatalogModel
		requested     string
		maxTokens     int
		wantBudget    int
		wantMaxTokens int
	}{
		{
			name:          "raised max_tokens is clamped to the output limit",
			record:        provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 4096},
			requested:     "high",
			maxTokens:     1024,
			wantBudget:    4095,
			wantMaxTokens: 4096,
		},
		{
			name:          "raised max_tokens below the output limit keeps the headroom",
			record:        provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 64000},
			requested:     "high",
			maxTokens:     1024,
			wantBudget:    32768,
			wantMaxTokens: 32768 + thinkingBudgetHeadroom,
		},
		{
			name:          "no output limit keeps the legacy raise",
			record:        provider.CatalogModel{ReasoningKind: "budget"},
			requested:     "high",
			maxTokens:     1024,
			wantBudget:    32768,
			wantMaxTokens: 32768 + thinkingBudgetHeadroom,
		},
		{
			name:          "max_tokens already above the budget is untouched",
			record:        provider.CatalogModel{ReasoningKind: "budget"},
			requested:     "high",
			maxTokens:     40000,
			wantBudget:    32768,
			wantMaxTokens: 40000,
		},
		{
			name:          "xhigh is capped at 32000",
			record:        provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 128000},
			requested:     "xhigh",
			maxTokens:     1024,
			wantBudget:    32000,
			wantMaxTokens: 32000 + thinkingBudgetHeadroom,
		},
		{
			name:          "high on a large output record stays 32768",
			record:        provider.CatalogModel{ReasoningKind: "budget", OutputTokens: 128000},
			requested:     "high",
			maxTokens:     1024,
			wantBudget:    32768,
			wantMaxTokens: 32768 + thinkingBudgetHeadroom,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			maxTokens := tc.maxTokens
			thinking, outputConfig := client.applySnapshotReasoning(tc.record, tc.requested, &maxTokens)
			if thinking == nil {
				t.Fatal("thinking = nil, want a thinking block")
			}
			if thinking.BudgetTokens != tc.wantBudget {
				t.Errorf("budget_tokens = %d, want %d", thinking.BudgetTokens, tc.wantBudget)
			}
			if outputConfig != nil {
				t.Errorf("output_config = %+v, want nil for a budget record", outputConfig)
			}
			if maxTokens != tc.wantMaxTokens {
				t.Errorf("max_tokens = %d, want %d", maxTokens, tc.wantMaxTokens)
			}
		})
	}
}

// TestApplySnapshotReasoningGuardsNone checks the defensive "none" rule of
// the snapshot path: the Anthropic wire never sends the effort level
// "none", a budget record clamped to "none" sends no thinking block, and a
// Z.ai toggle record only turns thinking on for a concrete requested level.
func TestApplySnapshotReasoningGuardsNone(t *testing.T) {
	cases := []struct {
		name         string
		providerName string
		record       provider.CatalogModel
		requested    string
		wantThinking bool
	}{
		{
			name:         "effort record requested none sends nothing",
			providerName: "anthropic",
			record: provider.CatalogModel{
				ReasoningKind: "effort",
				EffortLevels:  []string{"none", "low", "high", "max"},
			},
			requested: "none",
		},
		{
			name:         "effort record clamped minimal down to none sends nothing",
			providerName: "anthropic",
			record: provider.CatalogModel{
				ReasoningKind: "effort",
				EffortLevels:  []string{"none", "low", "high", "max"},
			},
			requested: "minimal",
		},
		{
			name:         "budget record requested none sends no thinking block",
			providerName: "anthropic",
			record: provider.CatalogModel{
				ReasoningKind: "budget",
				EffortLevels:  []string{"none", "low"},
				OutputTokens:  128000,
			},
			requested: "none",
		},
		{
			name:         "budget record clamped minimal down to none sends no thinking block",
			providerName: "anthropic",
			record: provider.CatalogModel{
				ReasoningKind: "budget",
				EffortLevels:  []string{"none", "low"},
				OutputTokens:  128000,
			},
			requested: "minimal",
		},
		{
			name:         "zai toggle requested none sends nothing",
			providerName: "zai",
			record:       provider.CatalogModel{ReasoningKind: "toggle"},
			requested:    "none",
		},
		{
			name:         "zai toggle requested high sends thinking enabled",
			providerName: "zai",
			record:       provider.CatalogModel{ReasoningKind: "toggle"},
			requested:    "high",
			wantThinking: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := New("test-key", "https://api.anthropic.com", WithProviderName(tc.providerName))
			maxTokens := 8192
			thinking, outputConfig := client.applySnapshotReasoning(tc.record, tc.requested, &maxTokens)
			if tc.wantThinking {
				if thinking == nil {
					t.Fatal("thinking = nil, want a thinking block")
				}
				if thinking.Type != "enabled" {
					t.Errorf("thinking.type = %q, want enabled", thinking.Type)
				}
				if thinking.BudgetTokens != 0 {
					t.Errorf("thinking.budget_tokens = %d, want none", thinking.BudgetTokens)
				}
			} else if thinking != nil {
				t.Errorf("thinking = %+v, want nil", thinking)
			}
			if outputConfig != nil {
				t.Errorf("output_config = %+v, want nil", outputConfig)
			}
			if maxTokens != 8192 {
				t.Errorf("max_tokens = %d, want it unchanged at 8192", maxTokens)
			}
		})
	}
}
