package provider

import "testing"

func TestKnownVision(t *testing.T) {
	tests := []struct {
		model  string
		vision bool
		known  bool
	}{
		{"claude-sonnet-4-5", true, true},
		{"anthropic/claude-opus-4-1", true, true},
		{"claude-instant-1.2", false, true},
		{"gemini-2.5-flash", true, true},
		{"gpt-4o-mini", true, true},
		{"openai/gpt-4.1", true, true},
		{"gpt-3.5-turbo", false, true},
		{"gpt-4-0613", false, true},
		{"deepseek-chat", false, true},
		{"deepseek/deepseek-reasoner", false, true},
		{"qwen2.5-vl-7b", true, true},
		{"llama-3.1-8b", false, true},
		{"meta-llama/llama-3.2-11b-vision-instruct", true, true},
		{"llama-3.2-3b", false, true},
		{"o3-mini", false, false},
		{"o3-deep-research", true, true},
		{"gemini-1.0-pro", false, true},
		{"claude-2.1", true, true},
		{"MiniMax-M3", false, false},
		{"some-unknown-model", false, false},
	}
	for _, tc := range tests {
		vision, known := KnownVision(tc.model)
		if vision != tc.vision || known != tc.known {
			t.Errorf("KnownVision(%q) = (%v, %v), want (%v, %v)", tc.model, vision, known, tc.vision, tc.known)
		}
	}
}
