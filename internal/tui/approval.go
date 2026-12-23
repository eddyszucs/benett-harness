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
//
// The answer is for the call on screen only: the next queued question of the
// tab takes the modal when one is waiting, so the user keeps deciding without
// the modal closing and reopening between calls.
func (m *model) answerApproval(allow bool, scope permission.Scope) {
	if m.approval == nil {
		return
	}

	pending := m.approval
	m.approval = nil
	m.approvalPreview = ""
	m.needsInput = false

	pending.respond <- approvalResponse{allow: allow, scope: scope}
	m.promoteApproval(m.tab)
}

// promoteApproval shows the next queued approval request of a tab, if any.
func (m *model) promoteApproval(t *tab) {
	if t == nil || t.approval != nil || len(t.approvals) == 0 {
		return
	}

	next := t.approvals[0]
	t.approvals = t.approvals[1:]
	t.approval = &next
	t.approvalPreview = previewFor(t, next.call)
	t.input.blur()
	if t != m.tab {
		t.needsInput = true
	}
}

// approvalBox renders the modal that asks the user about a tool call.
//
// The arguments are listed one per line: the decision is about what the
// tool is going to touch. A call that changes files also shows the change
// itself, so the decision is made on the diff and not on the arguments.
//
// The note of the call comes first: it is what a third party asked for, and
// the user decides with the reason in front of them.
func (m *model) approvalBox(width int) []string {
	call := m.approval.call

	content := []string{
		m.theme.boxTitle.Render("Approval required"),
		m.theme.tool.Render(call.Name),
	}
	for _, line := range argLines(call.Args) {
		content = append(content, m.theme.dim.Render(line))
	}

	// The deciding rule is shown where the decision lands: it is the
	// answer to "why is this asking?".
	if rule := strings.TrimSpace(stripControlSequences(call.Rule)); rule != "" {
		content = append(content, m.theme.dim.Render("rule: "+rule))
	}

	if note := strings.TrimSpace(stripControlSequences(call.Note)); note != "" {
		content = append(content, "")
		content = append(content, m.theme.failure.Render(note))
	}

	if preview := previewLines(m.approvalPreview, maxPreviewLines); len(preview) > 0 {
		content = append(content, "")
		for _, line := range preview {
			line = m.relativePreviewLine(line)
			content = append(content, m.previewLineStyle(line).Render(line))
		}
	}

	// The keys are part of the decision, so they must stay on screen. A
	// call with a large argument is shortened before the keys are added.
	limit := m.height - 8
	if limit < 3 {
		limit = 3
	}
	if len(content) > limit {
		content = append(content[:limit], m.theme.dim.Render("… [approval shortened]"))
	}

	content = append(content, "")
	content = append(content, m.footerStyle("[y] allow once  [s] allow for this session"))
	content = append(content, m.footerStyle("[a] allow always  [n] deny"))

	return boxLines(m.theme.box, content, width)
}

// relativePreviewLine shows the path of a unified-diff file header
// ("--- " or "+++ ") relative to the working directory, the same way the
// conversation summaries do. A path outside the working directory, or a
// non-path header such as /dev/null, stays as it was written.
func (m *model) relativePreviewLine(line string) string {
	for _, prefix := range []string{"--- ", "+++ "} {
		if strings.HasPrefix(line, prefix) {
			return prefix + relativePath(m.workDir, line[len(prefix):])
		}
	}
	return line
}

// previewLineStyle returns the style of one line of a preview diff: added
// lines in the success color, removed lines in the failure color, the
// hunk headers and file headers dim, context lines dim.
func (m *model) previewLineStyle(line string) lipgloss.Style {
	switch {
	case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		return m.theme.dim
	case strings.HasPrefix(line, "@@"):
		return m.theme.dim
	case strings.HasPrefix(line, "+"):
		return m.theme.success
	case strings.HasPrefix(line, "-"):
		return m.theme.failure
	default:
		return m.theme.dim
	}
}

// previewFor renders what the call would change in the session of a tab.
//
// A call that cannot be previewed shows no diff: the modal still lists the
// arguments, and the tool reports the problem itself when it runs.
func previewFor(t *tab, call permission.ToolCall) string {
	if t == nil || t.preview == nil {
		return ""
	}
	preview, err := t.preview(call)
	if err != nil {
		return ""
	}
	return preview
}

// maxPreviewLines is how many lines of the diff the modal shows.
const maxPreviewLines = 12

// previewLines returns the lines of a preview that fit in the modal.
//
// A preview is longer than a modal, so it is cut and the cut is announced:
// a diff that stops in the middle without saying so reads as the whole
// change.
func previewLines(preview string, limit int) []string {
	if strings.TrimSpace(preview) == "" {
		return nil
	}

	lines := strings.Split(strings.TrimRight(preview, "\n"), "\n")
	if len(lines) > limit {
		lines = append(lines[:limit:limit], fmt.Sprintf("… [%d more lines]", len(lines)-limit))
	}
	for i, line := range lines {
		lines[i] = stripControlSequences(line)
	}
	return lines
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
		out = append(out, fmt.Sprintf("%s: %s", stripControlSequences(key), argValue(key, args[key])))
	}
	return out
}

// argValue renders one approval argument without dumping a whole file or
// patch into the modal. The preview is the place for the change itself.
func argValue(key string, value any) string {
	if key == "content" || key == "patch" {
		text := fmt.Sprint(value)
		return fmt.Sprintf("<%d bytes; see the preview>", len(text))
	}
	text := stripControlSequences(fmt.Sprint(value))
	const maxArg = 240
	if len(text) > maxArg {
		text = truncateEnd(text, maxArg) + fmt.Sprintf(" [%d bytes]", len(text))
	}
	return text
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
