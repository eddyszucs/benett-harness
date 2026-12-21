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
		{name: "qualified sonnet", provider: "", model: "anthropic/claude-sonnet-4-5", wantIn: 3, wantOut: 15, wantOK: true},
		{name: "bare sonnet", provider: "", model: "claude-sonnet-4-5", wantIn: 3, wantOut: 15, wantOK: true},
		{name: "opus", provider: "anthropic", model: "claude-opus-4-1", wantIn: 15, wantOut: 75, wantOK: true},
		{name: "haiku", provider: "anthropic", model: "claude-haiku-4-5", wantIn: 1, wantOut: 5, wantOK: true},
		{name: "minimax is unpriced", provider: "minimax", model: "MiniMax-M3", wantOK: false},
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
