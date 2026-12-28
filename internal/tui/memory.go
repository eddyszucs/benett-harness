// The modal of the long-term memory.
//
// /memory is the user's window into what the agent remembers about this
// project: the path of the memory file, its content as it is, whether
// memory is on for the session, the switch that turns it off, and the keys
// that wipe it. Memory is a prompt-injection persistence mechanism, so it
// has to be visible, reviewable and easy to wipe — and the modal is where
// all three happen.
//
// The modal reads and displays the notes and calls the functions of the
// tab; the composition root owns the store. Nothing here runs the agent or
// enters the conversation. Editing the file by hand is a file edit, not a
// command of this modal.

package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// MemoryState is the memory of a session as the /memory modal shows it.
type MemoryState struct {
	// Path is the file the notes of the project are kept in.
	Path string

	// Text is the content of the memory file, empty when there is none.
	Text string

	// Disabled reports that memory is switched off for the session.
	Disabled bool

	// Err is why the memory file could not be read, if it could not.
	Err string
}

// memoryState is what the modal of the memory shows.
type memoryState struct {
	// modalState is the status and scroll every modal shares.
	modalState

	// state is the last reading of the memory of the tab.
	state MemoryState

	// confirm asks the user to confirm deleting the memory file.
	confirm bool
}

// handleKey implements modal.
func (s *memoryState) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handleMemoryKey(msg)
}

// box implements modal.
func (s *memoryState) box(m *model, width, available int) []string {
	return m.memoryBox(width)
}

// openMemory opens the memory modal for the active tab.
//
// Like the other modals it is not a turn: the prompt is cleared and kept in
// the history, nothing enters the conversation, and the running flag is not
// raised. A request in flight is refused with a note, the same guard /btw
// and /sessions use.
func (m *model) openMemory() (tea.Model, tea.Cmd) {
	t := m.tab
	if m.running {
		m.conv.addNote("the memory panel was not opened: a request is running")
		m.scroll = 0
		return m, nil
	}
	if t == nil || t.memoryFn == nil {
		m.conv.addNote("the memory panel was not opened: memory is not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.memory = &memoryState{state: t.memoryFn()}
	m.input.blur()
	return m, nil
}

// refreshMemory re-reads the memory of the tab.
func (m *model) refreshMemory() {
	if m.memory == nil || m.tab == nil || m.memoryFn == nil {
		return
	}
	m.memory.state = m.memoryFn()
}

// memoryLines returns the wrapped lines of the notes.
func memoryLines(text string, width int) []string {
	plain := stripControlSequences(text)
	if strings.TrimSpace(plain) == "" {
		return nil
	}
	return wrapText(plain, width)
}

// memoryBox renders the modal of the memory.
func (m *model) memoryBox(width int) []string {
	state := m.memory
	if state == nil {
		return nil
	}

	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	title := "Memory · on"
	if state.state.Disabled {
		title = "Memory · off"
	}
	content := []string{m.theme.boxTitle.Render(truncateEnd(title, contentWidth))}

	path := state.state.Path
	if path == "" {
		path = "(no file)"
	}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"file: "+stripControlSequences(path), contentWidth)))

	switch {
	case state.status != "":
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(
			stripControlSequences(state.status), contentWidth)))
	case state.state.Err != "":
		content = append(content, m.theme.errText.Render(truncateEnd(
			stripControlSequences(state.state.Err), contentWidth)))
	case state.state.Disabled:
		content = append(content, m.theme.dim.Render(truncateEnd(
			"memory is off for this session: no notes are loaded or written", contentWidth)))
	default:
		content = append(content, m.theme.dim.Render(truncateEnd(
			"memory is on: these notes load into every new session of this project", contentWidth)))
	}
	content = append(content, "")

	body := memoryLines(state.state.Text, contentWidth)
	bodyHeight := state.bodyHeight(m.availableHeight(), 9)
	if len(body) == 0 {
		body = []string{"(no notes yet)"}
	}
	state.clampScroll(bodyHeight, len(body))
	end := state.scroll + bodyHeight
	if end > len(body) {
		end = len(body)
	}
	for _, line := range body[state.scroll:end] {
		content = append(content, m.theme.assistant.Render(line))
	}

	if len(body) > bodyHeight {
		remaining := len(body) - end
		marker := fmt.Sprintf("… %d more lines below", remaining)
		if remaining == 0 {
			marker = fmt.Sprintf("lines %d–%d of %d", state.scroll+1, end, len(body))
		}
		content = append(content, m.theme.dim.Render(truncateEnd(marker, contentWidth)))
	} else {
		content = append(content, "")
	}

	content = append(content, "")
	if state.confirm {
		content = append(content, m.theme.failure.Render(truncateEnd(
			"Delete the memory file? This cannot be undone.", contentWidth)))
		content = append(content, m.footerStyle("[y] delete   [n/esc] cancel"))
		return boxLines(m.theme.box, content, width)
	}

	stateLabel := "on"
	if state.state.Disabled {
		stateLabel = "off"
	}
	content = append(content, m.footerStyle("[t]oggle on/off (currently "+stateLabel+")   [d]elete memory   [esc] close"))
	content = append(content, m.footerStyle(truncateEnd(
		"[up/down] scroll   [pgup/pgdn] page   —   /memory is your notebook; edit the file to change a note", contentWidth)))

	return boxLines(m.theme.box, content, width)
}

// handleMemoryKey handles the keys of the memory modal.
func (m *model) handleMemoryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.memory
	if state == nil {
		return m, nil
	}

	if state.confirm {
		switch msg.String() {
		case "y":
			state.confirm = false
			if m.tab == nil || m.wipeMemoryFn == nil {
				state.setStatus("memory cannot be deleted in this session", true)
				return m, nil
			}
			if err := m.wipeMemoryFn(); err != nil {
				state.setStatus(fmt.Sprintf("delete the memory: %v", err), true)
				return m, nil
			}
			m.refreshMemory()
			state.setStatus("memory deleted", false)
		case "n", "esc":
			state.confirm = false
			state.setStatus("delete canceled", false)
		}
		return m, nil
	}

	switch msg.String() {
	case "esc":
		return m.closeModal()

	case "t":
		if m.tab == nil || m.toggleMemoryFn == nil {
			state.setStatus("memory cannot be switched in this session", true)
			return m, nil
		}
		disabled, err := m.toggleMemoryFn()
		if err != nil {
			state.setStatus(fmt.Sprintf("switch memory: %v", err), true)
			return m, nil
		}
		m.refreshMemory()
		if disabled {
			state.setStatus("memory is off for this session", false)
		} else {
			state.setStatus("memory is on for this session", false)
		}

	case "d":
		state.confirm = true
		state.clearStatus()

	case "up":
		state.scrollLines(-1)

	case "down":
		state.scrollLines(1)

	case "pgup":
		state.scrollLines(-bodyHeight(m.availableHeight(), 9))

	case "pgdown":
		state.scrollLines(bodyHeight(m.availableHeight(), 9))
	}
	return m, nil
}
