package provider

import "testing"

// TestDefaultMaxTokensFor pins the default response cap chosen for a catalog
// record: a published output limit is kept when it is small and capped at
// 32768 when it is large, never raised above the published limit, and an
// unknown limit yields 0 so the wire format chooses its own fallback.
func TestDefaultMaxTokensFor(t *testing.T) {
	tests := []struct {
		name         string
		outputTokens int
		want         int
	}{
		{name: "small published limit is kept", outputTokens: 512, want: 512},
		{name: "mid published limit is kept", outputTokens: 4096, want: 4096},
		{name: "large published limit is capped", outputTokens: 524288, want: 32768},
		{name: "unknown limit yields zero", outputTokens: 0, want: 0},
		{name: "negative limit yields zero", outputTokens: -1, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DefaultMaxTokensFor(CatalogModel{OutputTokens: tt.outputTokens})
			if got != tt.want {
				t.Errorf("DefaultMaxTokensFor(output=%d) = %d, want %d",
					tt.outputTokens, got, tt.want)
			}
		})
	}
}
