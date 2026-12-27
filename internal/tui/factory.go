// Factory commands in the interface.
//
// /factory answers facts about the factories of the session, and some
// subcommands turn into a prompt for the model. The engine answers both:
// the interface shows the text of a reply, or starts a run whose user
// entry stays the command the user typed and whose prompt carries the
// factory origin.

package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// parseFactoryCommand reports whether a prompt is a /factory command.
func parseFactoryCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && strings.EqualFold(name, "factory")
}

// runFactory answers a /factory command on the active tab.
func (m *model) runFactory(text string) (tea.Model, tea.Cmd) {
	// The engine command can mutate and persist the ledger, so it may not
	// run while a turn is in flight on the tab's loop.
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}

	t := m.tab
	if t == nil || t.factoryFn == nil {
		m.conv.addNote("factory commands are not available in this session")
		m.scroll = 0
		return m, nil
	}

	output, runPrompt, err := t.factoryFn(text)
	if err != nil {
		// The typed command stays in the prompt on a refusal or failure.
		m.conv.addNote(fmt.Sprintf("factory command failed: %v", err))
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	if runPrompt != "" {
		return m.startRun(text, runPrompt, "factory")
	}
	if output != "" {
		m.conv.addNote(output)
	}
	m.scroll = 0
	return m, nil
}
