// Rewind, undo and redo in the interface.
//
// /undo rolls back the last turn of the active tab — the conversation and
// the files benett's own edit tools changed — and puts the undone prompt
// back in the input box so it can be edited and sent again. /redo brings
// the last rolled-back turn back. /rewind opens a picker over the live
// prompts of the session and rolls back to before any of them: both the
// conversation and the files, code only, or conversation only.
//
// The honest limit is part of the copy: only files that write_file,
// edit_file and apply_patch changed are snapshotted. A file changed by a
// shell command is not restored, and the picker footer says so.

package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// RewindResult is what a rewind operation hands back to the interface: the
// prompt that was rolled back (empty for a redo), the scope, the live events
// of the session after the operation, and the accounting of the loop.
type RewindResult struct {
	// Prompt is the text of the prompt the rollback returned to before,
	// ready to be put back in the input box. It is empty for a redo.
	Prompt string

	// Scope is what the operation touched: both, conversation or code.
	Scope string

	// Events are the live events of the session after the operation.
	Events []session.Event

	// Usage and ContextTokens are the accounting of the loop after the
	// operation, so the status bar shows the truth.
	Usage         provider.Usage
	ContextTokens int
}

// parseUndoCommand reports whether a prompt is the exact /undo command.
func parseUndoCommand(text string) bool {
	name, args, ok := skills.ParseCommand(text)
	return ok && name == "undo" && args == ""
}

// parseRedoCommand reports whether a prompt is the exact /redo command.
func parseRedoCommand(text string) bool {
	name, args, ok := skills.ParseCommand(text)
	return ok && name == "redo" && args == ""
}

// parseRewindCommand reports whether a prompt is the /rewind command.
func parseRewindCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "rewind"
}

// runUndo rolls back the last turn of the active tab.
func (m *model) runUndo() (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("undo was not run: a request is running")
		m.scroll = 0
		return m, nil
	}
	t := m.tab
	if t == nil || t.undoFn == nil {
		m.conv.addNote("undo is not available in this session")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()
	res, err := t.undoFn()
	if err != nil {
		m.conv.addNote(fmt.Sprintf("undo failed: %v", err))
		m.scroll = 0
		return m, nil
	}

	m.applyRewindResult(t, res, rewindNote("undid last turn", res.Scope))
	if res.Prompt != "" {
		// The restored prompt is ready to edit: put the cursor at its end
		// so typing appends instead of prepending.
		m.input.setValueWithCursor(res.Prompt, utf8.RuneCountInString(res.Prompt))
	}
	return m, nil
}

// runRedo brings back the turn the last undo rolled back.
func (m *model) runRedo() (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("redo was not run: a request is running")
		m.scroll = 0
		return m, nil
	}
	t := m.tab
	if t == nil || t.redoFn == nil {
		m.conv.addNote("redo is not available in this session")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()
	res, err := t.redoFn()
	if err != nil {
		m.conv.addNote(fmt.Sprintf("redo failed: %v", err))
		m.scroll = 0
		return m, nil
	}

	m.applyRewindResult(t, res, rewindNote("redid last turn", res.Scope))
	return m, nil
}

// applyRewindResult replaces the conversation of a tab with the live events
// of the session when the operation touched the conversation, refreshes the
// accounting and adds the note.
func (m *model) applyRewindResult(t *tab, res RewindResult, note string) {
	if res.Scope == session.ScopeBoth || res.Scope == session.ScopeConversation {
		t.conv.clear()
		t.conv.restore((&session.Transcript{Events: res.Events}).Messages())
	}
	t.usage = res.Usage
	t.contextTokens = res.ContextTokens
	t.contextUnmeasured = false
	t.conv.addNote(note)
	t.scroll = 0
}

// rewindNote is the note a rewind operation leaves in the conversation.
func rewindNote(action, scope string) string {
	if scope == session.ScopeConversation {
		return action + " — conversation only; files left as they are"
	}
	return action + " — files restored (only files benett's edit tools changed; shell edits are not restored)"
}

// rewindChoice is one entry of the rewind picker.
type rewindChoice struct {
	// index is the 1-based user prompt to rewind to before.
	index int

	// label is the row shown for the choice.
	label string
}

// rewindState is what the modal of the rewind picker shows.
type rewindState struct {
	// sessionID is the session being rewound.
	sessionID string

	// choices are the live user prompts in chronological order.
	choices []rewindChoice

	// selected is the index of the highlighted entry.
	selected int

	// scroll is the index of the first visible row.
	scroll int

	// status is the last failure of an action, shown above the footer.
	status string

	// statusErr reports that the status is an error.
	statusErr bool
}

// newRewindState builds the picker for the live prompts of a session.
//
// The selection starts on the last prompt: undoing the most recent turn is
// the common case, and an earlier prompt is one arrow key away.
func newRewindState(sessionID string, points []session.ForkPoint) *rewindState {
	state := &rewindState{sessionID: sessionID}
	for _, point := range points {
		text := strings.Join(strings.Fields(stripControlSequences(point.Text)), " ")
		if text == "" {
			text = "(empty prompt)"
		}
		state.choices = append(state.choices, rewindChoice{
			index: point.Index,
			label: fmt.Sprintf("before prompt %d: %s", point.Index, text),
		})
	}
	if len(points) > 0 {
		state.selected = len(points) - 1
	}
	return state
}

// selectedChoice returns the highlighted entry.
func (s *rewindState) selectedChoice() (rewindChoice, bool) {
	if s.selected < 0 || s.selected >= len(s.choices) {
		return rewindChoice{}, false
	}
	return s.choices[s.selected], true
}

// clamp keeps the selection inside the list.
func (s *rewindState) clamp() {
	if len(s.choices) == 0 {
		s.selected = 0
		s.scroll = 0
		return
	}
	if s.selected >= len(s.choices) {
		s.selected = len(s.choices) - 1
	}
	if s.selected < 0 {
		s.selected = 0
	}
}

// move moves the selection by delta entries.
func (s *rewindState) move(delta int) {
	if len(s.choices) == 0 {
		return
	}
	s.selected += delta
	s.clamp()
}

// setStatus records the failure of an action.
func (s *rewindState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// openRewind opens the rewind picker for the active tab's session.
func (m *model) openRewind() (tea.Model, tea.Cmd) {
	if m.running {
		m.conv.addNote("the rewind picker was not opened: a request is running")
		m.scroll = 0
		return m, nil
	}
	if m.opts.Sessions == nil {
		m.conv.addNote("the rewind picker was not opened: no session store is available")
		m.scroll = 0
		return m, nil
	}
	id := m.currentSessionID()
	if id == "" {
		m.conv.addNote("the rewind picker was not opened: the active tab has no session")
		m.scroll = 0
		return m, nil
	}

	points, err := m.opts.Sessions.ForkPoints(id)
	if err != nil {
		m.conv.addNote(fmt.Sprintf("the rewind picker could not read the session: %v", err))
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.rewind = newRewindState(id, points)
	m.input.blur()
	return m, nil
}

// handleRewindKey handles the keys of the rewind picker.
func (m *model) handleRewindKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.rewind
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		m.rewind = nil
		return m, m.input.focus()

	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	case "up":
		state.move(-1)
		return m, nil

	case "down":
		state.move(1)
		return m, nil

	case "pgup":
		state.move(-m.rewindRows())
		return m, nil

	case "pgdown":
		state.move(m.rewindRows())
		return m, nil

	case "enter":
		return m.executeRewind(session.ScopeBoth)

	case "c":
		return m.executeRewind(session.ScopeCode)

	case "v":
		return m.executeRewind(session.ScopeConversation)

	default:
		return m, nil
	}
}

// executeRewind runs the rewind to the selected prompt with a scope.
//
// A failure stays in the modal's status line so the user can pick another
// prompt or scope; a success closes the picker and replaces the
// conversation of the tab.
func (m *model) executeRewind(scope string) (tea.Model, tea.Cmd) {
	state := m.rewind
	if state == nil {
		return m, nil
	}
	choice, ok := state.selectedChoice()
	if !ok {
		state.setStatus("there is no prompt to rewind to", true)
		return m, nil
	}
	t := m.tab
	if t == nil || t.rewindToFn == nil {
		state.setStatus("rewind is not available in this session", true)
		return m, nil
	}
	res, err := t.rewindToFn(choice.index, scope)
	if err != nil {
		state.setStatus(fmt.Sprintf("rewind failed: %v", err), true)
		return m, nil
	}
	m.rewind = nil
	m.applyRewindResult(t, res, rewindNote(fmt.Sprintf("rewound to before prompt %d", choice.index), scope))
	return m, m.input.focus()
}

// rewindRows is how many choice rows the modal shows at once.
func (m *model) rewindRows() int {
	rows := m.availableHeight() - 11
	if rows < 1 {
		rows = 1
	}
	return rows
}

// rewindBox renders the modal of the rewind picker.
func (m *model) rewindBox(width int) []string {
	state := m.rewind
	if state == nil {
		return nil
	}

	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Rewind")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"session "+stripControlSequences(state.sessionID), contentWidth)))
	content = append(content, "")

	rows := m.rewindRows()
	scroll := adjustRewindScroll(state, rows, len(state.choices))
	end := scroll + rows
	if end > len(state.choices) {
		end = len(state.choices)
	}
	if len(state.choices) == 0 {
		content = append(content, m.theme.dim.Render(truncateEnd("no prompts to rewind to", contentWidth)))
	} else {
		for i := scroll; i < end; i++ {
			content = append(content, m.rewindRow(i, state.choices[i], contentWidth))
		}
	}

	content = append(content, "")
	if state.status != "" {
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(
			stripControlSequences(state.status), contentWidth)))
	}
	// The honest limit of the mechanism in plain words.
	content = append(content, m.theme.dim.Render(truncateEnd(
		"shell edits are not restored — only files benett's edit tools changed", contentWidth)))
	content = append(content, m.footerStyle(truncateEnd(
		"[enter] both  [c] code only  [v] conversation only  [esc] close", contentWidth)))
	content = append(content, m.footerStyle(truncateEnd(
		"[up/down] choose   [pgup/pgdn] page", contentWidth)))

	return boxLines(m.theme.box, content, width)
}

// rewindRow renders one choice of the picker as exactly one visual line.
func (m *model) rewindRow(index int, choice rewindChoice, width int) string {
	marker := "  "
	selected := m.rewind != nil && index == m.rewind.selected
	if selected {
		marker = "> "
	}
	row := truncateEnd(marker+choice.label, width)
	if selected {
		return m.theme.accent.Render(row)
	}
	return row
}

// adjustRewindScroll moves the window so the selection stays visible.
func adjustRewindScroll(state *rewindState, rows, total int) int {
	scroll := state.scroll
	if state.selected < scroll {
		scroll = state.selected
	}
	if state.selected >= scroll+rows {
		scroll = state.selected - rows + 1
	}
	if maxScroll := total - rows; scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	state.scroll = scroll
	return scroll
}
