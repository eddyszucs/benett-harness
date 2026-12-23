package provider

import "testing"

func TestCatalogPrice(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		model    string
		wantIn   float64
		wantOut  float64
		wantOK   bool
	}{
		// A qualified model names the anthropic provider, whose native
		// claude-sonnet-4-5 is absent; the openrouter mirror must not price it.
		{name: "qualified deprecated sonnet is absent", provider: "", model: "anthropic/claude-sonnet-4-5", wantOK: false},
		// Bare sonnet still resolves against the whole catalog (its
		// OpenRouter mirror carries the canonical anthropic/claude-sonnet-4-5).
		{name: "bare sonnet", provider: "", model: "claude-sonnet-4-5", wantIn: 3, wantOut: 15, wantOK: true},
		// Snapshot: anthropic/claude-opus-4-8 price 5/25 (native opus-4-1 was removed).
		{name: "opus", provider: "anthropic", model: "claude-opus-4-8", wantIn: 5, wantOut: 25, wantOK: true},
		{name: "deprecated native opus is absent", provider: "anthropic", model: "claude-opus-4-1", wantOK: false},
		{name: "deprecated native sonnet is absent", provider: "anthropic", model: "claude-sonnet-4-5", wantOK: false},
		// Snapshot: anthropic/claude-haiku-4-5 price 1/5.
		{name: "haiku", provider: "anthropic", model: "claude-haiku-4-5", wantIn: 1, wantOut: 5, wantOK: true},
		// Snapshot: minimax/MiniMax-M3 price 0.3/1.2.
		{name: "minimax is priced", provider: "minimax", model: "MiniMax-M3", wantIn: 0.3, wantOut: 1.2, wantOK: true},
		// Snapshot: gemini/gemma-4-26b-a4b-it carries no price (omitted => 0 means unknown).
		{name: "gemini model without a price is unpriced", provider: "gemini", model: "gemma-4-26b-a4b-it", wantOK: false},
		{name: "wrong provider", provider: "minimax", model: "claude-sonnet-4-5", wantOK: false},
		{name: "unknown model", provider: "", model: "nope/model", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in, out, ok := CatalogPrice(tt.provider, tt.model)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if in != tt.wantIn || out != tt.wantOut {
				t.Errorf("price = %v/%v, want %v/%v", in, out, tt.wantIn, tt.wantOut)
			}
		})
	}
}
