// The modal of the plan.
//
// The plan mode has to have a way out: the model writes a plan, the user
// reads it and decides, and the session continues with the writes.
//
// The plan is shown as it is. A summary of the plan is not the plan, and a
// user who decides about a summary decides about the wrong thing. The modal
// shows the text of the plan, scrolls through it, and says how much of it
// is below.

package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
)

// The plan request is a message of the event loop: the tool runs on the
// goroutine of the loop and the modal lives in the event loop.
type planRequestMsg struct {
	// plan is the text of the plan.
	plan string

	// respond carries the answer of the user back to the tool.
	respond chan bool
}

// PlanApprover asks the user about a plan.
//
// It is the TUI side of the plan tool: the tool knows nothing about the
// modal, and the modal knows nothing about the tool.
//
// The app builds one and gives it to both: the tool asks with it, and the
// interface answers with it.
type PlanApprover struct {
	mu   sync.RWMutex
	send func(tea.Msg)
}

// NewPlanApprover returns an approver that asks the user about a plan.
//
// The function that reaches the running program is installed when the
// program starts, because the program has to exist before anything can
// reach it.
func NewPlanApprover() *PlanApprover {
	return &PlanApprover{}
}

// setSend installs the function that reaches the running program.
func (a *PlanApprover) setSend(send func(tea.Msg)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.send = send
}

// ApprovePlan implements tools.PlanApprover.
//
// The plan is refused when the question cannot be asked or answered, so a
// canceled run never approves a plan.
func (a *PlanApprover) ApprovePlan(ctx context.Context, plan string) (bool, error) {
	a.mu.RLock()
	send := a.send
	a.mu.RUnlock()

	if send == nil {
		return false, fmt.Errorf("tui: no program running to ask about the plan")
	}

	// The channel is buffered, so the answer never blocks the key
	// handler, even when the run was canceled in the meantime.
	respond := make(chan bool, 1)

	// The send blocks until the program picks the question up, so it
	// runs on its own goroutine and the run stays cancellable.
	delivered := make(chan struct{})
	go func() {
		send(planRequestMsg{plan: plan, respond: respond})
		close(delivered)
	}()

	select {
	case <-delivered:
	case <-ctx.Done():
		return false, fmt.Errorf("tui: the plan was canceled: %w", ctx.Err())
	}

	select {
	case approved := <-respond:
		return approved, nil
	case <-ctx.Done():
		return false, fmt.Errorf("tui: the plan was canceled: %w", ctx.Err())
	}
}

// planState is what the modal shows.
type planState struct {
	// modalState is the scroll every modal shares.
	modalState

	// plan is the text of the plan.
	plan string

	// lines are the lines of the plan.
	lines []string

	// height is how many lines of the plan fit.
	height int
}

// handleKey implements modal.
func (p *planState) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handlePlanKey(msg)
}

// box implements modal.
func (p *planState) box(m *model, width, available int) []string {
	return m.planBoxFor(width, available)
}

// newPlanState builds the state of the modal for a plan.
func newPlanState(plan string, height int) *planState {
	lines := strings.Split(plan, "\n")

	// The text of the plan is shown as it is: the lines are not trimmed
	// and the empty ones are kept, because a plan is markdown and the
	// shape of it is part of what it says.
	return &planState{plan: plan, lines: lines, height: height}
}

// visible returns the lines of the plan that fit in the modal.
func (p *planState) visible() []string {
	if p.height < 1 {
		return nil
	}

	end := p.scroll + p.height
	if end > len(p.lines) {
		end = len(p.lines)
	}
	if p.scroll > end {
		return nil
	}
	return p.lines[p.scroll:end]
}

// scrollBy moves through the plan.
func (p *planState) scrollBy(delta int) {
	p.scroll += delta
	p.clampScroll(1, len(p.lines))
}

// atEnd reports whether the whole plan is on the screen.
func (p *planState) atEnd() bool {
	return p.scroll+p.height >= len(p.lines)
}

// planBox renders the modal of the plan.
//
// The plan is the content of the box, and the keys are below it: the user
// reads the plan and then answers.
func (m *model) planBox(width int) []string {
	return m.planBoxFor(width, m.availableHeight())
}

// planBoxFor renders the modal inside the available rows: the footer and
// the bottom border stay on screen while the plan rows are capped after
// wrapping at the content width.
func (m *model) planBoxFor(width, available int) []string {
	state := m.plan
	if state == nil {
		return nil
	}
	contentWidth := boxContentWidth(width)

	var body []string
	for _, line := range state.visible() {
		line = stripControlSequences(line)
		for _, wrapped := range wrapText(line, contentWidth) {
			body = append(body, renderInlineSpans(m.theme, m.theme.dim, wrapped))
		}
	}
	if !state.atEnd() {
		remaining := len(state.lines) - state.scroll - state.height
		if remaining < 0 {
			remaining = 0
		}
		body = append(body, m.theme.dim.Render(truncateEnd(fmt.Sprintf("… %d more lines", remaining), contentWidth)))
	}

	title := m.theme.boxTitle.Render(truncateEnd("Plan", contentWidth))
	var footer []string
	for _, line := range wrapFooterChoices("[y] approve   [n/esc] refuse   [up/down/pgup/pgdn] scroll", contentWidth) {
		footer = append(footer, m.footerStyle(line))
	}

	contentBudget := available - 2
	if contentBudget < 0 {
		contentBudget = 0
	}
	if len(footer) > contentBudget {
		// Keep the first rows: the approve key is the one that must never
		// vanish from a very short screen, and the rows are already in
		// priority order (approve, refuse, scroll hint).
		footer = footer[:contentBudget]
	}
	bodyBudget := contentBudget - len(footer)
	blank := false
	if bodyBudget >= 2 {
		blank = true
		bodyBudget--
	}
	withTitle := bodyBudget >= 2
	if withTitle {
		bodyBudget--
	}
	if len(body) > bodyBudget {
		switch {
		case bodyBudget <= 0:
			body = nil
		case bodyBudget == 1:
			body = body[:1]
		default:
			shortened := append([]string{}, body[:bodyBudget-1]...)
			shortened = append(shortened, m.theme.dim.Render(truncateEnd("… [plan shortened]", contentWidth)))
			body = shortened
		}
	}

	var content []string
	if withTitle {
		content = append(content, title)
	}
	content = append(content, body...)
	if blank {
		content = append(content, "")
	}
	if len(footer) > 0 {
		content = append(content, footer...)
	}
	return boxLines(m.theme.box, content, width)
}

// handlePlanKey answers the modal of the plan.
//
// The modal owns the keyboard while it is open: every key is an answer or
// a scroll, and escape refuses the plan instead of quitting.
func (m *model) handlePlanKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y":
		m.answerPlan(true)
	case "n", "esc":
		m.answerPlan(false)
	case "pgup":
		m.plan.scrollBy(-m.plan.height)
		return m, nil
	case "pgdown":
		m.plan.scrollBy(m.plan.height)
		return m, nil
	case "up":
		m.plan.scrollBy(-1)
		return m, nil
	case "down":
		m.plan.scrollBy(1)
		return m, nil
	default:
		return m, nil
	}
	return m, m.input.focus()
}

// answerPlan hands the answer of the user back to the tool.
func (m *model) answerPlan(approved bool) {
	if m.planRequest == nil {
		return
	}

	request := m.planRequest
	m.planRequest = nil
	m.plan = nil
	m.needsInput = false

	select {
	case request.respond <- approved:
	default:
		// The tool is gone: the run was canceled.
	}
}
