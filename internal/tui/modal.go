// The overlay modals of the interface.
//
// Every modal is one overlay that owns the keyboard and the conversation
// area while it is open. This file holds what they share: the state they
// embed (status line, selection, scroll), the modal interface and the one
// registry that registers each modal for key dispatch, rendering and the
// modalOpen query.

package tui

import tea "github.com/charmbracelet/bubbletea"

// modalState is the state and behavior every overlay modal shares: the
// status line, the highlighted selection and the scroll offset. It is
// embedded in the state of each modal, so the fields and methods are
// promoted and read as s.status, s.selected, s.scroll, s.setStatus and so
// on.
type modalState struct {
	// status is the last remark of an action, shown above the footer.
	status string

	// statusErr reports that the status is an error.
	statusErr bool

	// selected is the index of the highlighted row of a list modal.
	selected int

	// scroll is the first body line or list row that is shown.
	scroll int
}

// setStatus records the result of an action.
func (s *modalState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// clearStatus removes the remark of an earlier action.
func (s *modalState) clearStatus() {
	s.status = ""
	s.statusErr = false
}

// clamp keeps the selection on an existing row of total entries.
func (s *modalState) clamp(total int) {
	if total <= 0 {
		s.selected = 0
		return
	}
	if s.selected >= total {
		s.selected = total - 1
	}
	if s.selected < 0 {
		s.selected = 0
	}
}

// move moves the selection by delta entries, clamped at both ends.
func (s *modalState) move(delta, total int) {
	s.selected += delta
	s.clamp(total)
}

// bodyHeight is how many body rows the modal may show: the available rows
// minus the fixed chrome it reserves, at least one.
func (s *modalState) bodyHeight(available, reserved int) int {
	return bodyHeight(available, reserved)
}

// bodyHeight returns how many body rows fit in the available rows once the
// reserved chrome is taken out, never less than one.
func bodyHeight(available, reserved int) int {
	height := available - reserved
	if height < 1 {
		height = 1
	}
	return height
}

// scrollLines moves the scroll offset by delta lines, never above the top.
func (s *modalState) scrollLines(delta int) {
	s.scroll += delta
	if s.scroll < 0 {
		s.scroll = 0
	}
}

// scrollToSelection moves the scroll window so the selected row stays
// visible in a list of total entries shown rows at a time.
func (s *modalState) scrollToSelection(rows, total int) {
	s.scroll = adjustPickerScroll(s.selected, s.scroll, rows, total)
}

// clampScroll keeps the scroll offset inside a body of total lines shown a
// bodyHeight lines at a time.
func (s *modalState) clampScroll(bodyHeight, total int) {
	maxScroll := total - bodyHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if s.scroll > maxScroll {
		s.scroll = maxScroll
	}
	if s.scroll < 0 {
		s.scroll = 0
	}
}

// modal is one overlay that owns the keyboard and the conversation area
// while it is open.
type modal interface {
	// handleKey handles one key press while the modal owns the keyboard.
	handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd)
	// box renders the overlay into width columns for the available rows of
	// the conversation area.
	box(m *model, width, available int) []string
}

// modalEscapeCloser is implemented by a modal whose escape simply closes
// it and hands the keyboard back to the prompt. A modal that uses escape
// for a sub-mode (a confirm, a rename, a peek view) does not implement it
// and handles the key itself.
type modalEscapeCloser interface {
	closesOnEscape()
}

// modalQuitter is implemented by a modal that must undo something before
// ctrl+c stops the run and ends the program.
type modalQuitter interface {
	beforeQuit(m *model)
}

// modalEntry is one registered modal: how to read its state from the model
// and how to clear it when it closes.
type modalEntry struct {
	get   func(m *model) modal
	clear func(m *model)
}

// modalOf adapts a pointer field to the modal interface: a nil pointer is
// a closed modal, and a nil interface, never a typed nil.
func modalOf[T any, P interface {
	*T
	modal
}](p P) modal {
	if p == nil {
		return nil
	}
	return p
}

// modals is the single registration of every overlay modal: the key
// dispatcher, the renderer and modalOpen all walk this list, in the order
// a modal takes precedence.
var modals = []modalEntry{
	{
		get:   func(m *model) modal { return modalOf(m.approval) },
		clear: func(m *model) { m.approval = nil; m.approvalPreview = "" },
	},
	{
		get:   func(m *model) modal { return modalOf(m.plan) },
		clear: func(m *model) { m.plan = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.askUser) },
		clear: func(m *model) { m.askUser = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.side) },
		clear: func(m *model) { m.side = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.fork) },
		clear: func(m *model) { m.fork = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.rewind) },
		clear: func(m *model) { m.rewind = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.diff) },
		clear: func(m *model) { m.diff = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.export) },
		clear: func(m *model) { m.export = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.sessions) },
		clear: func(m *model) { m.sessions = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.memory) },
		clear: func(m *model) { m.memory = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.permissions) },
		clear: func(m *model) { m.permissions = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.mcp) },
		clear: func(m *model) { m.mcp = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.usageModal) },
		clear: func(m *model) { m.usageModal = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.doctor) },
		clear: func(m *model) { m.doctor = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.hooks) },
		clear: func(m *model) { m.hooks = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.agents) },
		clear: func(m *model) { m.agents = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.loops) },
		clear: func(m *model) { m.loops = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.models) },
		clear: func(m *model) { m.models = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.effortPicker) },
		clear: func(m *model) { m.effortPicker = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.contextPicker) },
		clear: func(m *model) { m.contextPicker = nil },
	},
	{
		get: func(m *model) modal { return modalOf(m.connect) },
		clear: func(m *model) {
			// The pasted key must not linger in memory once the modal
			// closes.
			if m.connect != nil {
				m.connect.key = nil
			}
			m.connect = nil
		},
	},
	{
		get:   func(m *model) modal { return modalOf(m.themes) },
		clear: func(m *model) { m.themes = nil },
	},
	{
		get:   func(m *model) modal { return modalOf(m.keybindings) },
		clear: func(m *model) { m.keybindings = nil },
	},
	{
		get: func(m *model) modal {
			if !m.help {
				return nil
			}
			return helpModal{}
		},
		clear: func(m *model) { m.help = false; m.helpScroll = 0 },
	},
}

// activeModal returns the modal that owns the keyboard, or nil when none is
// open.
func (m *model) activeModal() modal {
	for _, entry := range modals {
		if md := entry.get(m); md != nil {
			return md
		}
	}
	return nil
}

// closeModal dismisses the active modal and hands the keyboard back to the
// prompt.
func (m *model) closeModal() (tea.Model, tea.Cmd) {
	for _, entry := range modals {
		if entry.get(m) != nil {
			entry.clear(m)
			break
		}
	}
	return m, m.input.focus()
}

// dispatchModalKey routes a key press to the open modal. The keys every
// modal shares are handled here once: ctrl+c stops the run and ends the
// program, and escape closes a modal that simply closes on escape. The
// modal's own handler sees every other key.
func (m *model) dispatchModalKey(md modal, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		if q, ok := md.(modalQuitter); ok {
			q.beforeQuit(m)
		}
		m.stop()
		return m, tea.Quit
	case "esc":
		if _, ok := md.(modalEscapeCloser); ok {
			return m.closeModal()
		}
	}
	return md.handleKey(m, msg)
}

// helpModal adapts the help overlay to the modal interface. The help is a
// pair of flags on the model, so it has no state struct of its own.
type helpModal struct{}

// handleKey handles the keys of the help overlay.
func (helpModal) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "?":
		m.help = false
		m.helpScroll = 0
	case "up":
		if m.helpScroll > 0 {
			m.helpScroll--
		}
	case "down":
		m.helpScroll++
	case "pgup":
		m.helpScroll -= max(1, m.availableHeight())
		if m.helpScroll < 0 {
			m.helpScroll = 0
		}
	case "pgdown":
		m.helpScroll += max(1, m.availableHeight())
	}
	return m, nil
}

// box renders the help overlay.
func (helpModal) box(m *model, width, available int) []string {
	return m.scrolledHelp(width, available)
}

// modalOpen reports whether a modal overlay owns the conversation area.
func (m *model) modalOpen() bool {
	return m.activeModal() != nil
}
