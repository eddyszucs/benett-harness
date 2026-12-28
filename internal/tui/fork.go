// The modal of the fork picker.
//
// /fork branches the conversation of the active tab's session at an
// earlier user prompt. The modal lists the prompts of the session in
// chronological order plus an end-of-session entry that copies everything,
// and starts on the most recent prompt: the place to retry a turn that went
// sideways. Enter creates the fork in the store and opens it as a new tab;
// the original session and the current tab are left untouched.
//
// A fork copies the conversation only. Files on disk are whatever they
// currently are: the footer says so in plain words so nobody expects
// branching to roll a file back.

package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// forkEndLabel is the row of the end of the session: a fork from the end
// copies every event of the session.
const forkEndLabel = "end of session — copy everything"

// forkChoice is one entry of the fork picker.
type forkChoice struct {
	// at is what Store.Fork takes: the 1-based user message to branch
	// before, or 0 to copy the whole session.
	at int

	// label is the row shown for the choice.
	label string
}

// forkState is what the modal of the fork picker shows.
type forkState struct {
	// modalState is the status, selection and scroll every modal shares.
	modalState

	// sessionID is the session being forked.
	sessionID string

	// choices are the user prompts in chronological order, then the end
	// entry.
	choices []forkChoice
}

// newForkState builds the picker for a session's fork points.
//
// The selection starts on the last user prompt when there is one: forking
// before the most recent prompt is how a turn is retried differently. A
// session without prompts starts on the end entry.
func newForkState(sessionID string, points []session.ForkPoint) *forkState {
	state := &forkState{sessionID: sessionID}
	for _, point := range points {
		text := strings.Join(strings.Fields(stripControlSequences(point.Text)), " ")
		if text == "" {
			text = "(empty prompt)"
		}
		state.choices = append(state.choices, forkChoice{
			at:    point.Index,
			label: fmt.Sprintf("before prompt %d: %s", point.Index, text),
		})
	}
	state.choices = append(state.choices, forkChoice{at: 0, label: forkEndLabel})
	if len(points) > 0 {
		state.selected = len(points) - 1
	}
	return state
}

// selectedChoice returns the highlighted entry.
func (s *forkState) selectedChoice() (forkChoice, bool) {
	if s.selected < 0 || s.selected >= len(s.choices) {
		return forkChoice{}, false
	}
	return s.choices[s.selected], true
}

// handleKey implements modal.
func (s *forkState) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handleForkKey(msg)
}

// box implements modal.
func (s *forkState) box(m *model, width, available int) []string {
	return m.forkBox(width)
}

// closesOnEscape implements modalEscapeCloser.
func (s *forkState) closesOnEscape() {}

// openFork opens the fork picker for the active tab's session.
//
// Like /btw and /sessions the picker is not a turn: the prompt is cleared
// and kept in the history, and nothing enters the conversation. A request
// in flight is the same guard as /sessions: one request at a time, and the
// note says the picker was not opened.
func (m *model) openFork() (tea.Model, tea.Cmd) {
	if m.running {
		m.conv.addNote("the fork picker was not opened: a request is running")
		m.scroll = 0
		return m, nil
	}
	if m.opts.Sessions == nil {
		m.conv.addNote("the fork picker was not opened: no session store is available")
		m.scroll = 0
		return m, nil
	}
	id := m.currentSessionID()
	if id == "" {
		m.conv.addNote("the fork picker was not opened: the active tab has no session")
		m.scroll = 0
		return m, nil
	}

	points, err := m.opts.Sessions.ForkPoints(id)
	if err != nil {
		m.conv.addNote(fmt.Sprintf("the fork picker could not read the session: %v", err))
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.fork = newForkState(id, points)
	m.input.blur()
	return m, nil
}

// handleForkKey handles the keys of the fork picker.
//
// The modal owns the keyboard while it is open: escape closes it instead of
// quitting, the arrows move the selection, and enter creates the fork and
// opens it as a new tab. A failure stays in the modal's status line so the
// user can pick another point or close the picker.
func (m *model) handleForkKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.fork
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "up":
		state.move(-1, len(state.choices))
		return m, nil

	case "down":
		state.move(1, len(state.choices))
		return m, nil

	case "pgup":
		state.move(-bodyHeight(m.availableHeight(), 10), len(state.choices))
		return m, nil

	case "pgdown":
		state.move(bodyHeight(m.availableHeight(), 10), len(state.choices))
		return m, nil

	case "enter":
		choice, ok := state.selectedChoice()
		if !ok {
			return m, nil
		}
		if m.opts.OpenSession == nil {
			state.setStatus("cannot open the fork here", true)
			return m, nil
		}
		newID, err := m.opts.Sessions.Fork(state.sessionID, choice.at)
		if err != nil {
			state.setStatus(fmt.Sprintf("fork failed: %v", err), true)
			return m, nil
		}
		opened, err := m.opts.OpenSession(newID)
		if err != nil {
			state.setStatus(fmt.Sprintf("fork %s was created but could not be opened: %v", newID, err), true)
			return m, nil
		}
		if opened == nil || opened.Loop == nil {
			state.setStatus("open failed: the session has no agent loop", true)
			return m, nil
		}
		m.fork = nil
		// The fork opens as a tab beside the current one: the tab that
		// asked for the fork stays as it was.
		return m, m.appendOpenedTab(opened, "")

	default:
		return m, nil
	}
}

// forkBox renders the modal of the fork picker.
func (m *model) forkBox(width int) []string {
	state := m.fork
	if state == nil {
		return nil
	}

	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Fork session")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"from "+stripControlSequences(state.sessionID), contentWidth)))
	content = append(content, "")

	rows := state.bodyHeight(m.availableHeight(), 10)
	state.scrollToSelection(rows, len(state.choices))
	scroll := state.scroll
	end := scroll + rows
	if end > len(state.choices) {
		end = len(state.choices)
	}
	if len(state.choices) == 0 {
		content = append(content, m.theme.dim.Render(truncateEnd("no prompts", contentWidth)))
	} else {
		for i := scroll; i < end; i++ {
			content = append(content, m.forkRow(i, state.choices[i], contentWidth))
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
	// The promise of the fork in plain words: the conversation is copied,
	// the files on disk are not rolled back.
	content = append(content, m.theme.dim.Render(truncateEnd(
		"copies everything before the chosen prompt; files on disk are not changed", contentWidth)))
	content = append(content, m.footerStyle(truncateEnd(
		"[enter] fork  [up/down] choose  [pgup/pgdn] page  [esc] close", contentWidth)))

	return boxLines(m.theme.box, content, width)
}

// forkRow renders one choice of the picker as exactly one visual line.
func (m *model) forkRow(index int, choice forkChoice, width int) string {
	marker := "  "
	selected := m.fork != nil && index == m.fork.selected
	if selected {
		marker = "> "
	}
	row := truncateEnd(marker+choice.label, width)
	if selected {
		return m.theme.accent.Render(row)
	}
	return row
}
