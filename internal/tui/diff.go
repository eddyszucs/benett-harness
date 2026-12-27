// The diff review viewer.
//
// /diff opens a full-screen viewer over the changes of the active tab's
// working directory: the uncommitted work, the commits of the branch, the
// whole change against the base branch, everything including untracked
// files, or just what the last turn changed through benett's own edit
// tools. Files can be marked reviewed: they dim, the counter counts them
// and the file navigation steps over them. A file or the whole view that
// was cut off says so — a capped diff that reads as the whole change is a
// lie.
//
// The data types of the view live here because the interface may not
// import the composition root; the composition root aliases them in
// internal/app/diff.go, the same shape as RewindResult.

package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// DiffScope selects what a diff view compares.
type DiffScope string

const (
	// DiffScopeUncommitted is the working tree against HEAD: staged and
	// unstaged tracked changes plus untracked files.
	DiffScopeUncommitted DiffScope = "uncommitted"

	// DiffScopeCommitted is the commits of the branch against the base
	// branch: base..HEAD, no working tree changes and no untracked files.
	DiffScopeCommitted DiffScope = "committed"

	// DiffScopeBase is the working tree against the merge-base of HEAD
	// and the base branch: committed plus uncommitted tracked changes,
	// without untracked files.
	DiffScopeBase DiffScope = "base"

	// DiffScopeAll is DiffScopeBase plus the untracked files: everything
	// against the base branch.
	DiffScopeAll DiffScope = "all"

	// DiffScopeLastTurn is the change the last turn made through benett's
	// own edit tools, read from the session's latest checkpoint. Shell
	// edits are not tracked.
	DiffScopeLastTurn DiffScope = "last-turn"
)

// DiffLine is one line of a hunk. Kind is ' ' (context), '-' (removed),
// '+' (added) or '\\' (the "no newline at end of file" marker, whose Text
// is the marker text without the leading backslash).
type DiffLine struct {
	Kind byte
	Text string
}

// Hunk is one hunk of a file diff.
type Hunk struct {
	Header string
	Lines  []DiffLine
}

// FileDiff is the change of one file.
type FileDiff struct {
	// Path is the path of the file, relative to the working directory
	// with forward slashes when it lies inside it.
	Path string

	// Status is modified, added, deleted or untracked.
	Status string

	// Hunks are the changes of the file, in the order git printed them.
	Hunks []Hunk

	// Binary marks a file git considers binary: there are no hunks.
	Binary bool

	// Truncated marks a file whose lines hit the per-file cap.
	// LinesDropped counts the lines that were left out.
	Truncated bool

	// UntrackedTooLarge marks an untracked file above the size limit:
	// it was not diffed and has no hunks.
	UntrackedTooLarge bool

	// Note is a plain explanation shown instead of (or above) the hunks,
	// such as a snapshot that was skipped because the file was too large.
	Note string

	// LinesDropped is how many lines of the file were left out by a cap.
	LinesDropped int
}

// DiffView is what a diff scope compares.
type DiffView struct {
	// Scope is the scope the view was computed for.
	Scope DiffScope

	// Base is the base ref name when a scope compared against one, such
	// as "origin/main" or "main"; empty otherwise.
	Base string

	// Files are the changed files.
	Files []FileDiff

	// Truncated reports that a view-wide cap (file count or byte budget)
	// was hit: not every file or line is shown.
	Truncated bool

	// NotGit reports that the working directory is not a git repository.
	// It is a fact for the interface to explain, not an error.
	NotGit bool

	// NoCheckpoint reports that the last-turn scope found no edit-tool
	// checkpoint for the session.
	NoCheckpoint bool
}

// RenderText renders the view as a unified-style text diff.
//
// It walks the parsed structures and does not pretend to be the original
// git output: it prints a diff --git header line per file, the hunk
// headers, the lines with their kind prefix, and an explicit marker for
// every cut-off, binary or oversized file. Nothing is left out silently.
func (v *DiffView) RenderText() string {
	var b strings.Builder
	for _, f := range v.Files {
		// The path, note, header and lines come from files a third party
		// may have written: the output goes to a terminal, so control
		// sequences are removed the same way the viewer removes them.
		path := stripControlSequences(f.Path)
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n", path, path)
		if f.Binary {
			fmt.Fprintf(&b, "Binary files differ: %s\n", path)
		}
		if f.UntrackedTooLarge {
			fmt.Fprintf(&b, "... %s: not shown (untracked file larger than 256 KiB)\n", path)
		}
		if f.Note != "" {
			fmt.Fprintf(&b, "... %s: %s\n", path, stripControlSequences(f.Note))
		}
		for _, h := range f.Hunks {
			b.WriteString(stripControlSequences(h.Header))
			b.WriteByte('\n')
			for _, l := range h.Lines {
				b.WriteByte(l.Kind)
				if l.Kind == '\\' {
					b.WriteByte(' ')
				}
				b.WriteString(stripControlSequences(l.Text))
				b.WriteByte('\n')
			}
		}
		if f.Truncated {
			if f.LinesDropped > 0 {
				fmt.Fprintf(&b, "... (truncated: %d more lines not shown)\n", f.LinesDropped)
			} else {
				b.WriteString("... (truncated)\n")
			}
		}
	}
	if v.NoCheckpoint {
		b.WriteString("... no edit-tool changes recorded for the last turn (shell edits are not tracked)\n")
	}
	if len(v.Files) == 0 && !v.NoCheckpoint && !v.NotGit {
		b.WriteString("... no changes in this scope\n")
	}
	if v.Truncated {
		b.WriteString("... (view truncated: not every change is shown)\n")
	}
	return b.String()
}

// diffScopeOrder is the fixed order the s key cycles through.
var diffScopeOrder = []DiffScope{
	DiffScopeUncommitted,
	DiffScopeCommitted,
	DiffScopeBase,
	DiffScopeAll,
	DiffScopeLastTurn,
}

// scopeLabel is the short display label of a scope.
func diffScopeLabel(scope DiffScope) string {
	switch scope {
	case DiffScopeBase:
		return "base branch"
	case DiffScopeAll:
		return "all"
	case DiffScopeLastTurn:
		return "last turn"
	default:
		return string(scope)
	}
}

// parseDiffCommand reports whether a prompt is the /diff command.
func parseDiffCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "diff"
}

// diffState is what the modal of the diff viewer shows.
type diffState struct {
	// view is the diff that was read for the current scope.
	view *DiffView

	// scope is the scope on screen.
	scope DiffScope

	// fileIndex is the selected file.
	fileIndex int

	// scroll is the first body line shown of the current file.
	scroll int

	// reviewed holds the paths the user marked as reviewed.
	reviewed map[string]bool

	// split toggles the side-by-side rendering.
	split bool

	// status is the last failure of a reload, shown above the body.
	status string

	// statusErr reports that the status is an error.
	statusErr bool
}

// setStatus records the last failure of the viewer.
func (s *diffState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// clampFile keeps the selected file inside the view.
func (s *diffState) clampFile() {
	if s.view == nil || len(s.view.Files) == 0 {
		s.fileIndex = 0
		return
	}
	if s.fileIndex >= len(s.view.Files) {
		s.fileIndex = len(s.view.Files) - 1
	}
	if s.fileIndex < 0 {
		s.fileIndex = 0
	}
}

// currentFile returns the selected file.
func (s *diffState) currentFile() (FileDiff, bool) {
	if s.view == nil || len(s.view.Files) == 0 {
		return FileDiff{}, false
	}
	s.clampFile()
	return s.view.Files[s.fileIndex], true
}

// toggleReviewed marks or unmarks the current file as reviewed.
func (s *diffState) toggleReviewed() {
	file, ok := s.currentFile()
	if !ok {
		return
	}
	if s.reviewed == nil {
		s.reviewed = map[string]bool{}
	}
	if s.reviewed[file.Path] {
		delete(s.reviewed, file.Path)
		return
	}
	s.reviewed[file.Path] = true
}

// moveFile moves the selection by delta files, wrapping at both ends.
//
// Reviewed files are skipped while any file is still unreviewed: the
// reviewed ones are out of the way and what remains is what still needs
// eyes. When every file is reviewed the navigation visits all of them
// again, so nothing becomes unreachable.
func (s *diffState) moveFile(delta int) {
	if s.view == nil || len(s.view.Files) == 0 || delta == 0 {
		return
	}
	s.clampFile()
	n := len(s.view.Files)
	anyUnreviewed := false
	for _, f := range s.view.Files {
		if !s.reviewed[f.Path] {
			anyUnreviewed = true
			break
		}
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	for i := 1; i <= n; i++ {
		cand := ((s.fileIndex+step*i)%n + n) % n
		if anyUnreviewed && s.reviewed[s.view.Files[cand].Path] {
			continue
		}
		s.fileIndex = cand
		s.scroll = 0
		return
	}
}

// scrollBy moves the body of the current file and keeps it in bounds.
func (s *diffState) scrollBy(delta, rows, total int) {
	s.scroll += delta
	s.clampScroll(rows, total)
}

// clampScroll keeps the scroll offset inside the current file.
func (s *diffState) clampScroll(bodyHeight, total int) {
	maxScroll := total - bodyHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if s.scroll > maxScroll {
		s.scroll = maxScroll
	}
	if s.scroll < 0 {
		s.scroll = 0
	}
}

// openDiff opens the diff viewer for the active tab.
//
// A diff is a read-only snapshot of the working tree, so unlike the pickers
// that change the session store it is allowed while a request is running:
// watching what the agent already wrote is exactly when a review helps.
func (m *model) openDiff() (tea.Model, tea.Cmd) {
	t := m.tab
	if t == nil || t.diffFn == nil {
		m.conv.addNote("the diff viewer was not opened: diff is not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &diffState{scope: DiffScopeUncommitted, reviewed: map[string]bool{}}
	view, err := t.diffFn(state.scope)
	if err != nil {
		state.setStatus(fmt.Sprintf("diff failed: %v", err), true)
	} else {
		state.view = view
	}
	m.diff = state
	m.input.blur()
	return m, nil
}

// cycleDiffScope switches to the next scope in the fixed order.
func (m *model) cycleDiffScope() {
	state := m.diff
	if state == nil {
		return
	}
	next := diffScopeOrder[0]
	for i, scope := range diffScopeOrder {
		if scope == state.scope {
			next = diffScopeOrder[(i+1)%len(diffScopeOrder)]
			break
		}
	}
	m.reloadDiff(next)
}

// reloadDiff reads the view of another scope.
//
// A failure stays in the status line and leaves the previous view and scope
// on the screen: a scope that could not be read (no base branch, git
// failure) must not blank the change the user was reading.
func (m *model) reloadDiff(scope DiffScope) {
	state := m.diff
	if state == nil {
		return
	}
	t := m.tab
	if t == nil || t.diffFn == nil {
		state.setStatus("diff is not available in this session", true)
		return
	}
	view, err := t.diffFn(scope)
	if err != nil {
		state.setStatus(fmt.Sprintf("diff failed: %v", err), true)
		return
	}
	state.scope = scope
	state.view = view
	state.fileIndex = 0
	state.scroll = 0
	state.setStatus("", false)
}

// handleDiffKey handles the keys of the diff viewer.
func (m *model) handleDiffKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.diff
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		m.diff = nil
		return m, m.input.focus()

	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	case "s":
		m.cycleDiffScope()
		return m, nil

	case "1", "2", "3", "4", "5":
		index := int(msg.String()[0] - '1')
		if index >= 0 && index < len(diffScopeOrder) {
			m.reloadDiff(diffScopeOrder[index])
		}
		return m, nil

	case "v":
		state.split = !state.split
		state.scroll = 0
		return m, nil

	case "r", " ":
		state.toggleReviewed()
		return m, nil

	case "[":
		state.moveFile(-1)
		return m, nil

	case "]":
		state.moveFile(1)
		return m, nil

	case "up":
		rows, _ := m.diffCurrentRows()
		state.scrollBy(-1, m.diffBodyHeight(), len(rows))
		return m, nil

	case "down":
		rows, _ := m.diffCurrentRows()
		state.scrollBy(1, m.diffBodyHeight(), len(rows))
		return m, nil

	case "pgup":
		rows, _ := m.diffCurrentRows()
		height := m.diffBodyHeight()
		state.scrollBy(-height, height, len(rows))
		return m, nil

	case "pgdown":
		rows, _ := m.diffCurrentRows()
		height := m.diffBodyHeight()
		state.scrollBy(height, height, len(rows))
		return m, nil

	case "n":
		m.jumpDiffHunk(1)
		return m, nil

	case "N":
		m.jumpDiffHunk(-1)
		return m, nil

	default:
		return m, nil
	}
}

// jumpDiffHunk scrolls to the next or previous hunk header of the current
// file.
func (m *model) jumpDiffHunk(delta int) {
	state := m.diff
	if state == nil || delta == 0 {
		return
	}
	rows, starts := m.diffCurrentRows()
	if len(starts) == 0 {
		return
	}
	target := state.scroll
	if delta > 0 {
		found := false
		for _, start := range starts {
			if start > state.scroll {
				target = start
				found = true
				break
			}
		}
		if !found {
			target = starts[len(starts)-1]
		}
	} else {
		found := false
		for i := len(starts) - 1; i >= 0; i-- {
			if starts[i] < state.scroll {
				target = starts[i]
				found = true
				break
			}
		}
		if !found {
			target = starts[0]
		}
	}
	state.scroll = target
	state.clampScroll(m.diffBodyHeight(), len(rows))
}

// diffBodyHeight is how many body rows the modal shows.
//
// The rest of the box is fixed: border (2), title, file header, two blank
// separators, the status line, two key lines and the note line.
func (m *model) diffBodyHeight() int {
	height := m.availableHeight() - 10
	if height < 1 {
		height = 1
	}
	return height
}

// diffRow is one row of the body of the current file.
type diffRow struct {
	// kind is ' ' '-' '+' '\\' '@' for unified rows, or 0 for a
	// placeholder line.
	kind byte

	// text is the line text without the prefix (kind 0 holds the whole
	// placeholder text; kind '@' the whole hunk header).
	text string

	// full marks a row rendered across the whole width even in split
	// mode: a hunk header, a no-newline marker or a placeholder.
	full bool

	// leftKind, left, rightKind and right are the two sides of a split
	// row. A kind of 0 is an empty cell.
	leftKind  byte
	left      string
	rightKind byte
	right     string
}

// diffFileRows builds the body rows of one file.
//
// In split mode the lines of a change block are paired in order: the r-th
// removed line of a block sits opposite the r-th added one, and a side
// with fewer lines gets empty cells. The pairing is approximate — git does
// not record which line became which — and the order of the lines is the
// order git printed.
func diffFileRows(file FileDiff, split bool) ([]diffRow, []int) {
	var rows []diffRow
	var starts []int

	if file.Binary {
		rows = append(rows, diffRow{full: true, text: "binary file — no text diff is shown"})
	}
	if file.UntrackedTooLarge {
		rows = append(rows, diffRow{full: true, text: "untracked file larger than 256 KiB — not shown"})
	}
	if file.Note != "" {
		rows = append(rows, diffRow{full: true, text: file.Note})
	}
	if len(file.Hunks) == 0 && len(rows) == 0 {
		rows = append(rows, diffRow{full: true, text: "(no textual changes)"})
	}

	for _, hunk := range file.Hunks {
		starts = append(starts, len(rows))
		rows = append(rows, diffRow{kind: '@', text: hunk.Header, full: true})
		if !split {
			for _, line := range hunk.Lines {
				if line.Kind == '\\' {
					rows = append(rows, diffRow{kind: '\\', text: line.Text, full: true})
					continue
				}
				rows = append(rows, diffRow{kind: line.Kind, text: line.Text})
			}
			continue
		}
		rows = append(rows, splitHunkRows(hunk.Lines)...)
	}

	if file.Truncated {
		text := "… truncated"
		if file.LinesDropped > 0 {
			text = fmt.Sprintf("… truncated (%d more lines not shown)", file.LinesDropped)
		}
		rows = append(rows, diffRow{full: true, text: text})
	}
	return rows, starts
}

// splitHunkRows pairs the lines of a hunk into side-by-side rows.
func splitHunkRows(lines []DiffLine) []diffRow {
	var rows []diffRow
	for i := 0; i < len(lines); {
		switch lines[i].Kind {
		case '\\':
			rows = append(rows, diffRow{kind: '\\', text: lines[i].Text, full: true})
			i++
		case ' ':
			rows = append(rows, diffRow{
				kind:     ' ',
				leftKind: ' ', left: lines[i].Text,
				rightKind: ' ', right: lines[i].Text,
			})
			i++
		case '-', '+':
			var minus, plus []string
			for i < len(lines) && lines[i].Kind == '-' {
				minus = append(minus, lines[i].Text)
				i++
			}
			for i < len(lines) && lines[i].Kind == '+' {
				plus = append(plus, lines[i].Text)
				i++
			}
			n := len(minus)
			if len(plus) > n {
				n = len(plus)
			}
			for r := 0; r < n; r++ {
				row := diffRow{}
				if r < len(minus) {
					row.leftKind = '-'
					row.left = minus[r]
				}
				if r < len(plus) {
					row.rightKind = '+'
					row.right = plus[r]
				}
				rows = append(rows, row)
			}
		default:
			i++
		}
	}
	return rows
}

// diffCurrentRows returns the body rows of the current file and the row
// index of each hunk header.
func (m *model) diffCurrentRows() ([]diffRow, []int) {
	state := m.diff
	if state == nil {
		return nil, nil
	}
	view := state.view
	if view == nil {
		return []diffRow{{full: true, text: "no diff was read"}}, nil
	}
	if view.NotGit {
		return []diffRow{{full: true, text: "this directory is not a git repository — the diff viewer needs git"}}, nil
	}
	if len(view.Files) == 0 {
		if view.NoCheckpoint {
			return []diffRow{{full: true, text: "no edit-tool changes recorded for the last turn (shell edits are not tracked)"}}, nil
		}
		return []diffRow{{full: true, text: "no changes in this scope"}}, nil
	}
	state.clampFile()
	return diffFileRows(view.Files[state.fileIndex], state.split)
}

// diffTitleText is the header line: the scope, the base ref when there is
// one, the counts and the rendering mode.
func (m *model) diffTitleText() string {
	state := m.diff
	if state == nil {
		return ""
	}
	parts := []string{"Diff", diffScopeLabel(state.scope)}
	if state.view != nil && state.view.Base != "" {
		parts = append(parts, "vs "+state.view.Base)
	}
	if state.view != nil && !state.view.NotGit {
		files := len(state.view.Files)
		reviewed := 0
		for _, file := range state.view.Files {
			if state.reviewed[file.Path] {
				reviewed++
			}
		}
		filesLabel := fmt.Sprintf("%d file", files)
		if files != 1 {
			filesLabel += "s"
		}
		parts = append(parts, filesLabel, fmt.Sprintf("%d reviewed", reviewed))
	}
	mode := "unified"
	if state.split {
		mode = "split"
	}
	parts = append(parts, mode)
	return strings.Join(parts, " · ")
}

// diffFileHeader is the current-file line: its place in the list, the
// reviewed marker, the path and the status.
func (m *model) diffFileHeader(width int) string {
	state := m.diff
	if state == nil {
		return ""
	}
	if state.view == nil {
		return m.theme.dim.Render(truncateEnd("no diff loaded", width))
	}
	if state.view.NotGit {
		return m.theme.dim.Render(truncateEnd("not a git repository", width))
	}
	if len(state.view.Files) == 0 {
		return m.theme.dim.Render(truncateEnd("no files in this scope", width))
	}
	state.clampFile()
	file := state.view.Files[state.fileIndex]
	mark := " "
	reviewed := state.reviewed[file.Path]
	if reviewed {
		mark = "x"
	}
	line := fmt.Sprintf("%d/%d [%s] %s (%s)",
		state.fileIndex+1, len(state.view.Files), mark, file.Path, file.Status)
	line = truncateEnd(stripControlSequences(line), width)
	if reviewed {
		return m.theme.dim.Render(line)
	}
	return m.theme.accent.Render(line)
}

// diffNoteLine is the honesty line at the bottom of the modal: the shell
// caveat of the last-turn scope and the view-level truncation marker.
func (m *model) diffNoteLine(width int) string {
	state := m.diff
	if state == nil {
		return ""
	}
	notes := make([]string, 0, 2)
	if state.view != nil && state.view.Truncated {
		notes = append(notes, "view truncated — not every change is shown")
	}
	if state.scope == DiffScopeLastTurn {
		notes = append(notes, "last turn shows files benett's edit tools changed; shell edits are not tracked")
	}
	if len(notes) == 0 {
		return ""
	}
	return m.theme.dim.Render(truncateEnd(stripControlSequences(strings.Join(notes, " · ")), width))
}

// diffStyle renders one segment of a diff line in the style of its kind.
func (m *model) diffStyle(kind byte, text string) string {
	switch kind {
	case '+':
		return m.theme.success.Render(text)
	case '-':
		return m.theme.failure.Render(text)
	case '@':
		return m.theme.accent.Render(text)
	default:
		return m.theme.dim.Render(text)
	}
}

// renderDiffRow renders one body row into exactly one visual line.
func (m *model) renderDiffRow(row diffRow, split bool, width int) string {
	if row.full {
		text := row.text
		if row.kind == '\\' {
			text = "\\ " + text
		}
		text = truncateEnd(stripControlSequences(text), width)
		return m.diffStyle(row.kind, text)
	}
	if !split {
		text := truncateEnd(stripControlSequences(string(row.kind)+row.text), width)
		return m.diffStyle(row.kind, text)
	}

	const separator = " │ "
	sepWidth := lipgloss.Width(separator)
	colWidth := (width - sepWidth) / 2
	if colWidth < 1 {
		kind, text := row.leftKind, row.left
		if kind == 0 {
			kind, text = row.rightKind, row.right
		}
		if kind == 0 {
			return ""
		}
		return m.diffStyle(kind, truncateEnd(stripControlSequences(string(kind)+text), width))
	}
	rightWidth := width - colWidth - sepWidth
	if rightWidth < 1 {
		rightWidth = 1
	}
	left := m.renderSplitCell(row.leftKind, row.left, colWidth)
	right := m.renderSplitCell(row.rightKind, row.right, rightWidth)
	return left + m.theme.dim.Render(separator) + right
}

// renderSplitCell renders one side of a split row, padded to the column
// width so the separator stays in one place. The text is cut, never
// wrapped: a wrapped row would break the one-line-per-row accounting.
func (m *model) renderSplitCell(kind byte, text string, width int) string {
	if kind == 0 {
		return m.theme.screen.Render(strings.Repeat(" ", width))
	}
	plain := stripControlSequences(string(kind) + text)
	plain = truncateEnd(plain, width)
	if w := lipgloss.Width(plain); w < width {
		plain += strings.Repeat(" ", width-w)
	}
	return m.diffStyle(kind, plain)
}

// diffBox renders the modal of the diff viewer.
func (m *model) diffBox(width int) []string {
	state := m.diff
	if state == nil {
		return nil
	}

	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render(truncateEnd(
		stripControlSequences(m.diffTitleText()), contentWidth))}
	content = append(content, m.diffFileHeader(contentWidth))
	content = append(content, "")

	if state.status != "" {
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(
			stripControlSequences(state.status), contentWidth)))
	} else {
		content = append(content, "")
	}

	bodyHeight := m.diffBodyHeight()
	rows, _ := m.diffCurrentRows()
	state.clampScroll(bodyHeight, len(rows))
	start := state.scroll
	end := start + bodyHeight
	if end > len(rows) {
		end = len(rows)
	}
	for i := start; i < end; i++ {
		content = append(content, m.renderDiffRow(rows[i], state.split, contentWidth))
	}
	for i := end - start; i < bodyHeight; i++ {
		content = append(content, "")
	}

	content = append(content, "")
	content = append(content, m.footerStyle(truncateEnd(
		"[s/1-5] scope  [v] split/unified  [[/]] prev/next file  [n/N] hunk", contentWidth)))
	content = append(content, m.footerStyle(truncateEnd(
		"[up/down] scroll  [pgup/pgdn] page  [r/space] reviewed  [esc] close", contentWidth)))
	content = append(content, m.diffNoteLine(contentWidth))

	return boxLines(m.theme.box, content, width)
}
