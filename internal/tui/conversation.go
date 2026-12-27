package tui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// conversationInset is the left gutter of every conversation line, so the
// stream lines up with the prompt and the task panel.
const conversationInset = "  "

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
	paths    []string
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

	// workDir is the working directory of the session. Tool summaries
	// show paths under it relative to it.
	workDir string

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
	t.summary = summarizeArgsIn(c.workDir, t.name, args)
	if t.name == "apply_patch" {
		// A patch can touch several files: all of them count towards the
		// files-changed aggregate, while the summary keeps the first path.
		for _, path := range patchPaths(scalarText(args, "patch")) {
			if shown := relativePath(c.workDir, path); shown != "" {
				t.paths = append(t.paths, shown)
			}
		}
	}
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

// blockKind groups the entry kinds into the blocks that the transcript
// rhythm separates with a blank row.
func blockKind(kind entryKind) string {
	switch kind {
	case entryUser:
		return "user"
	case entryAssistant, entryThinking:
		return "assistant"
	case entryTool, entrySubagent:
		return "tool"
	case entryError:
		return "error"
	case entryNote:
		return "note"
	default:
		return ""
	}
}

// proseWidth is the column budget of assistant prose: narrower than the
// full line so a long answer stays readable beside the terminal edge.
func proseWidth(total int) int {
	if total < 1 {
		total = 1
	}
	limit := total - 4
	if limit < 1 {
		limit = 1
	}
	cap := max(48, total*2/3)
	n := limit
	if cap < n {
		n = cap
	}
	cols := n - len(conversationInset)
	if cols < 1 {
		cols = 1
	}
	return cols
}

// render turns the stream into lines of at most width columns, inset two
// columns from the left edge.
//
// The spinner is the frame of the running indicator, so a tool call that
// is still working shows movement.
func (c *conversation) render(width int, spinner string) []string {
	if width < 1 {
		width = 1
	}
	inset := ""
	contentWidth := width
	if width >= 8 {
		inset = conversationInset
		contentWidth = width - len(conversationInset)
	}
	if contentWidth < 1 {
		contentWidth = 1
	}
	prose := proseWidth(width)

	var out []string
	// filesChanged tracks the distinct paths an edit tool succeeded on in
	// the current run of work. The count is flushed as one line before the
	// answer that closes the run, and at a turn boundary or the end.
	filesChanged := map[string]bool{}
	var filesChangedOrder []string
	addChanged := func(t *toolEntry) {
		if t == nil || t.state != toolSucceeded {
			return
		}
		switch t.name {
		case "write_file", "edit_file", "apply_patch":
		default:
			return
		}
		addPath := func(path string) {
			path = strings.TrimSpace(path)
			if path == "" || filesChanged[path] {
				return
			}
			filesChanged[path] = true
			filesChangedOrder = append(filesChangedOrder, path)
		}
		if t.name == "apply_patch" && len(t.paths) > 0 {
			for _, path := range t.paths {
				addPath(path)
			}
			return
		}
		addPath(t.summary)
	}
	flushChanged := func() {
		if len(filesChangedOrder) == 0 {
			return
		}
		out = append(out, c.renderFilesChanged(len(filesChangedOrder), contentWidth))
		filesChanged = map[string]bool{}
		filesChangedOrder = nil
	}
	// laterWork reports whether another tool or subagent follows the
	// entry before the next user turn (or the end of the stream). A
	// commentary line mid-turn is followed by more work, so the aggregate
	// waits for the prose that actually closes the run.
	laterWork := func(index int) bool {
		for j := index + 1; j < len(c.entries); j++ {
			switch c.entries[j].kind {
			case entryUser:
				return false
			case entryTool, entrySubagent:
				return true
			}
		}
		return false
	}

	prev := ""
	rendered := 0
	for i, e := range c.entries {
		if e.kind == entryThinking && !c.showThinking {
			continue
		}
		kind := blockKind(e.kind)
		switch e.kind {
		case entryUser:
			// A new request closes the previous unit of work: a count
			// still pending is shown before the request it belonged to.
			flushChanged()
			if rendered > 0 {
				out = append(out, "")
			}
			out = append(out, c.renderUser(e.text, contentWidth)...)
		case entryAssistant, entryThinking:
			if e.kind == entryAssistant && len(filesChangedOrder) > 0 && !laterWork(i) {
				flushChanged()
			}
			if prev == "tool" || prev == "error" || prev == "note" {
				out = append(out, "")
			}
			if e.kind == entryThinking {
				out = append(out, c.renderThinking(e.text, contentWidth)...)
			} else {
				out = append(out, c.renderAssistant(e.text, contentWidth, prose)...)
			}
		case entryTool:
			if prev == "user" || prev == "assistant" {
				out = append(out, "")
			}
			out = append(out, c.renderTool(e.tool, contentWidth, spinner)...)
			addChanged(e.tool)
		case entrySubagent:
			if prev == "user" || prev == "assistant" {
				out = append(out, "")
			}
			out = append(out, c.renderSubagent(e.sub, contentWidth, spinner)...)
		case entryError:
			if len(filesChangedOrder) > 0 && !laterWork(i) {
				flushChanged()
			}
			if prev != "" && prev != "error" {
				out = append(out, "")
			}
			out = append(out, c.renderError(e.text, contentWidth)...)
		case entryNote:
			if prev != "" && prev != "note" {
				out = append(out, "")
			}
			out = append(out, c.renderNote(e.text, contentWidth)...)
		}
		prev = kind
		rendered++
	}
	flushChanged()

	if inset != "" {
		for i := range out {
			out[i] = inset + out[i]
		}
	}
	// A line is never wider than the width it was rendered for: a prefix
	// or a name that cannot shrink below its minimum would otherwise wrap
	// or be cut by the renderer, losing text.
	clamp := lipgloss.NewStyle().MaxWidth(width)
	for i := range out {
		out[i] = clamp.Render(out[i])
	}
	return out
}

// renderFilesChanged renders the summary line of the files an edit tool
// changed, cut to the content width it is given.
func (c *conversation) renderFilesChanged(count, width int) string {
	noun := "files"
	if count == 1 {
		noun = "file"
	}
	prefix := symSuccess + " "
	if width < lipgloss.Width(prefix)+1 {
		return c.theme.success.Render(truncateEnd(symSuccess, width))
	}
	text := truncateEnd(fmt.Sprintf("%d %s changed", count, noun), width-lipgloss.Width(prefix))
	return c.theme.success.Render(symSuccess) + c.theme.text.Render(" "+text)
}

// renderUser renders a message of the human.
//
// The body wraps at the same prose measure as the assistant, so a long
// request stays readable beside the edge of the terminal and its
// continuation lines align under the text.
func (c *conversation) renderUser(text string, width int) []string {
	text = stripControlSequences(text)
	prefix := symUser + " user: "
	prefixWidth := lipgloss.Width(prefix)
	indent := strings.Repeat(" ", prefixWidth)
	measure := max(1, proseWidth(width+len(conversationInset))-prefixWidth)
	body := wrapText(text, measure)

	out := make([]string, 0, len(body))
	for i, line := range body {
		if i == 0 {
			out = append(out, c.theme.dim.Render(prefix)+c.theme.text.Render(line))
			continue
		}
		out = append(out, c.theme.text.Render(indent+line))
	}
	return out
}

// renderAssistant renders the answer of the model.
func (c *conversation) renderAssistant(text string, width, proseWidth int) []string {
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
		if isHorizontalRule(trimmed) {
			out = append(out, dashedRule(c.theme, width))
			continue
		}
		if heading, ok := markdownHeading(trimmed); ok {
			for _, wrapped := range wrapText(heading, proseWidth) {
				out = append(out, c.theme.accent.Bold(true).Render(wrapped))
			}
			continue
		}
		for _, wrapped := range wrapText(line, proseWidth) {
			out = append(out, c.renderInline(wrapped))
		}
	}
	return out
}

// renderInline renders one line of prose with its inline code spans in the
// code color and its bold spans in bold, with the markers removed. An
// unmatched backtick or bold marker stays literal.
func (c *conversation) renderInline(line string) string {
	return renderInlineSpans(c.theme, c.theme.assistant, line)
}

// renderInlineSpans styles one line with its inline code spans in the code
// color, its bold spans in bold, and the markers removed, the rest in base.
// An unmatched backtick or bold marker stays literal.
func renderInlineSpans(th theme, base lipgloss.Style, line string) string {
	if line == "" {
		return base.Render("")
	}
	var b strings.Builder
	rest := line
	for len(rest) > 0 {
		code := strings.IndexByte(rest, '`')
		bold := strings.Index(rest, "**")
		if code < 0 && bold < 0 {
			b.WriteString(base.Render(rest))
			break
		}
		if bold < 0 || (code >= 0 && code < bold) {
			if code > 0 {
				b.WriteString(base.Render(rest[:code]))
			}
			after := rest[code+1:]
			end := strings.IndexByte(after, '`')
			if end < 0 {
				b.WriteString(base.Render(rest[code:]))
				break
			}
			b.WriteString(th.code.Render(after[:end]))
			rest = after[end+1:]
			continue
		}
		if bold > 0 {
			b.WriteString(base.Render(rest[:bold]))
		}
		after := rest[bold+2:]
		end := strings.Index(after, "**")
		if end < 0 {
			b.WriteString(base.Render(rest[bold:]))
			break
		}
		inner := after[:end]
		if inner == "" {
			// "****" carries no emphatic text: it stays literal.
			b.WriteString(base.Render("****"))
			rest = after[end+2:]
			continue
		}
		b.WriteString(th.bold.Render(inner))
		rest = after[end+2:]
	}
	return b.String()
}

// isHorizontalRule reports whether a trimmed line is a markdown rule.
func isHorizontalRule(trimmed string) bool {
	if len(trimmed) < 3 {
		return false
	}
	first := trimmed[0]
	if first != '-' && first != '*' && first != '_' {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != first {
			return false
		}
	}
	return true
}

// markdownHeading strips the leading hashes of a markdown heading and
// reports whether the line was one.
func markdownHeading(trimmed string) (string, bool) {
	if !strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	rest := strings.TrimLeft(trimmed, "#")
	if rest != "" && !strings.HasPrefix(rest, " ") && !strings.HasPrefix(rest, "\t") {
		// A hashtag is not a heading.
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// dashedRule renders the horizontal rule that separates the conversation
// from the prompt zone: half the width of the line, at least 24 columns
// and never wider than the line.
func dashedRule(th theme, width int) string {
	if width < 1 {
		width = 1
	}
	n := width / 2
	if n < 24 {
		n = 24
	}
	if n > width {
		n = width
	}
	return th.dim.Faint(true).Render(strings.Repeat("┄", n))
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
		out = append(out, c.theme.errText.Render(indent+line))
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
		out = append(out, c.theme.dim.Render(indent+line))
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
		out = append(out, c.theme.dim.Render(indent+line))
	}
	return out
}

// renderTool renders one tool call.
//
// The call stays on a single line: "· benett <tool> <args>", with the
// outcome as a suffix when the call is still running or failed. The
// output is collapsed until the user asks for it.
func (c *conversation) renderTool(t *toolEntry, width int, spinner string) []string {
	if t == nil {
		return nil
	}

	name := stripControlSequences(t.name)
	if name == "" {
		name = "tool"
	}
	summary := stripControlSequences(t.summary)

	nameStyle := c.theme.text
	if t.state == toolFailed || t.state == toolDenied {
		// The name carries the failure when the tool line is read without
		// the suffix.
		nameStyle = c.theme.failure
	}

	var status string
	switch t.state {
	case toolRunning:
		frame := strings.TrimSpace(stripControlSequences(spinner))
		if frame == "" {
			status = "running"
		} else {
			status = frame + " running"
		}
	case toolFailed:
		status = "failed: " + firstLine(stripControlSequences(t.output))
	case toolDenied:
		status = "denied"
	}
	statusWidth := 0
	if status != "" {
		statusWidth = 2 + lipgloss.Width(status)
	}

	// The plain widths drive the layout: the styled prefix is assembled
	// after the cuts are chosen.
	const bullet = "·"
	const brand = "benett"
	prefixWidth := lipgloss.Width(bullet) + 1 + lipgloss.Width(brand) + 1

	// The name of the tool is cut to the room it has: a name of an MCP
	// tool is "server/tool" and it is longer than a narrow terminal, and
	// a line that does not fit takes the argument and the outcome with
	// it.
	nameText := truncateMiddle(name, max(8, width-prefixWidth-statusWidth))

	// A suffix that cannot fit beside the name is cut rather than allowed
	// to wrap the line.
	if status != "" {
		room := width - prefixWidth - lipgloss.Width(nameText) - 2
		if room <= 0 {
			status = ""
		} else if lipgloss.Width(status) > room {
			status = truncateEnd(status, room)
		}
		statusWidth = 0
		if status != "" {
			statusWidth = 2 + lipgloss.Width(status)
		}
	}

	gap := c.theme.screen.Render(" ")
	var head strings.Builder
	head.WriteString(c.theme.dim.Render(bullet))
	head.WriteString(gap)
	head.WriteString(c.theme.accent.Bold(true).Render(brand))
	head.WriteString(gap)
	head.WriteString(nameStyle.Render(nameText))

	if summary != "" {
		// The summary gives up room first: the name and the outcome
		// matter more than the argument.
		budget := width - prefixWidth - lipgloss.Width(nameText) - statusWidth - 1
		if budget >= 8 {
			plain := summary
			if strings.ContainsAny(plain, " \t") {
				plain = truncateEnd(plain, budget)
			} else {
				plain = truncateMiddle(plain, budget)
			}
			head.WriteString(gap)
			head.WriteString(c.renderArgs(plain))
		}
	}

	line := head.String()
	if status != "" {
		style := c.theme.dim
		if t.state == toolFailed || t.state == toolDenied {
			style = c.theme.failure
		}
		line += c.theme.screen.Render("  ") + style.Render(status)
	}

	out := []string{line}
	if t.expanded && t.output != "" {
		out = append(out, c.renderOutput(t.output, width)...)
	}
	return out
}

// renderArgs renders the argument summary of a tool call: muted text,
// except a double-quoted span, which keeps its quotes and takes the quote
// color.
func (c *conversation) renderArgs(text string) string {
	var b strings.Builder
	rest := text
	for len(rest) > 0 {
		start := strings.IndexByte(rest, '"')
		if start < 0 {
			b.WriteString(c.theme.dim.Render(rest))
			break
		}
		if start > 0 {
			b.WriteString(c.theme.dim.Render(rest[:start]))
		}
		after := rest[start+1:]
		end := strings.IndexByte(after, '"')
		if end < 0 {
			b.WriteString(c.theme.dim.Render(rest[start:]))
			break
		}
		b.WriteString(c.theme.quote.Render(rest[start : start+end+2]))
		rest = after[end+1:]
	}
	return b.String()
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
		frame := strings.TrimSpace(stripControlSequences(spinner))
		if frame == "" {
			status = c.theme.dim.Render("running")
		} else {
			status = c.theme.dim.Render(frame + " running")
		}
	case toolSucceeded:
		status = c.theme.dim.Render(fmt.Sprintf("%s %s in / %s out",
			symPending,
			formatContextWindow(s.usage.TotalInputTokens()),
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
		line += c.theme.screen.Render("  ") + status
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
		out = append(out, c.theme.screen.Render("  "+truncateEnd(line, width-2)))
	}
	if truncated {
		out = append(out, c.theme.screen.Render("  ")+c.theme.dim.Render(symPending+" more output"))
	}
	return out
}

// summarizeArgs returns the one primary display value of a tool call's
// arguments.
//
// The line of a tool call shows what the call is about, not the whole
// argument object: a patch, a file body or a prompt would flood the
// conversation.
func summarizeArgs(name string, args map[string]any) string {
	return summarizeArgsIn("", name, args)
}

// summarizeArgsIn is summarizeArgs with the working directory of the
// session: paths under it are shown relative to it.
func summarizeArgsIn(workDir, name string, args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	rel := func(path string) string { return relativePath(workDir, path) }

	switch name {
	case "read_file", "write_file", "edit_file":
		return rel(scalarText(args, "path"))
	case "read_files":
		paths := scalarList(args, "paths", "files")
		for i, path := range paths {
			paths[i] = rel(path)
		}
		return strings.Join(paths, ", ")
	case "apply_patch":
		return rel(firstPatchPath(scalarText(args, "patch")))
	case "grep":
		summary := `"` + scalarText(args, "pattern") + `"`
		if path := scalarText(args, "path"); path != "" && path != "." {
			if shown := rel(path); shown != "" && shown != "." {
				summary += " in " + shown
			}
		}
		return summary
	case "glob":
		return rel(scalarText(args, "pattern"))
	case "ls":
		if path := scalarText(args, "path"); path != "." {
			if shown := rel(path); shown != "." {
				return shown
			}
			return ""
		}
		return ""
	case "shell":
		return strings.Join(strings.Fields(scalarText(args, "command")), " ")
	case "web_fetch":
		return scalarText(args, "url")
	case "web_search":
		return `"` + scalarText(args, "query") + `"`
	case "todo":
		return plural(todoItemCount(args), "task")
	case "task", "agent_spawn":
		if desc := scalarText(args, "description"); desc != "" {
			return desc
		}
		if sub := scalarText(args, "subagent_type"); sub != "" {
			return sub
		}
		return scalarText(args, "name")
	case "memory_read", "memory_write":
		return scalarText(args, "section")
	case "plan", "factory_step", "factory_show", "factory_brief":
		return scalarText(args, "name")
	}

	preferred := []string{"path", "file_path", "file", "filename", "command", "cmd", "url", "pattern", "query"}
	for _, key := range preferred {
		if isDumpArg(key) {
			continue
		}
		if value, ok := args[key]; ok {
			if text, ok := scalarArg(value); ok {
				return text
			}
		}
	}

	keys := make([]string, 0, len(args))
	for key := range args {
		if !isDumpArg(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		if text, ok := scalarArg(args[key]); ok {
			return text
		}
	}
	return ""
}

// relativePath shows a path under the working directory relative to it,
// with forward slashes. A relative path, or a path outside the directory,
// stays as it was written.
func relativePath(workDir, path string) string {
	if workDir == "" || path == "" || !filepath.IsAbs(path) {
		return path
	}
	rel, err := filepath.Rel(workDir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.ToSlash(rel)
}

// isDumpArg reports whether an argument holds a body that must never be
// shown in the one-line form of a tool call.
func isDumpArg(key string) bool {
	switch key {
	case "content", "patch", "prompt", "todos":
		return true
	default:
		return false
	}
}

// scalarArg renders one scalar argument. Maps, slices and nil are not
// scalars.
func scalarArg(value any) (string, bool) {
	switch v := value.(type) {
	case nil:
		return "", false
	case string:
		return v, true
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprintf("%v", v), true
	default:
		return "", false
	}
}

// scalarText returns the scalar argument of a key, or "".
func scalarText(args map[string]any, key string) string {
	text, _ := scalarArg(args[key])
	return text
}

// scalarList returns the items of the first list argument under keys,
// each rendered as a scalar.
func scalarList(args map[string]any, keys ...string) []string {
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		switch items := value.(type) {
		case []any:
			out := make([]string, 0, len(items))
			for _, item := range items {
				if text, ok := scalarArg(item); ok {
					out = append(out, text)
				}
			}
			return out
		case []string:
			return append([]string(nil), items...)
		case string:
			if items != "" {
				return []string{items}
			}
		}
	}
	return nil
}

// todoItemCount returns the length of the todo list argument.
func todoItemCount(args map[string]any) int {
	switch items := args["todos"].(type) {
	case []any:
		return len(items)
	case []map[string]any:
		return len(items)
	case []string:
		return len(items)
	default:
		return 0
	}
}

// firstPatchPath returns the first file path of a patch: a "File:" header
// wins, then a unified diff "+++ b/" or "--- a/" line.
func firstPatchPath(patch string) string {
	fallback := ""
	for _, line := range strings.Split(patch, "\n") {
		if idx := strings.Index(line, "File:"); idx >= 0 {
			if path := strings.TrimSpace(line[idx+len("File:"):]); path != "" {
				return path
			}
		}
		if fallback == "" {
			for _, marker := range []string{"+++ b/", "--- a/"} {
				if idx := strings.Index(line, marker); idx >= 0 {
					fields := strings.Fields(line[idx+len(marker):])
					if len(fields) > 0 {
						fallback = fields[0]
					}
				}
			}
		}
	}
	return fallback
}

// patchPaths returns every file path named by the headers of a patch: the
// "File:" headers win, then the unified diff "+++ b/" and "--- a/" lines.
// The paths are deduplicated in the order they first appear.
func patchPaths(patch string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		out = append(out, path)
	}
	for _, line := range strings.Split(patch, "\n") {
		if idx := strings.Index(line, "File:"); idx >= 0 {
			add(line[idx+len("File:"):])
			continue
		}
		for _, marker := range []string{"+++ b/", "--- a/"} {
			if idx := strings.Index(line, marker); idx >= 0 {
				fields := strings.Fields(line[idx+len(marker):])
				if len(fields) > 0 {
					add(fields[0])
				}
			}
		}
	}
	return out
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
//
// The indent is kept on every produced line, so a word is split against
// the columns the indent leaves: indenting a line never makes it wider
// than its budget.
func wrapLine(line string, width int) []string {
	if width < 1 {
		width = 1
	}
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	body := strings.TrimLeft(line, " \t")
	indentWidth := lipgloss.Width(indent)
	if body == "" {
		if lipgloss.Width(line) > width {
			return []string{cutToWidth([]rune(line), width)}
		}
		return []string{line}
	}
	if indentWidth >= width {
		// The indent alone would fill the line: cut it so the text keeps
		// at least one column.
		indent = cutToWidth([]rune(indent), width-1)
		indentWidth = lipgloss.Width(indent)
	}
	wordWidth := width - indentWidth
	if wordWidth < 1 {
		wordWidth = 1
	}

	// startLine places the first piece of a line after the indent. A wide
	// rune can leave too little room for the indent, so the indent is
	// trimmed for that line: a line never exceeds the width.
	startLine := func(part string, partWidth int) (string, int) {
		if indentWidth+partWidth <= width {
			return indent + part, indentWidth + partWidth
		}
		trimmed := cutToWidth([]rune(indent), width-partWidth)
		return trimmed + part, lipgloss.Width(trimmed) + partWidth
	}

	var out []string
	current := ""
	currentWidth := 0

	for _, word := range strings.Fields(body) {
		for _, part := range splitLongWord(word, wordWidth) {
			partWidth := lipgloss.Width(part)
			switch {
			case currentWidth == 0:
				current, currentWidth = startLine(part, partWidth)
			case currentWidth+1+partWidth > width:
				out = append(out, current)
				current, currentWidth = startLine(part, partWidth)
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
			// A single character that is wider than the budget: emit it
			// alone and continue, so the rest of the word still fits its
			// own lines and the loop makes progress.
			out = append(out, string(runes[:1]))
			runes = runes[1:]
			continue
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
