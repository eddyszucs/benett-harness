// The /approve-last escape hatch.
//
// Auto-review ("approve for me") can refuse a call the human would have
// allowed. /approve-last hands that decision back: the last auto-review
// denial is overridden for this session, so asking benett to retry the call
// runs it without a second question. The human always has the last word.

package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// parseApproveLastCommand reports whether a prompt is the exact
// /approve-last command.
func parseApproveLastCommand(text string) bool {
	name, args, ok := skills.ParseCommand(text)
	return ok && name == "approve-last" && strings.TrimSpace(args) == ""
}

// runApproveLast overrides the last auto-review denial of the active tab.
func (m *model) runApproveLast() (tea.Model, tea.Cmd) {
	if m.running {
		m.conv.addNote("approve-last was not run: a request is running")
		m.scroll = 0
		return m, nil
	}
	t := m.tab
	if t == nil || t.approveLastFn == nil {
		m.conv.addNote("approve-last is not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	tool, err := t.approveLastFn(m.ctx)
	if err != nil {
		m.conv.addNote(fmt.Sprintf("approve-last failed: %v", err))
		m.scroll = 0
		return m, nil
	}
	m.conv.addNote(fmt.Sprintf(
		"approved %s for this session (auto-review denial overridden) — ask benett to retry it", tool))
	m.scroll = 0
	return m, nil
}
