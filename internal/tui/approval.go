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

// handleKey implements modal.
func (a *approvalRequestMsg) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handleApprovalKey(msg)
}

// box implements modal.
func (a *approvalRequestMsg) box(m *model, width, available int) []string {
	return m.approvalBoxFor(width, available)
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
	return m.approvalBoxFor(width, m.availableHeight())
}

// approvalBoxFor renders the modal inside the available rows: the footer
// and the bottom border stay on screen while the body is shortened. Every
// line is wrapped at the content width before the rows are budgeted, so a
// logical line cannot wrap into rows the budget did not count.
func (m *model) approvalBoxFor(width, available int) []string {
	call := m.approval.call
	contentWidth := boxContentWidth(width)

	body := []string{m.theme.boxTitle.Render(truncateEnd("Approval required", contentWidth))}
	addLines := func(text string, style lipgloss.Style) {
		for _, line := range wrapText(text, contentWidth) {
			body = append(body, style.Render(line))
		}
	}

	// The name is stripped and collapsed like every other third-party
	// text in the modal: a server names its tools, and a name with
	// escape sequences or a newline must not repaint the modal or
	// print a second, fake tool line.
	addLines(strings.Join(strings.Fields(stripControlSequences(call.Name)), " "), m.theme.tool)
	for _, line := range argLines(call.Args) {
		addLines(line, m.theme.dim)
	}

	// The deciding rule is shown where the decision lands: it is the
	// answer to "why is this asking?".
	if rule := strings.TrimSpace(stripControlSequences(call.Rule)); rule != "" {
		addLines("rule: "+rule, m.theme.dim)
	}

	if note := strings.TrimSpace(stripControlSequences(call.Note)); note != "" {
		body = append(body, "")
		addLines(note, m.theme.failure)
	}

	if preview := previewLines(m.approvalPreview, maxPreviewLines); len(preview) > 0 {
		body = append(body, "")
		for _, line := range preview {
			line = m.relativePreviewLine(line)
			style := m.previewLineStyle(line)
			for _, wrapped := range wrapText(line, contentWidth) {
				body = append(body, style.Render(wrapped))
			}
		}
	}

	// The keys are part of the decision, so they must stay on screen. The
	// footer is wrapped into the content width and its rows are reserved
	// before the body gets rows.
	footer := m.approvalFooter(contentWidth)
	contentBudget := available - 2
	if contentBudget < 0 {
		contentBudget = 0
	}
	if len(footer) > contentBudget {
		// Keep the last rows: the deny key is the one that must never
		// vanish from a very short screen.
		footer = footer[len(footer)-contentBudget:]
	}
	bodyBudget := contentBudget - len(footer)
	withBlank := false
	if bodyBudget >= 2 && len(body) > 0 {
		withBlank = true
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
			shortened = append(shortened, m.theme.dim.Render(truncateEnd("… [approval shortened]", contentWidth)))
			body = shortened
		}
	}

	content := append([]string{}, body...)
	if withBlank {
		content = append(content, "")
	}
	content = append(content, footer...)
	return boxLines(m.theme.box, content, width)
}

// approvalFooter wraps the keys of the modal into lines no wider than
// contentWidth, keeping every key with its label.
func (m *model) approvalFooter(contentWidth int) []string {
	groups := []string{
		"[y] allow once  [s] allow for this session",
		"[a] allow always  [n] deny (this session)",
	}
	var out []string
	for _, group := range groups {
		for _, line := range wrapFooterChoices(group, contentWidth) {
			out = append(out, m.footerStyle(line))
		}
	}
	return out
}

// wrapFooterChoices packs the double-space separated choices of a footer
// line into rows of at most width columns. A single choice longer than a
// row is cut with an ellipsis rather than splitting its key from its label.
func wrapFooterChoices(line string, width int) []string {
	if width < 1 {
		width = 1
	}
	if lipgloss.Width(line) <= width {
		return []string{line}
	}
	var rows []string
	current := ""
	for _, choice := range strings.Split(line, "  ") {
		choice = truncateEnd(choice, width)
		candidate := choice
		if current != "" {
			candidate = current + "  " + choice
		}
		if lipgloss.Width(candidate) <= width {
			current = candidate
			continue
		}
		if current != "" {
			rows = append(rows, current)
		}
		current = choice
	}
	if current != "" {
		rows = append(rows, current)
	}
	if len(rows) == 0 {
		return []string{""}
	}
	return rows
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

// boxContentWidth is the width of the content inside a boxLines box: the
// outer width minus the two border columns and the one-column padding on
// each side. A line wider than this wraps onto a second row.
func boxContentWidth(width int) int {
	w := width - 6
	if w < 1 {
		w = 1
	}
	return w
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
