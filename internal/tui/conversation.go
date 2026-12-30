package tui

// The conversation stream: the entry store and its renderer.
//
// This file stays above the 800-line target on purpose (2026-12-28):
// the store mutations and the renderers that read them are one
// cohesive concern — every entry kind's shape is defined by the
// fields its renderer reads, and splitting store from renderer
// would put a seam through every entry type. The separable
// concerns already live elsewhere: text primitives and inline
// markdown in text.go, tool-call argument summaries in
// toolsummary.go. Per-entry rendering is cached (entryLines), so a
// frame rebuilds only the entries that changed.

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/patchparse"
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

	// stream accumulates the text of an assistant entry while it is
	// still streaming, so appending a delta is O(delta) instead of
	// copying the whole answer so far. It is a pointer because
	// entries are copied when the slice grows. finalizeStreaming
	// folds it into text when the next entry begins.
	stream *strings.Builder

	// gen counts the mutations of this entry; the render cache
	// (entryLines) keys on it, so a finished entry renders once and
	// only the entry being streamed or updated re-renders.
	gen int

	// The cached rendering of this entry and the conditions it was
	// rendered under. spinner only distinguishes running entries.
	cacheValid    bool
	cacheLines    []string
	cacheGen      int
	cacheWidth    int
	cacheProse    int
	cacheSpinner  string
	cacheThinking bool
}

// assistantText returns the text of an assistant entry as it stands:
// the committed text plus whatever is still streaming in.
func (e *entry) assistantText() string {
	if e.stream != nil && e.stream.Len() > 0 {
		return e.text + e.stream.String()
	}
	return e.text
}

// finalizeStreaming folds the streaming text of the last entry (when
// it is an assistant entry still receiving deltas) into its text.
// Every method that appends a different kind of entry calls it
// first, so a streamed entry's builder never outlives its turn in
// the stream.
func (c *conversation) finalizeStreaming() {
	if n := len(c.entries); n > 0 {
		if e := &c.entries[n-1]; e.kind == entryAssistant && e.stream != nil {
			e.text += e.stream.String()
			e.stream = nil
			e.gen++
		}
	}
}

// invalidateRenderCache drops every entry's cached rendering. A
// theme switch changes what every line looks like without touching
// any entry, so the per-entry cache cannot survive it.
func (c *conversation) invalidateRenderCache() {
	for i := range c.entries {
		c.entries[i].cacheValid = false
	}
	c.touch()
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

	// isEditTool and isPatchTool classify a tool for the
	// files-changed aggregate, from the declarations of the
	// session's tools (wired by the composition root). Nil means
	// no tool counts as an edit or patch tool.
	isEditTool  func(name string) bool
	isPatchTool func(name string) bool
}

// isEdit reports whether the named tool changes files, by the
// declaration the composition root wired in. Without a wiring no
// tool is an edit tool: the conversation never guesses by name.
func (c *conversation) isEdit(name string) bool {
	if c != nil && c.isEditTool != nil {
		return c.isEditTool(name)
	}
	return false
}

// isPatch reports whether the named tool's patch argument names the
// files it touches, by the same wiring.
func (c *conversation) isPatch(name string) bool {
	if c != nil && c.isPatchTool != nil {
		return c.isPatchTool(name)
	}
	return false
}

// touch marks the rendered view as stale.
func (c *conversation) touch() { c.revision++ }

// newConversation returns an empty stream.
func newConversation(th theme) *conversation {
	return &conversation{theme: th}
}

// addUser appends a message written by the human.
func (c *conversation) addUser(text string) {
	c.finalizeStreaming()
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
// so they are rendered as one block. The fragments accumulate in the
// entry's builder (see entry.stream); the renderer reads the
// committed text plus the builder.
func (c *conversation) appendAssistant(text string) {
	if text == "" {
		return
	}
	if last := len(c.entries) - 1; last >= 0 && c.entries[last].kind == entryAssistant {
		e := &c.entries[last]
		if e.stream == nil {
			e.stream = &strings.Builder{}
		}
		e.stream.WriteString(text)
		e.gen++
		c.touch()
		return
	}
	builder := &strings.Builder{}
	builder.WriteString(text)
	c.entries = append(c.entries, entry{kind: entryAssistant, stream: builder})
	c.touch()
}

// startTool records a tool call the model just began.
func (c *conversation) startTool(id, name string) {
	c.finalizeStreaming()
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
	c.bumpToolGen(id)
	if c.isPatch(t.name) {
		// A patch can touch several files: all of them count towards the
		// files-changed aggregate, while the summary keeps the first path.
		for _, path := range patchparse.Paths(scalarText(args, "patch")) {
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
	c.bumpToolGen(id)
	c.touch()
}

// addError appends a failed run to the stream.
func (c *conversation) addError(err error) {
	if err == nil {
		return
	}
	c.finalizeStreaming()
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
	c.finalizeStreaming()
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
	c.finalizeStreaming()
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
	c.finalizeStreaming()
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
	c.bumpSubagentGen(name)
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
	c.bumpSubagentGen(name)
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
	c.bumpSubagentGen(name)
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
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].kind == entryTool && c.entries[i].tool == t {
			c.entries[i].gen++
			break
		}
	}
	c.touch()
}

// bumpToolGen marks the entry of the named tool call re-renderable.
func (c *conversation) bumpToolGen(id string) {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].kind == entryTool && c.entries[i].tool.id == id {
			c.entries[i].gen++
			return
		}
	}
}

// bumpSubagentGen marks the entry of the named subagent re-renderable.
func (c *conversation) bumpSubagentGen(name string) {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].kind == entrySubagent && c.entries[i].sub.name == name {
			c.entries[i].gen++
			return
		}
	}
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
		if !c.isEdit(t.name) {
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
		if c.isPatch(t.name) && len(t.paths) > 0 {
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
			out = append(out, c.entryLines(i, contentWidth, prose, spinner)...)
		case entryAssistant, entryThinking:
			if e.kind == entryAssistant && len(filesChangedOrder) > 0 && !laterWork(i) {
				flushChanged()
			}
			if prev == "tool" || prev == "error" || prev == "note" {
				out = append(out, "")
			}
			out = append(out, c.entryLines(i, contentWidth, prose, spinner)...)
		case entryTool:
			if prev == "user" || prev == "assistant" {
				out = append(out, "")
			}
			out = append(out, c.entryLines(i, contentWidth, prose, spinner)...)
			addChanged(e.tool)
		case entrySubagent:
			if prev == "user" || prev == "assistant" {
				out = append(out, "")
			}
			out = append(out, c.entryLines(i, contentWidth, prose, spinner)...)
		case entryError:
			if len(filesChangedOrder) > 0 && !laterWork(i) {
				flushChanged()
			}
			if prev != "" && prev != "error" {
				out = append(out, "")
			}
			out = append(out, c.entryLines(i, contentWidth, prose, spinner)...)
		case entryNote:
			if prev != "" && prev != "note" {
				out = append(out, "")
			}
			out = append(out, c.entryLines(i, contentWidth, prose, spinner)...)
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
	// or be cut by the renderer, losing text. Lines already within the
	// width (the ordinary case) are left untouched instead of paying a
	// style render per line per frame.
	clamp := lipgloss.NewStyle().MaxWidth(width)
	for i := range out {
		if lipgloss.Width(out[i]) > width {
			out[i] = clamp.Render(out[i])
		}
	}
	return out
}

// entryLines returns the rendered lines of one entry, from the
// per-entry cache when the entry has not changed since it was last
// rendered under the same conditions. The inter-entry rhythm (blank
// separators, the files-changed aggregate) stays in render: only the
// expensive per-entry rendering is cached. While a run streams, the
// finished entries hit the cache and only the active entry — the one
// whose generation keeps moving — rebuilds.
func (c *conversation) entryLines(index, contentWidth, prose int, spinner string) []string {
	e := &c.entries[index]
	spinKey := ""
	switch e.kind {
	case entryTool:
		if e.tool.state == toolRunning {
			spinKey = spinner
		}
	case entrySubagent:
		if e.sub.state == toolRunning {
			spinKey = spinner
		}
	}
	if e.cacheValid && e.cacheGen == e.gen && e.cacheWidth == contentWidth &&
		e.cacheProse == prose && e.cacheSpinner == spinKey && e.cacheThinking == c.showThinking {
		return e.cacheLines
	}
	var lines []string
	switch e.kind {
	case entryUser:
		lines = c.renderUser(e.text, contentWidth)
	case entryAssistant:
		lines = c.renderAssistant(e.assistantText(), contentWidth, prose)
	case entryThinking:
		lines = c.renderThinking(e.text, contentWidth)
	case entryTool:
		lines = c.renderTool(e.tool, contentWidth, spinner)
	case entrySubagent:
		lines = c.renderSubagent(e.sub, contentWidth, spinner)
	case entryError:
		lines = c.renderError(e.text, contentWidth)
	case entryNote:
		lines = c.renderNote(e.text, contentWidth)
	}
	e.cacheValid = true
	e.cacheLines = lines
	e.cacheGen = e.gen
	e.cacheWidth = contentWidth
	e.cacheProse = prose
	e.cacheSpinner = spinKey
	e.cacheThinking = c.showThinking
	return lines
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
