// The @-file completion and the attachment preview of the prompt.
//
// Typing @ at the start of a token opens a short list of the files of the
// working directory above the prompt. Selecting a candidate inserts its
// path; the user may then type a #line range. When the prompt carries
// references, one dim line previews what each one will attach before the
// prompt is sent. The grammar is the parser of the agent package, so the
// preview and the expansion never drift apart.

package tui

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode"

	"github.com/eddyszucs/benett-harness/internal/agent"
)

// maxCompletionItems caps how many candidates the prompt lists.
const maxCompletionItems = 8

// completionState is the open @-file candidate list of one prompt.
type completionState struct {
	// tokenStart is the rune offset of the @ of the token being typed.
	tokenStart int
	// query is the text typed after the @.
	query string
	// lastQuery remembers the query of the previous refresh, so a change
	// resets the selection.
	lastQuery string
	// files is the candidate list loaded when this token opened.
	files []string
	// items are the ranked candidates shown now.
	items []string
	// selected is the index of the highlighted candidate.
	selected int
}

// activeReferenceToken reports the unfinished @-token just before the cursor.
//
// The token has to be the last word before the cursor, start with @ and have
// at least one character after it. A cursor that sits inside a finished
// token (a non-space after it) or inside a #range does not complete.
func activeReferenceToken(text string, cursor int) (start int, query string, ok bool) {
	runes := []rune(text)
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	if cursor < len(runes) && !unicode.IsSpace(runes[cursor]) {
		return 0, "", false
	}

	start = cursor
	for start > 0 && !unicode.IsSpace(runes[start-1]) {
		start--
	}
	if cursor-start < 1 {
		return 0, "", false
	}
	token := string(runes[start:cursor])
	if token[0] != '@' || strings.ContainsRune(token, '#') {
		return 0, "", false
	}
	return start, token[1:], true
}

// rankFiles filters and orders the candidates for a query: a case-insensitive
// substring of the path, with a basename prefix ranked first and a basename
// substring ranked above a match in the directory part.
func rankFiles(files []string, query string, limit int) []string {
	q := strings.ToLower(query)
	type scored struct {
		score int
		path  string
	}

	var matches []scored
	for _, file := range files {
		lower := strings.ToLower(file)
		base := lower
		if idx := strings.LastIndexAny(lower, `/\`); idx >= 0 {
			base = lower[idx+1:]
		}
		score := -1
		switch {
		case strings.HasPrefix(base, q):
			score = 0
		case strings.Contains(base, q):
			score = 1
		case strings.Contains(lower, q):
			score = 2
		}
		if score < 0 {
			continue
		}
		matches = append(matches, scored{score: score, path: file})
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score < matches[j].score
		}
		return matches[i].path < matches[j].path
	})

	if limit > len(matches) {
		limit = len(matches)
	}
	out := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, matches[i].path)
	}
	return out
}

// completionActive reports whether the candidate list is open and has
// something to pick.
func (m *model) completionActive() bool {
	return m.input.insertMode() && m.input.completion != nil && len(m.input.completion.items) > 0
}

// refreshCompletion recomputes the candidate list of the prompt from its
// text and cursor. It runs after every key that reaches the prompt. The
// candidates belong to insert mode only: in vim normal or visual mode the
// keys are commands.
func (m *model) refreshCompletion() {
	if !m.input.insertMode() {
		m.input.completion = nil
		return
	}
	if m.filesFn == nil {
		m.input.completion = nil
		return
	}

	text := m.input.ta.Value()
	cursor := m.input.cursorOffset()
	start, query, ok := activeReferenceToken(text, cursor)
	if !ok {
		m.input.completion = nil
		return
	}

	if m.input.dismissedToken >= 0 {
		if m.input.dismissedToken == start {
			m.input.completion = nil
			return
		}
		m.input.dismissedToken = -1
	}

	// The file list comes from a cache that refreshes in the
	// background (see app.Session.Files), so asking on every key is
	// cheap — and necessary: a refresh that lands while the token
	// is open must reach the candidates without the token restarting.
	c := m.input.completion
	files := m.filesFn()
	if len(files) == 0 {
		m.input.completion = nil
		return
	}
	if c == nil || c.tokenStart != start {
		c = &completionState{tokenStart: start, lastQuery: query}
	}
	c.files = files

	if c.lastQuery != query {
		c.lastQuery = query
		c.selected = 0
	}
	c.query = query
	c.items = rankFiles(c.files, query, maxCompletionItems)
	if c.selected >= len(c.items) {
		c.selected = 0
	}
	if c.selected < 0 {
		c.selected = len(c.items) - 1
	}
	m.input.completion = c
}

// moveCompletion moves the selection of the candidate list, wrapping at both
// ends.
func (m *model) moveCompletion(delta int) {
	c := m.input.completion
	if c == nil || len(c.items) == 0 {
		return
	}
	c.selected += delta
	if c.selected < 0 {
		c.selected = len(c.items) - 1
	}
	if c.selected >= len(c.items) {
		c.selected = 0
	}
}

// acceptCompletion replaces the unfinished @-token with the selected path.
//
// No trailing space is added: the user may type a #line range right after
// the path, and a # closes the completion anyway.
func (m *model) acceptCompletion() {
	c := m.input.completion
	if c == nil || len(c.items) == 0 {
		return
	}
	if c.selected < 0 || c.selected >= len(c.items) {
		c.selected = 0
	}

	chosen := c.items[c.selected]
	runes := []rune(m.input.ta.Value())
	cursor := m.input.cursorOffset()
	start := c.tokenStart
	if start < 0 {
		start = 0
	}
	if start > cursor {
		start = cursor
	}

	replacement := []rune("@" + chosen)
	updated := make([]rune, 0, len(runes)+len(replacement))
	updated = append(updated, runes[:start]...)
	updated = append(updated, replacement...)
	updated = append(updated, runes[cursor:]...)

	m.input.setValueWithCursor(string(updated), start+len(replacement))
	m.input.completion = nil
	// The accepted token is finished: do not reopen the list over it.
	m.input.dismissedToken = start
}

// promptHints returns the hint rows that sit above the prompt: the candidate
// list while @-completion is open, the slash-command suggestion, and the
// attachment preview line when the prompt carries references.
func (m *model) promptHints(width int) []string {
	if m.completionActive() {
		return m.completionHint(width)
	}
	hints := m.skillHint(width)
	if line := m.attachmentHint(width); line != "" {
		hints = append(hints, line)
	}
	return hints
}

// completionHint renders the candidate list with the selection highlighted.
func (m *model) completionHint(width int) []string {
	c := m.input.completion
	if c == nil || len(c.items) == 0 {
		return nil
	}
	if width < 1 {
		width = 1
	}

	rows := make([]string, 0, len(c.items))
	for i, item := range c.items {
		label := "@" + stripControlSequences(item)
		if width <= 2 {
			// Too narrow for the marker and a character: keep the label
			// itself inside the columns instead of overflowing.
			style := m.theme.dim
			if i == c.selected {
				style = m.theme.accent
			}
			rows = append(rows, style.Render(truncateEnd(label, width)))
			continue
		}
		if i == c.selected {
			rows = append(rows, m.theme.accent.Render("› "+truncateEnd(label, width-2)))
			continue
		}
		rows = append(rows, m.theme.dim.Render("  "+truncateEnd(label, width-2)))
	}
	return rows
}

// attachmentHint previews what each @-reference of the prompt will attach.
func (m *model) attachmentHint(width int) string {
	refs := agent.ParseReferences(m.input.value())
	if len(refs) == 0 {
		return ""
	}

	parts := make([]string, 0, len(refs))
	for _, ref := range refs {
		parts = append(parts, stripControlSequences(ref.Ref)+" ("+m.describeReference(ref)+")")
	}
	return m.theme.dim.Render(truncateEnd(strings.Join(parts, " · "), width))
}

// describeReference returns the short description of one reference for the
// hint line: the size of a file, its requested lines, or why it cannot
// attach. The check is a read-only stat against the working directory.
func (m *model) describeReference(ref agent.Reference) string {
	if ref.BadRange {
		return "invalid range"
	}

	resolved := agent.ResolveReferencePath(m.workDir, ref.Path)
	info, err := os.Stat(resolved)
	if err != nil {
		return "not found"
	}
	if info.IsDir() {
		return "directory"
	}
	if agent.IsImagePath(resolved) {
		return "image, " + formatAttachmentSize(info.Size())
	}
	if ref.HasRange {
		switch {
		case ref.OpenEnd:
			return fmt.Sprintf("lines %d-", ref.LineStart)
		case ref.LineStart == ref.LineEnd:
			return fmt.Sprintf("line %d", ref.LineStart)
		default:
			return fmt.Sprintf("lines %d-%d", ref.LineStart, ref.LineEnd)
		}
	}
	return formatAttachmentSize(info.Size())
}

// formatAttachmentSize renders a byte count for the attachment preview.
func formatAttachmentSize(size int64) string {
	switch {
	case size >= 1_000_000:
		return fmt.Sprintf("%.1f MB", float64(size)/1_000_000)
	case size >= 1_000:
		return fmt.Sprintf("%.1f KB", float64(size)/1_000)
	default:
		return fmt.Sprintf("%d B", size)
	}
}
