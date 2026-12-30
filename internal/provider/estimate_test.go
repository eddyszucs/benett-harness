package provider

import (
	"encoding/json"
	"strings"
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

func TestEstimateRequestBreakdown(t *testing.T) {
	t.Run("components sum to the total", func(t *testing.T) {
		req := Request{
			System: "s" + strings.Repeat("s", 100),
			Messages: []Message{
				{Role: RoleUser, Content: []Content{{Type: BlockText, Text: strings.Repeat("u", 400)}}},
				{Role: RoleTool, Content: []Content{{Type: BlockToolResult, ToolUseID: "c1", Text: strings.Repeat("r", 8000)}}},
			},
			Tools: []ToolDefinition{{Name: "read_file", Description: strings.Repeat("d", 400)}},
		}
		bd := BreakdownRequest(req)
		if bd.SystemTokens <= 0 || bd.ToolTokens <= 0 || bd.MessageTokens <= 0 {
			t.Errorf("breakdown = %+v, want every component positive", bd)
		}
		if bd.Total != bd.SystemTokens+bd.ToolTokens+bd.MessageTokens {
			t.Errorf("total %d is not the component sum %d", bd.Total, bd.SystemTokens+bd.ToolTokens+bd.MessageTokens)
		}
		if got := EstimateRequestTokens(req); got != bd.Total {
			t.Errorf("EstimateRequestTokens = %d, want the breakdown total %d", got, bd.Total)
		}
		if len(bd.LargestToolResults) != 1 || bd.LargestToolResults[0].ToolUseID != "c1" {
			t.Errorf("largest results = %+v, want the one result", bd.LargestToolResults)
		}
	})

	t.Run("largest tool results are capped at five, largest first", func(t *testing.T) {
		var messages []Message
		for i := 0; i < 7; i++ {
			messages = append(messages, Message{
				Role:    RoleTool,
				Content: []Content{{Type: BlockToolResult, ToolUseID: string(rune('a' + i)), Text: strings.Repeat("r", 400*(i+1))}},
			})
		}
		bd := BreakdownRequest(Request{Messages: messages})
		if len(bd.LargestToolResults) != 5 {
			t.Fatalf("largest results = %d, want 5", len(bd.LargestToolResults))
		}
		for i := 1; i < len(bd.LargestToolResults); i++ {
			if bd.LargestToolResults[i].Tokens > bd.LargestToolResults[i-1].Tokens {
				t.Errorf("largest results are not descending: %+v", bd.LargestToolResults)
			}
		}
	})

	t.Run("empty request estimates zero", func(t *testing.T) {
		if got := EstimateRequestTokens(Request{}); got != 0 {
			t.Errorf("EstimateRequestTokens(empty) = %d, want 0", got)
		}
	})
}
