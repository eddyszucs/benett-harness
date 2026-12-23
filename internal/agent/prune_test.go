package agent

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// pruneItem is one tool result of a pruning test conversation.
type pruneItem struct {
	id   string
	name string // empty means no tool_use block names this id
	text string
}

// buildPruneTurn builds an assistant message of the tool_use blocks with a
// name, followed by one tool message per result. A result is its own message
// so its position is easy to reason about.
func buildPruneTurn(items []pruneItem) []provider.Message {
	var uses []provider.Content
	for _, item := range items {
		if item.name == "" {
			continue
		}
		uses = append(uses, provider.Content{
			Type:  provider.BlockToolUse,
			ID:    item.id,
			Name:  item.name,
			Input: map[string]any{},
		})
	}

	var messages []provider.Message
	if len(uses) > 0 {
		messages = append(messages, provider.Message{Role: provider.RoleAssistant, Content: uses})
	}
	for _, item := range items {
		messages = append(messages, provider.Message{
			Role: provider.RoleTool,
			Content: []provider.Content{{
				Type:      provider.BlockToolResult,
				ToolUseID: item.id,
				Text:      item.text,
			}},
		})
	}
	return messages
}

// buildPruneTurns builds a conversation of turns in order.
func buildPruneTurns(turns ...[]pruneItem) []provider.Message {
	var messages []provider.Message
	for _, turn := range turns {
		messages = append(messages, buildPruneTurn(turn)...)
	}
	return messages
}

// pruneResultBlocks collects the tool result blocks of messages in order.
func pruneResultBlocks(messages []provider.Message) []provider.Content {
	var blocks []provider.Content
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == provider.BlockToolResult {
				blocks = append(blocks, block)
			}
		}
	}
	return blocks
}

// prunePlaceholder is the text pruneToolResults puts in place of an old
// large result.
func prunePlaceholder(name string, size int) string {
	if name == "" {
		name = "a tool"
	}
	return fmt.Sprintf("[tool result from %s pruned (%d bytes); call it again if needed]", name, size)
}

func TestPruneToolResults(t *testing.T) {
	large := strings.Repeat("x", 5000)
	old := pruneMinBytes + 1
	small := strings.Repeat("s", 100)

	items := func(count int, text string) []pruneItem {
		out := make([]pruneItem, count)
		for i := range out {
			out[i] = pruneItem{
				id:   fmt.Sprintf("use-%d", i+1),
				name: fmt.Sprintf("tool_%d", i+1),
				text: text,
			}
		}
		return out
	}

	cases := []struct {
		name       string
		turns      [][]pruneItem
		wantPruned []int
	}{
		{
			name: "prunes old large results beyond the last five across turns",
			turns: [][]pruneItem{
				{
					{id: "use-1", name: "read_file", text: large},
					{id: "use-2", name: "shell", text: large},
					{id: "use-3", name: "grep", text: large},
					{id: "use-4", name: "glob", text: large},
					{id: "use-5", name: "ls", text: large},
					{id: "use-6", name: "edit_file", text: large},
					{id: "use-7", name: "write_file", text: large},
				},
				{
					{id: "use-8", name: "read_file", text: large},
				},
			},
			wantPruned: []int{0, 1},
		},
		{
			name: "keeps the most recent five old results verbatim",
			turns: [][]pruneItem{
				items(5, large),
				{
					{id: "use-6", name: "read_file", text: large},
				},
			},
		},
		{
			name: "keeps every result of the latest turn whole",
			turns: [][]pruneItem{
				items(6, large),
			},
		},
		{
			name: "old results prune while the latest turn keeps all six whole",
			turns: [][]pruneItem{
				{
					{id: "use-1", name: "read_file", text: large},
					{id: "use-2", name: "shell", text: large},
					{id: "use-3", name: "grep", text: large},
					{id: "use-4", name: "glob", text: large},
					{id: "use-5", name: "ls", text: large},
					{id: "use-6", name: "edit_file", text: large},
					{id: "use-7", name: "write_file", text: large},
				},
				{
					{id: "use-8", name: "tool_8", text: large},
					{id: "use-9", name: "tool_9", text: large},
					{id: "use-10", name: "tool_10", text: large},
					{id: "use-11", name: "tool_11", text: large},
					{id: "use-12", name: "tool_12", text: large},
					{id: "use-13", name: "tool_13", text: large},
				},
			},
			wantPruned: []int{0, 1},
		},
		{
			name: "never prunes small results even when old",
			turns: [][]pruneItem{
				{
					{id: "use-1", name: "read_file", text: strings.Repeat("a", pruneMinBytes)},
					{id: "use-2", name: "read_files", text: small},
					{id: "use-3", name: "grep", text: strings.Repeat("b", old)},
					{id: "use-4", name: "tool_4", text: large},
					{id: "use-5", name: "tool_5", text: large},
					{id: "use-6", name: "tool_6", text: large},
					{id: "use-7", name: "tool_7", text: large},
					{id: "use-8", name: "tool_8", text: large},
				},
				{
					{id: "use-9", name: "read_file", text: large},
				},
			},
			wantPruned: []int{2},
		},
		{
			name: "missing tool use falls back to a tool",
			turns: [][]pruneItem{
				{
					{id: "use-1", text: large},
					{id: "use-2", text: large},
					{id: "use-3", text: large},
					{id: "use-4", text: large},
					{id: "use-5", text: large},
					{id: "use-6", text: large},
				},
				{
					{id: "use-7", name: "read_file", text: large},
				},
			},
			wantPruned: []int{0},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var flat []pruneItem
			for _, turn := range tc.turns {
				flat = append(flat, turn...)
			}

			before := buildPruneTurns(tc.turns...)
			origTexts := make([]string, len(flat))
			for i, item := range flat {
				origTexts[i] = item.text
			}
			origMessages := len(before)
			origContent := make([]int, len(before))
			for i, message := range before {
				origContent[i] = len(message.Content)
			}

			after := pruneToolResults(before)

			if len(after) != origMessages {
				t.Fatalf("message count = %d, want %d", len(after), origMessages)
			}
			for i, message := range after {
				if len(message.Content) != origContent[i] {
					t.Errorf("message %d has %d blocks, want %d", i, len(message.Content), origContent[i])
				}
				if message.Role != before[i].Role {
					t.Errorf("message %d role = %q, want %q", i, message.Role, before[i].Role)
				}
			}

			blocks := pruneResultBlocks(after)
			if len(blocks) != len(flat) {
				t.Fatalf("result count = %d, want %d", len(blocks), len(flat))
			}
			pruned := make(map[int]bool, len(tc.wantPruned))
			for _, idx := range tc.wantPruned {
				pruned[idx] = true
			}
			for i, item := range flat {
				got := blocks[i].Text
				if pruned[i] {
					want := prunePlaceholder(item.name, len(item.text))
					if got != want {
						t.Errorf("result %d = %q, want %q", i, got, want)
					}
					if !strings.Contains(got, "call it again if needed") {
						t.Errorf("result %d does not say the tool may be called again: %q", i, got)
					}
				} else if got != item.text {
					t.Errorf("result %d was changed: %q", i, got)
				}
			}

			// The input must not be mutated: the old texts are still there.
			inputBlocks := pruneResultBlocks(before)
			for i := range flat {
				if inputBlocks[i].Text != origTexts[i] {
					t.Fatalf("input result %d was mutated: %q", i, inputBlocks[i].Text)
				}
			}
		})
	}
}

func TestPruneToolResultsPreservesSharedMessageContent(t *testing.T) {
	const count = 6
	big := strings.Repeat("z", pruneMinBytes+1)
	others := func() []provider.Message {
		var messages []provider.Message
		for i := 3; i <= count; i++ {
			messages = append(messages, provider.Message{
				Role: provider.RoleTool,
				Content: []provider.Content{{
					Type:      provider.BlockToolResult,
					ToolUseID: fmt.Sprintf("use-%d", i),
					Text:      big,
				}},
			})
		}
		return messages
	}()

	before := []provider.Message{
		{Role: provider.RoleAssistant, Content: []provider.Content{
			{Type: provider.BlockToolUse, ID: "use-1", Name: "read_file"},
			{Type: provider.BlockText, Text: "assistant note"},
			{Type: provider.BlockToolUse, ID: "use-2", Name: "shell"},
		}},
		{Role: provider.RoleTool, Content: []provider.Content{
			{Type: provider.BlockToolResult, ToolUseID: "use-1", Text: big},
			{Type: provider.BlockToolResult, ToolUseID: "use-2", Text: "short"},
		}},
	}
	before = append(before, others...)
	// A later turn makes the six results above belong to earlier turns.
	before = append(before,
		provider.Message{Role: provider.RoleAssistant, Content: []provider.Content{
			{Type: provider.BlockToolUse, ID: "use-7", Name: "read_file"},
		}},
		provider.Message{Role: provider.RoleTool, Content: []provider.Content{{
			Type:      provider.BlockToolResult,
			ToolUseID: "use-7",
			Text:      big,
		}}},
	)

	after := pruneToolResults(before)

	if len(after) != len(before) {
		t.Fatalf("message count = %d, want %d", len(after), len(before))
	}
	if len(after[0].Content) != len(before[0].Content) {
		t.Fatalf("assistant block count = %d, want %d", len(after[0].Content), len(before[0].Content))
	}
	if after[0].Content[1].Text != "assistant note" {
		t.Errorf("assistant text = %q, want it unchanged", after[0].Content[1].Text)
	}
	if len(after[1].Content) != 2 {
		t.Fatalf("shared tool message has %d blocks, want 2", len(after[1].Content))
	}
	want := prunePlaceholder("read_file", len(big))
	if after[1].Content[0].Text != want {
		t.Errorf("first result = %q, want %q", after[1].Content[0].Text, want)
	}
	if after[1].Content[1].Text != "short" {
		t.Errorf("kept result = %q, want it unchanged", after[1].Content[1].Text)
	}
	if got := after[len(after)-1].Content[0].Text; got != big {
		t.Errorf("latest turn result = %q, want it unchanged", got)
	}
	if before[1].Content[0].Text != big {
		t.Fatal("the input tool message content was mutated")
	}
	if before[1].Content[1].Text != "short" {
		t.Fatal("the kept block of the input message was mutated")
	}
}
