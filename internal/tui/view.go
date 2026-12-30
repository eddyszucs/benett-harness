// The layout and rendering of the interface: the header, the conversation
// area, the prompt and the overlays.

package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// planHeight is how many lines of the plan the modal shows.
//
// The modal takes most of the screen: the plan is what the user has to
// read before they answer, and a plan that is cut into a corner is a plan
// the user cannot decide about.
func (m *model) planHeight() int {
	height := m.height - 10
	if height < 3 {
		height = 3
	}
	return height
}

// scrollStep is how far one page of the conversation scrolls.
func (m *model) scrollStep() int {
	step := m.availableHeight() / 2
	if step < 1 {
		step = 1
	}
	return step
}

// scrollBy moves the conversation up or down.
func (m *model) scrollBy(delta int) {
	m.scroll += delta

	limit := m.lines - m.availableHeight()
	if limit < 0 {
		limit = 0
	}
	if m.scroll > limit {
		m.scroll = limit
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
}

// availableHeight is the number of rows the conversation may use.
func (m *model) availableHeight() int {
	available := m.height - m.input.height() - 1 - headerRows - separatorRows
	if available < 1 {
		available = 1
	}
	return available
}

// headerLine renders the pinned header: the name of the harness and its
// one-line description. It is cut to the terminal so a narrow screen never
// wraps it.
func (m *model) headerLine(width int) string {
	const brand = "benett"
	const tagline = " · terminal-first AI coding-agent harness"

	if width < 1 {
		width = 1
	}
	brandStyle := m.theme.accent.Bold(true)
	if width <= lipgloss.Width(brand) {
		return brandStyle.Render(truncateEnd(brand, width))
	}
	text := tagline
	if room := width - lipgloss.Width(brand); lipgloss.Width(text) > room {
		text = truncateEnd(text, room)
	}
	return brandStyle.Render(brand) + m.theme.dim.Render(text)
}

// welcomeLines centers the opening block in the available conversation
// area: the wordmark, the tagline and the key hint.
func (m *model) welcomeLines(width, available int) []string {
	if available < 1 {
		return nil
	}
	lines := []string{
		centreLine(m.theme.accent.Bold(true), "benett", width),
		centreLine(m.theme.dim, "terminal-first AI coding-agent harness", width),
		centreLine(m.theme.dim, "type below — ? lists keys and commands", width),
	}
	start := (available - len(lines)) / 2
	if start < 0 {
		start = 0
	}
	out := make([]string, available)
	for i, line := range lines {
		if start+i < available {
			out[start+i] = line
		}
	}
	return out
}

// centreLine cuts the text to width and pads its left so it sits in the
// middle of the columns. The screen background pads the right side.
func centreLine(style lipgloss.Style, text string, width int) string {
	if width < 1 {
		return ""
	}
	text = truncateEnd(text, width)
	pad := (width - lipgloss.Width(text)) / 2
	if pad < 1 {
		return style.Render(text)
	}
	return strings.Repeat(" ", pad) + style.Render(text)
}

// View renders the session.
func (m *model) View() string {
	width, height := m.width, m.height
	if width < 1 {
		width = defaultWidth
	}
	if height < 1 {
		height = defaultHeight
	}

	inputHeight := m.input.height()
	m.input.ta.SetHeight(inputHeight)

	inset := ""
	contentWidth := width
	if width >= 8 {
		inset = conversationInset
		contentWidth = width - len(conversationInset)
	}
	if contentWidth < 1 {
		contentWidth = 1
	}

	// The hint sits between the conversation and the prompt: the slash
	// command suggestion, the @-file completion list, or the preview line
	// of the attachments of the prompt.
	hint := m.promptHints(contentWidth)
	for i := range hint {
		hint[i] = inset + hint[i]
	}

	// The pinned header appears only once the conversation has begun; the
	// opening screen carries the wordmark instead.
	hasEntries := len(m.conv.entries) > 0

	// A modal owns the conversation area while it is open: the task panel
	// and its separator give their rows back to it.
	modalOpen := m.modalOpen()

	// The task list of the model sits above the prompt: the user watches
	// the steps of the work while it happens. It is inset like the
	// conversation, with a separator directly above it.
	var tasks []string
	if !modalOpen {
		tasks = m.todoPanel(contentWidth)
	}
	for i := range tasks {
		tasks[i] = inset + tasks[i]
	}
	var separator []string
	separatorRowsUsed := 0
	if hasEntries && len(tasks) > 0 {
		separator = []string{inset + dashedRule(m.theme, width-len(inset))}
		separatorRowsUsed = separatorRows
	}

	// The output of the custom status-line script sits between the task
	// panel and the prompt. It is nil until the script produced text.
	script := m.statusScriptLine(width)

	// The tab bar sits above the status bar. At a terminal too short to
	// hold the conversation, the prompt and the bar, the bar is dropped.
	tabs := m.tabBar(width)

	// The pinned header appears only once the conversation has begun; the
	// opening screen carries the wordmark instead.
	headerRowsUsed := 0
	blankAfterHeader := false
	var header []string
	if hasEntries {
		header = []string{inset + m.headerLine(contentWidth)}
		headerRowsUsed = headerRows + 1
		blankAfterHeader = true
	}

	// The rendered lines are cached across frames, running or not:
	// conversation.render itself now rebuilds only the entries that
	// changed, so a frame whose revision and spinner frame are
	// unchanged reuses the whole cache, and a changed frame pays
	// only for the active entry.
	spinFrame := m.spin.View()
	var lines []string
	if m.cacheReady && m.cacheWidth == width && m.cacheRevision == m.conv.revision &&
		(!m.running || m.cacheSpinner == spinFrame) {
		lines = m.cache
	} else {
		lines = m.conv.render(width, spinFrame)
		m.cache = lines
		m.cacheWidth = width
		m.cacheRevision = m.conv.revision
		m.cacheSpinner = spinFrame
		m.cacheReady = true
	}
	m.lines = len(lines)

	blankAfterHeader, tabs, script, tasks, separator, available :=
		degradeToFit(height, headerRowsUsed, separatorRowsUsed, inputHeight, hint, tasks, script, tabs, separator, blankAfterHeader)
	if hasEntries {
		lines = m.visibleLines(lines, available)
	} else {
		lines = m.welcomeLines(width, available)
	}

	boxWidth := width - 2
	if boxWidth < 1 {
		boxWidth = 1
	}
	if md := m.activeModal(); md != nil {
		lines = overlayInset(lines, md.box(m, boxWidth, available), inset)
	}

	out := make([]string, 0, height)
	if hasEntries {
		out = append(out, header...)
		if blankAfterHeader {
			out = append(out, "")
		}
	}
	out = append(out, lines...)
	out = append(out, hint...)
	if len(separator) > 0 {
		out = append(out, separator...)
	}
	if len(tasks) > 0 {
		out = append(out, tasks...)
	}
	out = append(out, script...)
	composer := m.inputLines(inputHeight)
	if inset != "" {
		for i := range composer {
			composer[i] = inset + composer[i]
		}
	}
	out = append(out, composer...)
	out = append(out, tabs...)
	// The status row keeps one column of slack at the right edge: the
	// terminal renderer can lose the last column of a row after a resize
	// on Windows, and without the slack it cuts the final character of
	// the right-aligned hint. The screen background fills the slack
	// column in the paint loop below.
	statusWidth := max(1, width-1)
	if width >= 8 {
		statusWidth = max(1, width-len(conversationInset)-1)
	}
	status := m.statusLine(statusWidth)
	if inset != "" {
		status = inset + status
	}
	out = append(out, status)

	return m.paintRows(out, width)
}

// paintRows carries the background of the screen up to the full
// width of the terminal on every row, including the padding rows
// of the conversation, and joins them.
func (m *model) paintRows(out []string, width int) string {
	for i, line := range out {
		out[i] = m.theme.screen.Width(width).Render(line)
	}
	return strings.Join(out, "\n")
}

// degradeToFit gives rows back, worst feature first, until the
// conversation fits the terminal height: the blank after the
// header, then the tab bar, the status script, and last the
// task panel with its separator.
func degradeToFit(height, headerRowsUsed, separatorRowsUsed, inputHeight int, hint, tasks, script, tabs, separator []string, blankAfterHeader bool) (bool, []string, []string, []string, []string, int) {
	availableNow := func() int {
		return height - headerRowsUsed - separatorRowsUsed - inputHeight - 1 -
			len(hint) - len(tasks) - len(script) - len(tabs)
	}
	available := availableNow()
	if available < 1 && blankAfterHeader {
		blankAfterHeader = false
		headerRowsUsed = headerRows
		available = availableNow()
	}
	if available < 1 {
		tabs = nil
		available = availableNow()
	}
	if available < 1 {
		script = nil
		available = availableNow()
	}
	if available < 1 {
		// A long task list must not push the view past the terminal:
		// the panel and its separator give their rows back last.
		tasks = nil
		separator = nil
		separatorRowsUsed = 0
		available = availableNow()
	}
	if available < 1 {
		available = 1
	}
	return blankAfterHeader, tabs, script, tasks, separator, available
}

// visibleLines returns the rows of the conversation that fit on the
// screen, honoring the scroll position.
func (m *model) visibleLines(lines []string, available int) []string {
	if len(lines) <= available {
		padded := make([]string, available)
		copy(padded, lines)
		return padded
	}

	end := len(lines) - m.scroll
	if end < 0 {
		end = 0
	}
	if end > len(lines) {
		end = len(lines)
	}

	start := end - available
	if start < 0 {
		start = 0
	}
	return lines[start:end]
}

// inputLines renders the prompt in exactly the rows it may use.
func (m *model) inputLines(height int) []string {
	lines := strings.Split(m.input.view(), "\n")
	if len(lines) > height {
		lines = lines[len(lines)-height:]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	// The viewport of the text area pads a short line with plain spaces,
	// which would fall back to the terminal background after the inner
	// style resets. Re-assert the screen background after every reset that
	// still has text or padding after it.
	bg := strings.TrimSuffix(m.theme.screen.Render(""), "\x1b[0m")
	for i, line := range lines {
		lines[i] = repairBackground(line, bg)
	}
	return lines
}

// repairBackground re-asserts the screen background after an inner reset
// that is followed by more content on the line.
func repairBackground(line, bg string) string {
	const reset = "\x1b[0m"
	if bg == "" || !strings.Contains(line, reset) {
		return line
	}
	var b strings.Builder
	rest := line
	for {
		idx := strings.Index(rest, reset)
		if idx < 0 {
			b.WriteString(rest)
			break
		}
		after := idx + len(reset)
		b.WriteString(rest[:after])
		rest = rest[after:]
		if rest == "" {
			break
		}
		b.WriteString(bg)
	}
	return b.String()
}

// overlay draws a box over the conversation with the standard content inset.
func overlay(bg, box []string) []string {
	return overlayInset(bg, box, conversationInset)
}

// overlayInset draws a box over the conversation with the given left inset:
// a terminal narrower than the inset guard uses none, so the box stays
// inside the terminal.
func overlayInset(bg, box []string, inset string) []string {
	if len(box) == 0 {
		return bg
	}

	out := make([]string, len(bg))
	copy(out, bg)

	// The box docks at the bottom of the conversation area, directly
	// above the composer zone: it never floats mid-void or splits a
	// paragraph in half.
	start := len(out) - len(box)
	if start < 0 {
		start = 0
	}
	for i, line := range box {
		idx := start + i
		if idx >= len(out) {
			break
		}
		out[idx] = inset + line
	}
	return out
}
