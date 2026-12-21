// The modal of the hooks.
//
// /hooks lists every hook the session loaded — its event, its source, its
// matcher, its handler and whether it runs — and lets the user approve a
// project hook that the hash pinning skipped. A project hook whose content
// changed after approval is skipped again until the user reviews the new
// entry and approves it.
//
// A hook of the user or of a plugin is shown too: the user has to see what
// runs around the session, and what does not.

package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// HookInfo is one loaded hook as the /hooks modal shows it.
type HookInfo struct {
	// Index is the position of the hook in the loaded hook list. It is
	// what ApproveHook takes.
	Index int

	// Event is the lifecycle event the hook runs at.
	Event string

	// Source is who wrote the hook: "user", "project" or "plugin"
	// followed by the plugin name.
	Source string

	// Matcher is the matcher of the hook, "*" when every call matches.
	Matcher string

	// Handler is the command line or the MCP tool the hook calls.
	Handler string

	// Status is active, skipped-unapproved or changed.
	Status string

	// Approvable reports that the hook is a project hook waiting for its
	// approval.
	Approvable bool
}

// hooksState is what the modal of the hooks shows.
type hooksState struct {
	// entries are the hooks as they were read when the modal opened or
	// after the last approval.
	entries []HookInfo

	// selected is the index in entries of the highlighted row.
	selected int

	// offset is the first row that is shown.
	offset int

	// status is the last remark of an approval.
	status    string
	statusErr bool
}

// setStatus records the last remark of the modal.
func (s *hooksState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// parseHooksCommand reports whether a prompt is the /hooks command.
func parseHooksCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "hooks"
}

// openHooks opens the hooks modal for the active tab.
func (m *model) openHooks() (tea.Model, tea.Cmd) {
	t := m.tab
	if t == nil || t.hooksInfoFn == nil {
		m.conv.addNote("the hooks panel was not opened: hooks are not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.hooks = &hooksState{entries: t.hooksInfoFn()}
	m.input.blur()
	return m, nil
}

// hooksBodyHeight is how many hook rows the modal shows.
func (m *model) hooksBodyHeight() int {
	height := m.availableHeight() - 10
	if height < 1 {
		height = 1
	}
	return height
}

// hooksBox renders the modal of the hooks.
func (m *model) hooksBox(width int) []string {
	state := m.hooks
	if state == nil {
		return nil
	}

	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render(truncateEnd("Hooks", contentWidth))}
	content = append(content, m.theme.dim.Render(truncateEnd(
		fmt.Sprintf("%d hooks loaded; a project hook runs only after its hash is approved", len(state.entries)), contentWidth)))
	content = append(content, "")

	if len(state.entries) == 0 {
		content = append(content, m.theme.dim.Render(truncateEnd("(no hooks loaded)", contentWidth)))
	} else {
		if state.selected >= len(state.entries) {
			state.selected = len(state.entries) - 1
		}
		if state.selected < 0 {
			state.selected = 0
		}
		bodyHeight := m.hooksBodyHeight()
		if bodyHeight > len(state.entries) {
			bodyHeight = len(state.entries)
		}
		if state.selected < state.offset {
			state.offset = state.selected
		}
		if state.selected >= state.offset+bodyHeight {
			state.offset = state.selected - bodyHeight + 1
		}
		if state.offset < 0 {
			state.offset = 0
		}
		end := state.offset + bodyHeight
		if end > len(state.entries) {
			end = len(state.entries)
		}

		for i := state.offset; i < end; i++ {
			entry := state.entries[i]
			marker := "  "
			if i == state.selected {
				marker = "› "
			}
			line := fmt.Sprintf("%s%s  %s  %s  %s  [%s]",
				marker, entry.Event, entry.Source, entry.Matcher, entry.Handler, entry.Status)
			line = truncateEnd(stripControlSequences(line), contentWidth)
			style := m.theme.dim
			if i == state.selected {
				style = m.theme.assistant
			}
			content = append(content, style.Render(line))
		}
		if len(state.entries) > bodyHeight {
			content = append(content, m.theme.dim.Render(truncateEnd(
				fmt.Sprintf("rows %d–%d of %d", state.offset+1, end, len(state.entries)), contentWidth)))
		}
	}

	content = append(content, "")
	if state.status != "" {
		style := m.theme.dim
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	} else {
		content = append(content, "")
	}

	content = append(content, "")
	content = append(content, m.theme.accent.Render("[a]")+" "+m.theme.dim.Render("approve selected project hook")+"   "+
		m.theme.accent.Render("[up/down]")+" "+m.theme.dim.Render("select")+"   "+
		m.theme.accent.Render("[esc]")+" "+m.theme.dim.Render("close"))

	return boxLines(m.theme.box, content, width)
}

// handleHooksKey handles the keys of the hooks modal.
func (m *model) handleHooksKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.hooks
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		m.hooks = nil
		return m, m.input.focus()

	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	case "up":
		if state.selected > 0 {
			state.selected--
		}

	case "down":
		if state.selected < len(state.entries)-1 {
			state.selected++
		}

	case "pgup":
		state.selected -= m.hooksBodyHeight()
		if state.selected < 0 {
			state.selected = 0
		}

	case "pgdown":
		state.selected += m.hooksBodyHeight()
		if state.selected > len(state.entries)-1 {
			state.selected = len(state.entries) - 1
		}

	case "a":
		m.approveSelectedHook()
	}
	return m, nil
}

// approveSelectedHook approves the project hook of the selected row.
//
// The approval is written to the trust store at once and the list is read
// again, so the row turns active in front of the user and the next fire of
// an event runs the hook.
func (m *model) approveSelectedHook() {
	state := m.hooks
	if state == nil || len(state.entries) == 0 || m.tab == nil {
		return
	}
	entry := state.entries[state.selected]
	if !entry.Approvable {
		state.setStatus("the selected hook is not a project hook waiting for approval", true)
		return
	}
	if m.approveHookFn == nil {
		state.setStatus("approving hooks is not available in this session", true)
		return
	}
	if err := m.approveHookFn(entry.Index); err != nil {
		state.setStatus("approve: "+err.Error(), true)
		return
	}

	state.setStatus(fmt.Sprintf("approved the %s hook of the project", entry.Event), false)
	if m.hooksInfoFn != nil {
		state.entries = m.hooksInfoFn()
		for i, refreshed := range state.entries {
			if refreshed.Index == entry.Index {
				state.selected = i
				break
			}
		}
	}
}
