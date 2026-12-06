package tui

import (
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestRestoredConversationShowsUserAssistantAndTools(t *testing.T) {
	conv := newConversation(newTheme())
	conv.restore([]provider.Message{
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "the earlier task"}}},
		{Role: provider.RoleAssistant, Content: []provider.Content{
			{Type: provider.BlockText, Text: "the earlier answer"},
			{Type: provider.BlockToolUse, ID: "call-1", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
		}},
		{Role: provider.RoleTool, Content: []provider.Content{{
			Type: provider.BlockToolResult, ToolUseID: "call-1", Text: "the file", IsError: false,
		}}},
	})

	rendered := strings.Join(conv.render(80, ""), "\n")
	for _, want := range []string{"the earlier task", "the earlier answer", "read_file", "a.txt"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("the restored conversation does not contain %q:\n%s", want, rendered)
		}
	}
}
