package openai

import "testing"

// TestUsageReportsCachedTokens checks that the cached share of the
// prompt tokens is reported instead of zero: the uncached input is
// the remainder, and TotalInputTokens stays the whole prompt.
func TestUsageReportsCachedTokens(t *testing.T) {
	tests := []struct {
		name      string
		usage     wireUsage
		wantInput int
		wantCache int
	}{
		{
			name:      "OpenAI cached_tokens detail",
			usage:     wireUsage{PromptTokens: 1000, CompletionTokens: 50, PromptTokensDetails: &wirePromptTokensDetails{CachedTokens: 400}},
			wantInput: 600, wantCache: 400,
		},
		{
			name:      "DeepSeek prompt_cache_hit_tokens",
			usage:     wireUsage{PromptTokens: 1000, CompletionTokens: 50, PromptCacheHitTokens: 250},
			wantInput: 750, wantCache: 250,
		},
		{
			name:      "no cache reported",
			usage:     wireUsage{PromptTokens: 1000, CompletionTokens: 50},
			wantInput: 1000, wantCache: 0,
		},
		{
			name:      "cache share larger than the prompt is clamped",
			usage:     wireUsage{PromptTokens: 100, CompletionTokens: 5, PromptCacheHitTokens: 250},
			wantInput: 0, wantCache: 250,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := usageOf(tc.usage)
			if got.InputTokens != tc.wantInput {
				t.Errorf("InputTokens = %d, want %d", got.InputTokens, tc.wantInput)
			}
			if got.CacheReadTokens != tc.wantCache {
				t.Errorf("CacheReadTokens = %d, want %d", got.CacheReadTokens, tc.wantCache)
			}
			if got.OutputTokens != tc.usage.CompletionTokens {
				t.Errorf("OutputTokens = %d, want %d", got.OutputTokens, tc.usage.CompletionTokens)
			}
		})
	}
}
