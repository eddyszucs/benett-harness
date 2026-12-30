// The modal of a structured question.
//
// The ask_user tool asks one question with fixed options; this modal is
// where the user answers it. It is registered in the modal registry like
// every overlay (modal.go), embeds the shared modalState, and owns the
// keyboard while open: up/down and 1-6 choose, enter confirms, space
// toggles in a multi-select, t opens the free-text line when the question
// offers one, and escape refuses — an unanswered question is a refusal the
// tool reports as its error, never a fabricated answer.
//
// The Asker is the TUI side of the tool, the way PlanApprover is the side
// of the plan tool: the tool knows nothing about the modal, and the modal
// knows nothing about the tool. The composition root adapts the two
// signatures.

package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
)

// askResult is the answer of the modal: the chosen text, or a refusal.
type askResult struct {
	answer  string
	refused bool
}

// askUserRequestMsg is a question arriving on the event loop: the tool
// runs on the goroutine of the loop and the modal lives in the event loop.
type askUserRequestMsg struct {
	question  string
	options   []string
	multi     bool
	allowText bool
	respond   chan askResult
}

// Asker asks the user a structured question.
type Asker struct {
	mu   sync.RWMutex
	send func(tea.Msg)
}

// NewAsker returns an asker that asks the user about a question.
func NewAsker() *Asker {
	return &Asker{}
}

// setSend installs the function that reaches the running program.
func (a *Asker) setSend(send func(tea.Msg)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.send = send
}

// AskUser shows the question and waits for the answer.
//
// It refuses when the question cannot be asked or answered: no program
// running (an unattended run), a canceled run, or the user pressing escape.
func (a *Asker) AskUser(ctx context.Context, question string, options []string, multi, allowText bool) (string, error) {
	a.mu.RLock()
	send := a.send
	a.mu.RUnlock()

	if send == nil {
		return "", fmt.Errorf("tui: no program running to ask the question")
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("tui: the question was canceled: %w", err)
	}

	respond := make(chan askResult, 1)
	delivered := make(chan struct{})
	go func() {
		send(askUserRequestMsg{
			question: question, options: options, multi: multi,
			allowText: allowText, respond: respond,
		})
		close(delivered)
	}()

	select {
	case <-delivered:
	case <-ctx.Done():
		return "", fmt.Errorf("tui: the question was canceled: %w", ctx.Err())
	}

	select {
	case result := <-respond:
		if result.refused {
			return "", fmt.Errorf("tui: the user did not answer the question")
		}
		return result.answer, nil
	case <-ctx.Done():
		return "", fmt.Errorf("tui: the question was canceled: %w", ctx.Err())
	}
}

// askUserState is what the modal shows.
type askUserState struct {
	// modalState is the selection every list modal shares.
	modalState

	question  string
	options   []string
	multi     bool
	allowText bool

	// chosen holds the toggled options of a multi-select.
	chosen map[int]bool

	// textMode is the free-text line being typed; text is its content.
	textMode bool
	text     []rune
}

// handleKey implements modal.
func (s *askUserState) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handleAskUserKey(msg)
}

// box implements modal.
func (s *askUserState) box(m *model, width, available int) []string {
	return m.askUserBoxFor(width, available)
}

// newAskUserState builds the state of the modal for a question.
func newAskUserState(msg askUserRequestMsg) *askUserState {
	return &askUserState{
		question:  msg.question,
		options:   msg.options,
		multi:     msg.multi,
		allowText: msg.allowText,
		chosen:    map[int]bool{},
	}
}

// answer builds the answer text: the chosen options, plus the free text
// when the user typed some.
func (s *askUserState) answer() string {
	var parts []string
	if s.multi {
		for i, option := range s.options {
			if s.chosen[i] {
				parts = append(parts, option)
			}
		}
	} else if len(s.options) > 0 {
		parts = append(parts, s.options[s.selected])
	}
	answer := strings.Join(parts, ", ")
	if text := strings.TrimSpace(string(s.text)); text != "" {
		if answer != "" {
			answer += ": " + text
		} else {
			answer = text
		}
	}
	return answer
}

// hasAnswer reports whether the current state answers the question.
func (s *askUserState) hasAnswer() bool {
	if s.multi {
		for _, on := range s.chosen {
			if on {
				return true
			}
		}
	} else if len(s.options) > 0 {
		return true
	}
	return strings.TrimSpace(string(s.text)) != ""
}

// askUserBoxFor renders the modal inside the available rows.
func (m *model) askUserBoxFor(width, available int) []string {
	state := m.askUser
	if state == nil {
		return nil
	}
	contentWidth := boxContentWidth(width)

	var body []string
	body = append(body, m.theme.boxTitle.Render(truncateEnd("Question", contentWidth)))
	for _, line := range wrapText(stripControlSequences(state.question), contentWidth) {
		body = append(body, renderInlineSpans(m.theme, m.theme.dim, line))
	}
	body = append(body, "")
	for i, option := range state.options {
		marker := " "
		if state.multi {
			if state.chosen[i] {
				marker = "x"
			}
			marker = "[" + marker + "]"
		} else if i == state.selected {
			marker = "(x)"
		} else {
			marker = "( )"
		}
		cursor := "  "
		if i == state.selected {
			cursor = "› "
		}
		line := cursor + marker + " " + option
		body = append(body, m.theme.dim.Render(truncateEnd(stripControlSequences(line), contentWidth)))
	}
	if text := string(state.text); text != "" || state.textMode {
		line := "› " + text
		if state.textMode {
			line += "▏"
		}
		body = append(body, m.theme.dim.Render(truncateEnd(stripControlSequences(line), contentWidth)))
	}

	if state.status != "" {
		style := m.theme.dim
		if state.statusErr {
			style = m.theme.failure
		}
		body = append(body, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}

	var footerText string
	if state.textMode {
		footerText = "[enter] answer with this text   [esc] back to the options"
	} else if state.multi {
		footerText = "[up/down] choose   [space] toggle   [enter] answer   [t] free text   [esc] refuse"
		if !state.allowText {
			footerText = "[up/down] choose   [space] toggle   [enter] answer   [esc] refuse"
		}
	} else {
		footerText = "[up/down] choose   [enter] answer   [t] free text   [esc] refuse"
		if !state.allowText {
			footerText = "[up/down] choose   [enter] answer   [esc] refuse"
		}
	}
	var footer []string
	for _, line := range wrapFooterChoices(footerText, contentWidth) {
		footer = append(footer, m.footerStyle(line))
	}

	contentBudget := available - 2
	if contentBudget < 0 {
		contentBudget = 0
	}
	if len(footer) > contentBudget {
		footer = footer[:contentBudget]
	}
	bodyBudget := contentBudget - len(footer)
	if len(body) > bodyBudget {
		switch {
		case bodyBudget <= 0:
			body = nil
		case bodyBudget == 1:
			body = body[:1]
		default:
			shortened := append([]string{}, body[:bodyBudget-1]...)
			shortened = append(shortened, m.theme.dim.Render(truncateEnd("… [question shortened]", contentWidth)))
			body = shortened
		}
	}

	content := make([]string, 0, len(body)+len(footer))
	content = append(content, body...)
	content = append(content, footer...)
	return boxLines(m.theme.box, content, width)
}

// handleAskUserKey answers the modal of the question.
func (m *model) handleAskUserKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.askUser
	if state == nil {
		return m, nil
	}

	if state.textMode {
		switch msg.String() {
		case "enter":
			if state.hasAnswer() {
				m.answerAskUser(state.answer(), false)
				return m, m.input.focus()
			}
			state.setStatus("choose an option or type an answer first", true)
			return m, nil
		case "esc":
			state.textMode = false
			return m, nil
		case "backspace":
			if len(state.text) > 0 {
				state.text = state.text[:len(state.text)-1]
			}
			return m, nil
		default:
			// A paste can carry newlines and tabs: the free-text line
			// is one line, so they are dropped instead of breaking
			// the box layout.
			for _, r := range msg.Runes {
				if r != '\n' && r != '\r' && r != '\t' {
					state.text = append(state.text, r)
				}
			}
			return m, nil
		}
	}

	switch msg.String() {
	case "up":
		state.move(-1, len(state.options))
	case "down":
		state.move(1, len(state.options))
	case "space", " ":
		if state.multi {
			state.chosen[state.selected] = !state.chosen[state.selected]
		} else {
			m.answerAskUser(state.answer(), false)
			return m, m.input.focus()
		}
	case "enter":
		if state.hasAnswer() {
			m.answerAskUser(state.answer(), false)
			return m, m.input.focus()
		}
		state.setStatus("choose at least one option, or press t for free text", true)
	case "t":
		if state.allowText {
			state.textMode = true
		}
	case "esc":
		m.answerAskUser("", true)
		return m, m.input.focus()
	default:
		// The digits 1-6 select an option directly.
		if len(msg.String()) == 1 && msg.String()[0] >= '1' && msg.String()[0] <= '9' {
			idx := int(msg.String()[0] - '1')
			if idx < len(state.options) {
				state.selected = idx
				if !state.multi {
					m.answerAskUser(state.answer(), false)
					return m, m.input.focus()
				}
			}
		}
	}
	return m, nil
}

// answerAskUser hands the answer back to the tool.
func (m *model) answerAskUser(answer string, refused bool) {
	if m.askRequest == nil {
		return
	}
	request := m.askRequest
	m.askRequest = nil
	m.askUser = nil
	m.needsInput = false

	select {
	case request.respond <- askResult{answer: answer, refused: refused}:
	default:
		// The tool is gone: the run was canceled.
	}
}
