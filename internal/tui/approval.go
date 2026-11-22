package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// approvalRequestMsg asks the user to decide about a tool call.
//
// The run waits on the response channel, so the answer is delivered by the
// key handler of the modal.
type approvalRequestMsg struct {
	call    permission.ToolCall
	respond chan approvalResponse
}

// approvalResponse is the answer of the user.
type approvalResponse struct {
	allow bool
	scope permission.Scope
}

// approver asks the user through the running program.
//
// The agent loop runs on its own goroutine and has no access to the
// Bubble Tea event loop, so the question travels through the program.
type approver struct {
	mu   sync.RWMutex
	send func(tea.Msg)
}

// setSend installs the function that reaches the running program.
func (a *approver) setSend(send func(tea.Msg)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.send = send
}

// Approve implements permission.Approver.
//
// The call is refused when the question cannot be asked or answered, so a
// canceled run never approves anything.
func (a *approver) Approve(ctx context.Context, call permission.ToolCall) (bool, permission.Scope, error) {
	a.mu.RLock()
	send := a.send
	a.mu.RUnlock()

	if send == nil {
		return false, permission.ScopeOnce, fmt.Errorf("tui: no program running to ask about %s", call.Name)
	}

	// The channel is buffered, so the answer never blocks the key
	// handler, even when the run was canceled in the meantime.
	respond := make(chan approvalResponse, 1)

	// The send blocks until the program picks the question up, so it
	// runs on its own goroutine and the run stays cancellable.
	delivered := make(chan struct{})
	go func() {
		send(approvalRequestMsg{call: call, respond: respond})
		close(delivered)
	}()

	select {
	case <-delivered:
	case <-ctx.Done():
		return false, permission.ScopeOnce, fmt.Errorf("tui: approval for %s canceled: %w", call.Name, ctx.Err())
	}

	select {
	case resp := <-respond:
		return resp.allow, resp.scope, nil
	case <-ctx.Done():
		return false, permission.ScopeOnce, fmt.Errorf("tui: approval for %s canceled: %w", call.Name, ctx.Err())
	}
}

// answer sends the decision of the user back to the waiting run.
func (m *model) answerApproval(allow bool, scope permission.Scope) {
	if m.approval == nil {
		return
	}

	pending := m.approval
	m.approval = nil

	pending.respond <- approvalResponse{allow: allow, scope: scope}
}

// approvalBox renders the modal that asks the user about a tool call.
//
// The arguments are listed one per line: the decision is about what the
// tool is going to touch.
func (m *model) approvalBox(width int) []string {
	call := m.approval.call

	content := []string{
		m.theme.boxTitle.Render("Approval required"),
		m.theme.tool.Render(call.Name),
	}
	for _, line := range argLines(call.Args) {
		content = append(content, m.theme.dim.Render(line))
	}
	content = append(content, "")
	content = append(content,
		m.theme.accent.Render("[y] allow once")+"  "+m.theme.accent.Render("[s] allow for this session"))
	content = append(content,
		m.theme.accent.Render("[a] allow always")+"  "+m.theme.accent.Render("[n] deny"))

	return boxLines(m.theme.box, content, width)
}

// argLines renders the arguments of a tool call, one per line.
//
// The path and the command come first, because they are what the decision
// is really about; the rest is sorted so the modal does not jump around.
func argLines(args map[string]any) []string {
	if len(args) == 0 {
		return nil
	}

	preferred := []string{"path", "file_path", "file", "filename", "command", "cmd"}

	ordered := make([]string, 0, len(args))
	used := make(map[string]bool, len(args))
	for _, key := range preferred {
		if _, ok := args[key]; ok {
			ordered = append(ordered, key)
			used[key] = true
		}
	}

	rest := make([]string, 0, len(args))
	for key := range args {
		if !used[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	ordered = append(ordered, rest...)

	out := make([]string, 0, len(ordered))
	for _, key := range ordered {
		out = append(out, fmt.Sprintf("%s: %v", key, args[key]))
	}
	return out
}

// boxLines renders a bordered box around the given content.
//
// The box never grows wider than the terminal: the renderer cuts a line
// that is too wide, and a cut border looks like a broken window.
func boxLines(style lipgloss.Style, content []string, width int) []string {
	w := width - 4
	if w < 1 {
		w = 1
	}

	rendered := style.Width(w).Padding(0, 1).Render(strings.Join(content, "\n"))
	return strings.Split(rendered, "\n")
}
