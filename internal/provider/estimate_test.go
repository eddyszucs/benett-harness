package provider

import (
	"encoding/json"
	"testing"
)

func TestEstimateTokens(t *testing.T) {
	t.Run("empty definitions estimate zero", func(t *testing.T) {
		if got := EstimateTokens(nil); got != 0 {
			t.Errorf("EstimateTokens(nil) = %d, want 0", got)
		}
		if got := EstimateTokens([]ToolDefinition{}); got != 0 {
			t.Errorf("EstimateTokens(empty) = %d, want 0", got)
		}
	})

	t.Run("a tiny fixture has a hand-computed estimate", func(t *testing.T) {
		// [{"Name":"x","Description":"","InputSchema":null}] is 48 bytes;
		// 48 / 4 = 12.
		defs := []ToolDefinition{{Name: "x"}}
		if got := EstimateTokens(defs); got != 12 {
			t.Errorf("EstimateTokens = %d, want 12", got)
		}
	})

	t.Run("the estimate is the marshaled byte length over four", func(t *testing.T) {
		defs := []ToolDefinition{
			{
				Name:        "read_file",
				Description: "Read a text file.",
				InputSchema: map[string]any{
					"type":       "object",
					"properties": map[string]any{"path": map[string]any{"type": "string"}},
					"required":   []string{"path"},
				},
			},
		}
		data, err := json.Marshal(defs)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		want := len(data) / 4
		if got := EstimateTokens(defs); got != want {
			t.Errorf("EstimateTokens = %d, want %d (len %d / 4)", got, want, len(data))
		}
	})

	t.Run("a longer schema estimates more than a shorter one", func(t *testing.T) {
		small := []ToolDefinition{{Name: "x", Description: "short"}}
		large := []ToolDefinition{{
			Name:        "x",
			Description: "a much longer description of the tool and everything it does",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"alpha": map[string]any{"type": "string", "description": "first argument"},
					"beta":  map[string]any{"type": "integer", "description": "second argument"},
				},
			},
		}}
		if EstimateTokens(large) <= EstimateTokens(small) {
			t.Errorf("longer schema estimate = %d, want more than short estimate %d",
				EstimateTokens(large), EstimateTokens(small))
		}
	})

	t.Run("two definitions cost more than one", func(t *testing.T) {
		one := []ToolDefinition{{Name: "alpha", Description: "a tool"}}
		two := append(append([]ToolDefinition(nil), one...),
			ToolDefinition{Name: "beta", Description: "another tool"})
		if EstimateTokens(two) <= EstimateTokens(one) {
			t.Errorf("two definitions = %d, want more than one definition %d",
				EstimateTokens(two), EstimateTokens(one))
		}
	})

	t.Run("an unmarshalable schema estimates zero", func(t *testing.T) {
		defs := []ToolDefinition{{
			Name:        "broken",
			InputSchema: map[string]any{"bad": func() {}},
		}}
		if got := EstimateTokens(defs); got != 0 {
			t.Errorf("EstimateTokens = %d, want 0 on a marshal error", got)
		}
	})
}
