// The modal of the health check.
//
// /doctor runs the same checks as `benett doctor`: the configuration, the
// presence of credentials (never their values), provider reachability and the
// MCP servers. The checks run asynchronously so the interface stays
// responsive while a provider times out.

package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// Status values of a DoctorCheck.
const (
	// DoctorOK is a check that passed.
	DoctorOK = "ok"
	// DoctorWarn is a check that is not fatal but worth fixing.
	DoctorWarn = "warn"
	// DoctorFail is a check that failed.
	DoctorFail = "fail"
)

// DoctorCheck is one line of the doctor report.
type DoctorCheck struct {
	// Status is "ok", "warn" or "fail".
	Status string `json:"status"`

	// Name is the short label of the check, e.g. "provider anthropic key".
	Name string `json:"name"`

	// Detail is what the check found, never the value of a credential.
	Detail string `json:"detail"`
}

// doctorResultMsg carries the result of the asynchronous check.
type doctorResultMsg struct {
	checks []DoctorCheck
}

// doctorState is what the doctor modal shows.
type doctorState struct {
	// loading reports that the checks are still running.
	loading bool

	// checks are the results of the checks once loading is false.
	checks []DoctorCheck

	// scroll is the first body line that is shown.
	scroll int
}

// parseDoctorCommand reports whether a prompt is the /doctor command.
func parseDoctorCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "doctor"
}

// openDoctor opens the doctor modal and starts the checks.
func (m *model) openDoctor() (tea.Model, tea.Cmd) {
	t := m.tab
	if t == nil || t.doctorFn == nil {
		m.conv.addNote("doctor is not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.doctor = &doctorState{loading: true}
	m.input.blur()

	fn := t.doctorFn
	ctx := m.ctx
	return m, func() tea.Msg {
		return doctorResultMsg{checks: fn(ctx)}
	}
}

// doctorGlyph returns the status glyph of a check.
func doctorGlyph(status string) string {
	switch status {
	case DoctorOK:
		return "✓"
	case DoctorWarn:
		return "!"
	case DoctorFail:
		return "✗"
	default:
		return "?"
	}
}

// doctorBodyHeight is how many lines of the modal body are shown.
func (m *model) doctorBodyHeight() int {
	height := m.availableHeight() - 8
	if height < 1 {
		height = 1
	}
	return height
}

// doctorBox renders the doctor modal.
func (m *model) doctorBox(width int) []string {
	state := m.doctor
	if state == nil {
		return nil
	}

	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render(truncateEnd("Doctor", contentWidth))}
	content = append(content, "")

	if state.loading {
		content = append(content, m.theme.dim.Render(truncateEnd("checking… (providers, MCP)", contentWidth)))
		content = append(content, "")
		content = append(content, m.theme.accent.Render("[esc]")+" "+m.theme.dim.Render("close"))
		return boxLines(m.theme.box, content, width)
	}

	var body []string
	if len(state.checks) == 0 {
		body = append(body, m.theme.dim.Render(truncateEnd("(no checks)", contentWidth)))
	}
	for _, check := range state.checks {
		text := fmt.Sprintf("%s %s: %s",
			doctorGlyph(check.Status),
			stripControlSequences(check.Name),
			stripControlSequences(check.Detail))
		text = truncateEnd(text, contentWidth)
		var rendered string
		switch check.Status {
		case DoctorOK:
			rendered = m.theme.success.Render(text)
		case DoctorFail:
			rendered = m.theme.failure.Render(text)
		default:
			rendered = m.theme.accent.Render(text)
		}
		body = append(body, rendered)
	}

	bodyHeight := m.doctorBodyHeight()
	if bodyHeight > len(body) {
		bodyHeight = len(body)
	}
	maxScroll := len(body) - bodyHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if state.scroll > maxScroll {
		state.scroll = maxScroll
	}
	if state.scroll < 0 {
		state.scroll = 0
	}
	end := state.scroll + bodyHeight
	content = append(content, body[state.scroll:end]...)

	content = append(content, "")
	content = append(content, m.theme.accent.Render("[esc]")+" "+m.theme.dim.Render("close")+"   "+
		m.theme.accent.Render("[up/down]")+" "+m.theme.dim.Render("scroll"))

	return boxLines(m.theme.box, content, width)
}

// handleDoctorKey handles the keys of the doctor modal.
func (m *model) handleDoctorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.doctor
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		m.doctor = nil
		return m, m.input.focus()

	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	case "up":
		if state.scroll > 0 {
			state.scroll--
		}

	case "down":
		state.scroll++

	case "pgup":
		state.scroll -= m.doctorBodyHeight()
		if state.scroll < 0 {
			state.scroll = 0
		}

	case "pgdown":
		state.scroll += m.doctorBodyHeight()
	}
	return m, nil
}
