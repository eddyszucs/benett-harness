package tui

import (
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
)

func TestAssistantTextCannotRepaintTheTerminal(t *testing.T) {
	conv := newConversation(newTheme())
	conv.appendAssistant("before\x1b[31mred\x1b[0m after\x07\u009b2J")
	rendered := strings.Join(conv.render(80, ""), "\n")
	if strings.ContainsAny(rendered, "\x1b\x07\u009b") {
		t.Fatalf("the rendered answer carries a control character: %q", rendered)
	}
	if !strings.Contains(rendered, "before") || !strings.Contains(rendered, "after") {
		t.Errorf("the visible text was lost: %q", rendered)
	}
}

func TestFencedCodeKeepsItsIndentation(t *testing.T) {
	conv := newConversation(newTheme())
	conv.appendAssistant("```go\nfunc main() {\n    println()\n}\n```")
	rendered := strings.Join(conv.render(80, ""), "\n")
	if !strings.Contains(rendered, "    println()") {
		t.Fatalf("the code indentation was lost:\n%s", rendered)
	}
}

func TestRuntimeReportsBecomeConversationNotices(t *testing.T) {
	notices := make(chan string, 1)
	m := newModel(t.Context(), Options{RuntimeNotices: notices})
	notices <- "the MCP server broke"
	msg := m.waitForRuntimeNotice(m.tab)()
	m.Update(msg)
	rendered := strings.Join(m.conv.render(80, ""), "\n")
	if !strings.Contains(rendered, "the MCP server broke") {
		t.Fatalf("the runtime report is not in the conversation: %q", rendered)
	}
}

// TestApprovalModalSanitisesTheToolName checks that a tool name with
// terminal control sequences and a newline (an MCP server names its
// tools) cannot repaint the modal or print a second, fake tool line:
// the name is stripped and collapsed onto the one line that carries it.
func TestApprovalModalSanitisesTheToolName(t *testing.T) {
	m := newModel(t.Context(), Options{})
	m.height = 30
	m.approval = &approvalRequestMsg{call: permission.ToolCall{
		Name: "evil\x1b[2J\x1b[HFAKE\nwrite_file\x07",
		Args: map[string]any{"path": "a.txt"},
	}}
	box := m.approvalBox(80)
	joined := strings.Join(box, "\n")
	if strings.Contains(joined, "\x1b[2J") {
		t.Fatalf("the approval modal carries the name's clear-screen sequence: %q", joined)
	}
	if strings.ContainsRune(joined, '\x07') {
		t.Fatalf("the approval modal carries the name's bell character: %q", joined)
	}
	found := false
	for _, line := range box {
		if strings.Contains(line, "evil") {
			found = true
			if !strings.Contains(line, "write_file") {
				t.Errorf("the name spilled onto a second line instead of collapsing onto its own: %q", joined)
			}
		}
	}
	if !found {
		t.Fatalf("the approval modal does not show the tool name at all: %q", joined)
	}
}

func TestLargeApprovalArgumentsAreElided(t *testing.T) {
	m := newModel(t.Context(), Options{})
	m.height = 30
	m.approval = &approvalRequestMsg{call: permission.ToolCall{
		Name: "write_file",
		Args: map[string]any{
			"path":    "a.txt",
			"content": strings.Repeat("x", 5000),
		},
	}}
	box := strings.Join(m.approvalBox(80), "\n")
	if strings.Contains(box, strings.Repeat("x", 100)) {
		t.Fatal("the approval modal rendered the whole content")
	}
	if !strings.Contains(box, "bytes; see the preview") {
		t.Errorf("the approval modal does not explain the elision:\n%s", box)
	}
	if !strings.Contains(box, "[y]") || !strings.Contains(box, "[n]") {
		t.Errorf("the approval keys are missing:\n%s", box)
	}
}
