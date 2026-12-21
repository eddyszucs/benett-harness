package openai

import (
	"encoding/json"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestBuildRequestReasoningEffort(t *testing.T) {
	cases := []struct {
		name   string
		model  string
		effort string
		want   string
	}{
		{name: "gpt-5 with high effort", model: "gpt-5", effort: "high", want: "high"},
		{name: "qualified gpt-5 with medium effort", model: "openai/gpt-5-mini", effort: "medium", want: "medium"},
		{name: "o1 with low effort", model: "o1", effort: "low", want: "low"},
		{name: "gpt-4o with effort sends nothing", model: "gpt-4o", effort: "high", want: ""},
		{name: "gpt-5 with no effort sends nothing", model: "gpt-5", effort: "", want: ""},
		{name: "minimax with effort sends nothing", model: "MiniMax-M3", effort: "high", want: ""},
	}

	client := New("test-key", "https://api.openai.com/v1")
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
			raw, ok := decoded["reasoning_effort"]
			if tc.want == "" {
				if ok {
					t.Errorf("reasoning_effort = %v, want it absent", raw)
				}
				return
			}
			if !ok {
				t.Fatalf("reasoning_effort is absent, want %q", tc.want)
			}
			if raw != tc.want {
				t.Errorf("reasoning_effort = %v, want %q", raw, tc.want)
			}
		})
	}
}
