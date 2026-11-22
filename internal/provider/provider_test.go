package provider

import "testing"

// The size of the context is the whole input of a call: the tokens that
// were read from the cache are part of it.
func TestUsageTotalInputTokens(t *testing.T) {
	tests := []struct {
		name  string
		usage Usage
		want  int
	}{
		{
			name:  "no cache at all",
			usage: Usage{InputTokens: 120, OutputTokens: 30},
			want:  120,
		},
		{
			name:  "the prefix came from the cache",
			usage: Usage{InputTokens: 55, CacheReadTokens: 6144, OutputTokens: 16},
			want:  6199,
		},
		{
			name:  "the prefix was written to the cache",
			usage: Usage{InputTokens: 55, CacheCreationTokens: 400, OutputTokens: 16},
			want:  455,
		},
		{
			name:  "nothing at all",
			usage: Usage{},
			want:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.usage.TotalInputTokens(); got != tt.want {
				t.Errorf("TotalInputTokens() = %d, want %d", got, tt.want)
			}
		})
	}
}
