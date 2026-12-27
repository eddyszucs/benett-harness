// Manual compaction in the interface.
//
// /compact summarizes the head of the conversation now, whether or not the
// context has reached the automatic compaction threshold. The work runs off
// the interface goroutine; a successful compaction is reported by the loop
// through the sink as compactedMsg, and the result message only carries the
// outcome the sink does not see (nothing to compact, or a failure).

package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// compactResultMsg carries the outcome of a manual compaction back to the
// tab that asked for it.
type compactResultMsg struct {
	tab      *tab
	replaced int
	kept     int
	err      error
}

// parseCompactCommand reports whether a prompt is a /compact command and
// returns the arguments that follow it.
func parseCompactCommand(text string) (string, bool) {
	name, args, ok := skills.ParseCommand(text)
	return args, ok && name == "compact"
}

// runCompact summarizes the conversation of the active tab now.
func (m *model) runCompact(args string) (tea.Model, tea.Cmd) {
	if m.running {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	t := m.tab
	if strings.TrimSpace(args) != "" {
		m.input.pushHistory(m.input.value())
		m.input.reset()
		m.conv.addNote("usage: /compact")
		m.scroll = 0
		return m, nil
	}
	if t == nil || t.compactFn == nil {
		m.conv.addNote("compaction is not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()
	// The compaction can take a while, so the conversation says at once
	// that the work started.
	m.conv.addNote("compacting…")
	m.scroll = 0

	fn := t.compactFn
	ctx := m.ctx
	return m, func() tea.Msg {
		replaced, kept, err := fn(ctx)
		return compactResultMsg{tab: t, replaced: replaced, kept: kept, err: err}
	}
}

// applyCompactResult records the outcome a manual compaction reports back.
//
// A successful compaction already reached the conversation through the sink
// as compactedMsg: only a failure and the nothing-to-compact case leave a
// note here.
func (m *model) applyCompactResult(msg compactResultMsg) {
	t := msg.tab
	switch {
	case msg.err != nil:
		t.conv.addNote(fmt.Sprintf("compaction failed: %v", msg.err))
	case msg.replaced == 0:
		t.conv.addNote("nothing to compact yet: the conversation is shorter than the kept tail")
	default:
		return
	}
	t.scroll = 0
}
