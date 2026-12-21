package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// entryKind tells the renderer what a conversation entry holds.
type entryKind int

const (
	// entryUser is a message the human wrote.
	entryUser entryKind = iota
	// entryAssistant is a message the model produced.
	entryAssistant
	// entryTool is a tool call and its outcome.
	entryTool
	// entryError is a run that failed.
	entryError
	// entryNote is a remark of the session itself: something the harness
	// did, not something the model said.
	entryNote
	// entrySubagent is a subagent and its outcome.
	entrySubagent
	// entryThinking is a reasoning block of the model. It is shown only
	// while the thinking display of the tab is on.
	entryThinking
)

// toolState is the state of a tool call in the stream.
type toolState int

const (
	// toolRunning means the call was started but has no outcome yet.
	toolRunning toolState = iota
	// toolSucceeded means the call worked.
	toolSucceeded
	// toolFailed means the call returned an error.
	toolFailed
	// toolDenied means the user refused the call.
	toolDenied
)

// toolEntry is one tool call of the stream.
type toolEntry struct {
	id       string
	name     string
	summary  string
	state    toolState
	output   string
	expanded bool
}

// entry is one item of the conversation.
type entry struct {
	kind entryKind
	text string
	tool *toolEntry
	sub  *subagentEntry
}

// subagentEntry is one subagent of the stream.
//
// It holds the name of the agent, what it is doing right now and its
// outcome. The conversation of the subagent is not here: only its result
// reaches the parent, and that result is the output of the task call.
type subagentEntry struct {
	name     string
	activity string
	state    toolState
	usage    provider.Usage
	err      string
}

// conversation is the message stream of the session.
type conversation struct {
	entries  []entry
	theme    theme
	revision int

	// showThinking says whether reasoning blocks are rendered. It is the
	// display state of the tab and is checked at render time, so toggling
	// it affects entries that are already in the stream.
	showThinking bool
}

// touch marks the rendered view as stale.
func (c *conversation) touch() { c.revision++ }

// newConversation returns an empty stream.
func newConversation(th theme) *conversation {
	return &conversation{theme: th}
}

// addUser appends a message written by the human.
func (c *conversation) addUser(text string) {
	c.entries = append(c.entries, entry{kind: entryUser, text: text})
	c.touch()
}

// restore rebuilds the visible conversation from a transcript. Tool calls
// and results are paired by identifier; a half exchange is shown as a note
// rather than silently dropped.
func (c *conversation) restore(messages []provider.Message) {
	for _, message := range messages {
		switch message.Role {
		case provider.RoleUser:
			c.addUser(message.Text())
		case provider.RoleAssistant:
			c.appendAssistant(message.Text())
			for _, block := range message.Content {
				if block.Type == provider.BlockToolUse {
					c.startTool(block.ID, block.Name)
					c.completeTool(block.ID, block.Name, block.Input)
				}
			}
		case provider.RoleTool:
			for _, block := range message.Content {
				if block.Type == provider.BlockToolResult {
					c.finishTool(block.ToolUseID, "", block.Text, block.IsError)
				}
			}
		}
	}
}

// appendAssistant appends streamed text to the last assistant message.
//
// The model delivers its answer in fragments; they belong to one message,
// so they are rendered as one block.
func (c *conversation) appendAssistant(text string) {
	if text == "" {
		return
	}
	if last := len(c.entries) - 1; last >= 0 && c.entries[last].kind == entryAssistant {
		c.entries[last].text += text
		c.touch()
		return
	}
	c.entries = append(c.entries, entry{kind: entryAssistant, text: text})
	c.touch()
}

// startTool records a tool call the model just began.
func (c *conversation) startTool(id, name string) {
	c.entries = append(c.entries, entry{
		kind: entryTool,
		tool: &toolEntry{id: id, name: name, state: toolRunning},
	})
	c.touch()
}

// completeTool fills in the arguments of a tool call.
func (c *conversation) completeTool(id, name string, args map[string]any) {
	t := c.tool(id)
	if t == nil {
		c.startTool(id, name)
		t = c.tool(id)
	}
	if name != "" {
		t.name = name
	}
	t.summary = summarizeArgs(args)
	c.touch()
}

// finishTool records the outcome of a tool call.
func (c *conversation) finishTool(id, name, output string, isError bool) {
	t := c.tool(id)
	if t == nil {
		c.startTool(id, name)
		t = c.tool(id)
	}
	t.output = output

	switch {
	case !isError:
		t.state = toolSucceeded
	case strings.HasPrefix(strings.TrimSpace(output), "permission denied"):
		t.state = toolDenied
	default:
		t.state = toolFailed
	}
	c.touch()
}

// addError appends a failed run to the stream.
func (c *conversation) addError(err error) {
	if err == nil {
		return
	}
	c.entries = append(c.entries, entry{kind: entryError, text: err.Error()})
	c.touch()
}

// addThinking appends a reasoning block of the model.
//
// The text is kept whether or not the display is on: the toggle is a view
// switch and must show the blocks that already arrived.
func (c *conversation) addThinking(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	c.entries = append(c.entries, entry{kind: entryThinking, text: text})
	c.touch()
}

// addNote appends a remark of the session to the stream.
//
// A remark is not an answer: it says what the harness did, so the user
// knows why the conversation looks the way it does.
func (c *conversation) addNote(text string) {
	if text == "" {
		return
	}
	c.entries = append(c.entries, entry{kind: entryNote, text: text})
	c.touch()
}

// clear empties the stream.
func (c *conversation) clear() {
	c.entries = nil
	c.touch()
}

// startSubagent records a subagent that began to run.
func (c *conversation) startSubagent(name string) {
	c.entries = append(c.entries, entry{
		kind: entrySubagent,
		sub:  &subagentEntry{name: name, state: toolRunning},
	})
	c.touch()
}

// subagentActivity records what a running subagent is doing.
//
// The line shows the last thing the subagent did, so the user sees that it
// works without the conversation of the subagent filling the screen.
func (c *conversation) subagentActivity(name, activity string) {
	s := c.subagent(name)
	if s == nil {
		return
	}
	s.activity = activity
	c.touch()
}

// finishSubagent records that a subagent returned its result.
func (c *conversation) finishSubagent(name string, usage provider.Usage) {
	s := c.subagent(name)
	if s == nil {
		return
	}
	s.state = toolSucceeded
	s.usage = usage
	c.touch()
}

// failSubagent records that a subagent failed.
func (c *conversation) failSubagent(name string, err error) {
	s := c.subagent(name)
	if s == nil {
		return
	}
	s.state = toolFailed
	if err != nil {
		s.err = err.Error()
	}
	c.touch()
}

// subagent returns the entry of a subagent, matched by its name.
func (c *conversation) subagent(name string) *subagentEntry {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].kind == entrySubagent && c.entries[i].sub.name == name {
			return c.entries[i].sub
		}
	}
	return nil
}

// tool returns the entry of a tool call, matched by its identifier.
func (c *conversation) tool(id string) *toolEntry {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].kind == entryTool && c.entries[i].tool.id == id {
			return c.entries[i].tool
		}
	}
	return nil
}

// lastTool returns the most recent tool call of the stream.
func (c *conversation) lastTool() *toolEntry {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].kind == entryTool {
			return c.entries[i].tool
		}
	}
	return nil
}

// toggleLastOutput expands or collapses the output of the last tool call.
func (c *conversation) toggleLastOutput() {
	t := c.lastTool()
	if t == nil {
		return
	}
	t.expanded = !t.expanded
	c.touch()
}

// render turns the stream into lines of at most width columns.
//
// The spinner is the frame of the running indicator, so a tool call that
// is still working shows movement.
func (c *conversation) render(width int, spinner string) []string {
	if width < 1 {
		width = 1
	}

	var out []string
	for _, e := range c.entries {
		switch e.kind {
		case entryUser:
			out = append(out, c.renderUser(e.text, width)...)
		case entryAssistant:
			out = append(out, c.renderAssistant(e.text, width)...)
		case entryTool:
			out = append(out, c.renderTool(e.tool, width, spinner)...)
		case entryError:
			out = append(out, c.renderError(e.text, width)...)
		case entryNote:
			out = append(out, c.renderNote(e.text, width)...)
		case entrySubagent:
			out = append(out, c.renderSubagent(e.sub, width, spinner)...)
		case entryThinking:
			if c.showThinking {
				out = append(out, c.renderThinking(e.text, width)...)
			}
		}
	}
	return out
}

// renderUser renders a message of the human.
func (c *conversation) renderUser(text string, width int) []string {
	text = stripControlSequences(text)
	indent := strings.Repeat(" ", lipgloss.Width(symUser)+1)
	body := wrapText(text, width-lipgloss.Width(indent))

	out := make([]string, 0, len(body))
	for i, line := range body {
		if i == 0 {
			out = append(out, c.theme.user.Render(symUser+" "+line))
			continue
		}
		out = append(out, indent+line)
	}
	return out
}

// renderAssistant renders the answer of the model as plain text.
func (c *conversation) renderAssistant(text string, width int) []string {
	text = stripControlSequences(text)
	var out []string
	inCode := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			out = append(out, c.theme.dim.Render(truncateEnd(line, width)))
			continue
		}
		if inCode {
			// A code line is shown as written: wrapping it through the
			// prose wrapper would destroy its indentation.
			out = append(out, c.theme.assistant.Render(truncateEnd(line, width)))
			continue
		}
		for _, wrapped := range wrapText(line, width) {
			out = append(out, c.theme.assistant.Render(wrapped))
		}
	}
	return out
}

// renderError renders a failed run.
func (c *conversation) renderError(text string, width int) []string {
	text = stripControlSequences(text)
	indent := strings.Repeat(" ", lipgloss.Width(symFailure)+1)
	body := wrapText(text, width-lipgloss.Width(indent))

	out := make([]string, 0, len(body))
	for i, line := range body {
		if i == 0 {
			out = append(out, c.theme.errText.Render(symFailure+" "+line))
			continue
		}
		out = append(out, indent+line)
	}
	return out
}

// renderThinking renders a reasoning block of the model.
//
// The block is a remark of the assistant, not an answer: it is dim and
// carries the symbol of the secondary content, so a reader without color
// still tells it apart. A redacted block is a line of its own, because the
// placeholder already says "thinking".
func (c *conversation) renderThinking(text string, width int) []string {
	text = stripControlSequences(text)
	prefix := symPending + " "
	if text != agent.ThinkingRedacted {
		prefix += "thinking: "
	}
	indent := strings.Repeat(" ", lipgloss.Width(prefix))
	body := wrapText(text, max(1, width-lipgloss.Width(prefix)))

	out := make([]string, 0, len(body))
	for i, line := range body {
		if i == 0 {
			out = append(out, c.theme.dim.Render(prefix+line))
			continue
		}
		out = append(out, indent+line)
	}
	return out
}

// renderNote renders a remark of the session.
//
// The remark is dim: it is a remark, not part of the conversation.
func (c *conversation) renderNote(text string, width int) []string {
	text = stripControlSequences(text)
	indent := strings.Repeat(" ", lipgloss.Width(symPending)+1)
	body := wrapText(text, width-lipgloss.Width(indent))

	out := make([]string, 0, len(body))
	for i, line := range body {
		if i == 0 {
			out = append(out, c.theme.dim.Render(symPending+" "+line))
			continue
		}
		out = append(out, indent+line)
	}
	return out
}

// renderTool renders one tool call.
//
// The call stays on a single line: the symbol says whether it is running,
// it worked or it was refused, so the line reads without color. The
// output is collapsed behind a marker until the user asks for it.
func (c *conversation) renderTool(t *toolEntry, width int, spinner string) []string {
	if t == nil {
		return nil
	}

	symbol, style := symTool, c.theme.tool
	switch t.state {
	case toolSucceeded:
		symbol, style = symSuccess, c.theme.success
	case toolFailed, toolDenied:
		symbol, style = symFailure, c.theme.failure
	}

	name := stripControlSequences(t.name)
	if name == "" {
		name = "tool"
	}
	summary := stripControlSequences(t.summary)

	status := ""
	switch t.state {
	case toolRunning:
		status = c.theme.dim.Render(spinner + " running")
	case toolSucceeded:
		if n := countLines(t.output); n > 0 {
			status = c.theme.dim.Render(fmt.Sprintf("%s %d lines", symPending, n))
		}
	case toolFailed:
		status = c.theme.failure.Render("failed: " + firstLine(stripControlSequences(t.output)))
	case toolDenied:
		status = c.theme.failure.Render("denied")
	}

	// The name of the tool is cut to the room it has: a name of an MCP
	// tool is "server/tool" and it is longer than a narrow terminal, and
	// a line that does not fit takes the argument and the outcome with
	// it.
	head := symbol + " " + truncateMiddle(name, max(8, width-4))
	if summary != "" {
		// The summary gives up room first: the name and the outcome
		// matter more than the argument.
		budget := width - lipgloss.Width(head) - lipgloss.Width(status) - 4
		if budget >= 8 {
			head += "  " + truncateMiddle(summary, budget)
		}
	}

	line := style.Render(head)
	if status != "" {
		line += "  " + status
	}

	out := []string{line}
	if t.expanded && t.output != "" {
		out = append(out, c.renderOutput(t.output, width)...)
	}
	return out
}

// renderSubagent renders one subagent.
//
// The line says which agent runs and what it is doing right now. The
// conversation of the subagent is not here: only its result reaches the
// parent, and that result is the output of the task call.
func (c *conversation) renderSubagent(s *subagentEntry, width int, spinner string) []string {
	if s == nil {
		return nil
	}

	symbol, style := symTool, c.theme.tool
	switch s.state {
	case toolSucceeded:
		symbol, style = symSuccess, c.theme.success
	case toolFailed, toolDenied:
		symbol, style = symFailure, c.theme.failure
	}

	status := ""
	switch s.state {
	case toolRunning:
		status = c.theme.dim.Render(spinner + " running")
	case toolSucceeded:
		status = c.theme.dim.Render(fmt.Sprintf("%s %s in / %s out",
			symPending,
			formatContextWindow(s.usage.InputTokens),
			formatContextWindow(s.usage.OutputTokens)))
	case toolFailed:
		status = c.theme.failure.Render("failed: " + firstLine(stripControlSequences(s.err)))
	}

	head := symbol + " subagent " + stripControlSequences(s.name)
	if activity := stripControlSequences(s.activity); activity != "" {
		// The activity gives up room first: the name and the outcome
		// matter more than the last tool call.
		budget := width - lipgloss.Width(head) - lipgloss.Width(status) - 4
		if budget >= 8 {
			head += "  " + truncateMiddle(activity, budget)
		}
	}

	line := style.Render(head)
	if status != "" {
		line += "  " + status
	}
	return []string{line}
}

// escape is the byte that starts an escape sequence.
const escape = rune(0x1b)

// bel is the byte that ends an operating system command sequence.
const bel = rune(0x07)

// renderOutput renders the full output of a tool call.
func (c *conversation) renderOutput(output string, width int) []string {
	const maxOutputLines = 20

	// The output of a tool is the text of a third party: a server, a page,
	// a command. The escape sequences it carries would repaint the
	// terminal of the user, so they are taken out before the text is
	// shown.
	output = stripControlSequences(output)

	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	truncated := false
	if len(lines) > maxOutputLines {
		lines = lines[:maxOutputLines]
		truncated = true
	}

	out := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		out = append(out, "  "+truncateEnd(line, width-2))
	}
	if truncated {
		out = append(out, "  "+c.theme.dim.Render(symPending+" more output"))
	}
	return out
}

// summarizeArgs renders the arguments of a tool call in one short line.
//
// A path or a command is what the user has to judge, so it comes first;
// anything else follows.
func summarizeArgs(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}

	preferred := []string{"path", "file_path", "file", "filename", "command", "cmd"}

	values := make([]string, 0, len(args))
	used := make(map[string]bool, len(args))
	for _, key := range preferred {
		if v, ok := args[key]; ok {
			values = append(values, fmt.Sprintf("%v", v))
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
	for _, key := range rest {
		values = append(values, fmt.Sprintf("%s=%v", key, args[key]))
	}

	return strings.Join(values, " ")
}

// wrapText breaks text into lines of at most width columns.
//
// The indentation of a line is kept, because the answer of a model often
// contains code.
func wrapText(text string, width int) []string {
	if width < 1 {
		width = 1
	}

	var out []string
	for _, line := range strings.Split(text, "\n") {
		out = append(out, wrapLine(line, width)...)
	}
	return out
}

// wrapLine breaks one line into lines of at most width columns.
func wrapLine(line string, width int) []string {
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	body := strings.TrimLeft(line, " \t")
	if body == "" {
		return []string{line}
	}

	var out []string
	current := ""
	currentWidth := 0

	for _, word := range strings.Fields(body) {
		for _, part := range splitLongWord(word, width) {
			partWidth := lipgloss.Width(part)
			switch {
			case currentWidth == 0:
				current = indent + part
				currentWidth = lipgloss.Width(indent) + partWidth
			case currentWidth+1+partWidth > width:
				out = append(out, current)
				current = indent + part
				currentWidth = lipgloss.Width(indent) + partWidth
			default:
				current += " " + part
				currentWidth += 1 + partWidth
			}
		}
	}

	if current != "" || len(out) == 0 {
		out = append(out, current)
	}
	return out
}

// splitLongWord breaks a word that is longer than the line into pieces.
//
// The pieces are measured in columns: a CJK character is two columns wide,
// and splitting by rune count would leave a line the renderer has to cut.
func splitLongWord(word string, width int) []string {
	if width < 1 {
		return []string{word}
	}
	if lipgloss.Width(word) <= width {
		return []string{word}
	}

	var out []string
	runes := []rune(word)
	for lipgloss.Width(string(runes)) > width {
		head := cutToWidth(runes, width)
		if head == "" {
			// A single character that is wider than the budget: keep
			// it, or the text would be lost.
			out = append(out, string(runes))
			return out
		}
		out = append(out, head)
		runes = runes[len([]rune(head)):]
	}
	if len(runes) > 0 {
		out = append(out, string(runes))
	}
	return out
}

// truncateMiddle shortens a string to max columns, cutting out the middle.
//
// A path keeps its beginning and its end that way: the file name stays
// readable even when the directory is long.
//
// The budget is in columns, not in runes: a CJK character is two columns
// wide, and cutting by rune count would hand the renderer a line that is
// too wide, which it cuts at the right edge.
func truncateMiddle(s string, max int) string {
	if max < 1 {
		return ""
	}
	if lipgloss.Width(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}

	keep := max - 1
	head := keep / 2
	tail := keep - head

	runes := []rune(s)
	return cutToWidth(runes, head) + "…" + cutToWidthFromEnd(runes, tail)
}

// cutToWidth returns the beginning of the runes that fits in width columns.
func cutToWidth(runes []rune, width int) string {
	if width <= 0 {
		return ""
	}

	w := 0
	for i, r := range runes {
		rw := lipgloss.Width(string(r))
		if w+rw > width {
			return string(runes[:i])
		}
		w += rw
	}
	return string(runes)
}

// cutToWidthFromEnd returns the end of the runes that fits in width columns.
func cutToWidthFromEnd(runes []rune, width int) string {
	if width <= 0 {
		return ""
	}

	w := 0
	start := len(runes)
	for i := len(runes) - 1; i >= 0; i-- {
		rw := lipgloss.Width(string(runes[i]))
		if w+rw > width {
			break
		}
		w += rw
		start = i
	}
	return string(runes[start:])
}

// truncateEnd shortens a string to max columns, cutting off the tail.
func truncateEnd(s string, max int) string {
	if max < 1 {
		return ""
	}
	if lipgloss.Width(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return cutToWidth([]rune(s), max-1) + "…"
}

// countLines counts the lines of a text.
func countLines(s string) int {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// firstLine returns the first line of a text.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "\n"); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

// stripControlSequences takes the escape sequences out of a text.
//
// The text of a third party — the output of a server, the text of a page,
// the output of a command — reaches the terminal of the user, and an
// escape sequence can repaint it, hide a line or move the cursor. The
// sequences are removed before the text is shown.
func stripControlSequences(text string) string {
	// A raw C1 byte (0x9b, for example) is not valid UTF-8. Drop the
	// invalid bytes before turning the text into runes, or the decoder
	// would turn them into U+FFFD and the control byte would survive.
	text = strings.ToValidUTF8(text, "")
	var out strings.Builder
	out.Grow(len(text))

	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\n' || r == '\t' {
			out.WriteRune(r)
			continue
		}
		if r == '\r' {
			continue
		}
		if r != escape {
			// Other C0 and C1 controls are not text: they can move the
			// cursor, ring the bell or start a control sequence the
			// renderer does not understand.
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				continue
			}
			out.WriteRune(r)
			continue
		}

		// The sequence goes from the escape to the final byte of it.
		// A CSI sequence ends with a byte in 0x40..0x7e, an OSC one
		// ends with BEL or with ST, and a two-byte sequence is the
		// escape and the byte after it.
		i++
		if i >= len(runes) {
			break
		}

		switch runes[i] {
		case '[':
			// A CSI sequence ends with a byte in 0x40..0x7e.
			for i++; i < len(runes); i++ {
				if runes[i] >= 0x40 && runes[i] <= 0x7e {
					break
				}
			}
		case ']', 'P', '^', '_', 'X':
			// OSC, DCS, PM, APC and SOS end with BEL or ST.
			for i++; i < len(runes); i++ {
				if runes[i] == bel {
					break
				}
				if runes[i] == escape && i+1 < len(runes) && runes[i+1] == '\\' {
					i++
					break
				}
			}
		}
	}

	return out.String()
}
