// The modal of the session picker.
//
// /sessions lists the sessions of the library newest first, filters them
// as the query is typed (matching names, titles and the prompts that were
// sent), and lets the user resume one, rename it, archive it, pin it or
// delete it.
//
// Enter opens the selected session as a tab: a session that is already open
// is switched to, and one that is not is opened through Options.OpenSession.
// The picker does not run the agent loop, and nothing it does enters the
// conversation or the transcript of the current session: the metadata edits
// are appended to the transcript of the session they belong to by the store.

package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// sessionsMode is the input mode of the picker.
type sessionsMode int

const (
	// sessionsList is the default mode: the query line edits the filter
	// with printable keys, and the actions use the ctrl keys.
	sessionsList sessionsMode = iota

	// sessionsRename edits the new name of the selected session.
	sessionsRename

	// sessionsConfirmDelete asks before deleting the selected session.
	sessionsConfirmDelete
)

// sessionsState is what the modal of the session picker shows.
type sessionsState struct {
	// summaries are the entries that match the query, newest first.
	summaries []session.Summary

	// selected is the index of the highlighted entry.
	selected int

	// query is the text of the filter line.
	query string

	// mode is the input mode of the picker.
	mode sessionsMode

	// renameBuf is the name being typed in rename mode.
	renameBuf string

	// pendingDelete is the id the delete confirmation is about.
	pendingDelete string

	// status is the last remark of an action, shown above the keys.
	status string

	// statusErr reports that the status is an error.
	statusErr bool

	// scroll is the index of the first row of the visible window.
	scroll int
}

// parseSessionsCommand reports whether a prompt is a /sessions command and
// returns the text after it as the initial filter.
func parseSessionsCommand(text string) (string, bool) {
	name, args, ok := skills.ParseCommand(text)
	if !ok || name != "sessions" {
		return "", false
	}
	return strings.TrimSpace(args), true
}

// newSessionsState builds the state of the picker for a list of summaries.
func newSessionsState(summaries []session.Summary, query string) *sessionsState {
	return &sessionsState{summaries: summaries, query: query}
}

// selectedSummary returns the highlighted entry.
func (s *sessionsState) selectedSummary() (session.Summary, bool) {
	if s.selected < 0 || s.selected >= len(s.summaries) {
		return session.Summary{}, false
	}
	return s.summaries[s.selected], true
}

// clamp keeps the selection inside the list.
func (s *sessionsState) clamp() {
	if len(s.summaries) == 0 {
		s.selected = 0
		s.scroll = 0
		return
	}
	if s.selected >= len(s.summaries) {
		s.selected = len(s.summaries) - 1
	}
	if s.selected < 0 {
		s.selected = 0
	}
}

// move moves the selection by delta entries.
func (s *sessionsState) move(delta int) {
	if len(s.summaries) == 0 {
		return
	}
	s.selected += delta
	s.clamp()
}

// setStatus records the remark of an action.
func (s *sessionsState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// openSessions opens the picker with an optional initial query.
//
// The picker is not a turn: the prompt is cleared and kept in the history,
// nothing is added to the conversation, and the run flag is not raised. A
// request in flight is the same guard as /btw: one request at a time, and
// the note says the list was not opened.
func (m *model) openSessions(query string) (tea.Model, tea.Cmd) {
	if m.running {
		m.conv.addNote("the session list was not opened: a request is running")
		m.scroll = 0
		return m, nil
	}
	if m.opts.Sessions == nil {
		m.conv.addNote("the session list was not opened: no session store is available")
		m.scroll = 0
		return m, nil
	}

	query = strings.TrimSpace(query)
	summaries, err := m.opts.Sessions.ListSummaries(session.ListOptions{
		Query:           query,
		IncludeArchived: true,
	})
	if err != nil {
		m.conv.addNote(fmt.Sprintf("the session list could not be read: %v", err))
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.sessions = newSessionsState(summaries, query)
	m.input.blur()
	return m, nil
}

// reloadSessions re-reads the summaries with the current query and keeps
// the entry named by keepID selected when it is still in the result.
func (m *model) reloadSessions(state *sessionsState, keepID string) error {
	summaries, err := m.opts.Sessions.ListSummaries(session.ListOptions{
		Query:           state.query,
		IncludeArchived: true,
	})
	if err != nil {
		state.setStatus(err.Error(), true)
		return err
	}

	state.summaries = summaries
	state.selected = 0
	if keepID != "" {
		for i, summary := range summaries {
			if summary.ID == keepID {
				state.selected = i
				break
			}
		}
	}
	state.clamp()
	return nil
}

// handleSessionsKey handles the keys of the picker.
//
// The modal owns the keyboard while it is open: every key edits the
// filter, moves the selection or acts on the session, and escape closes
// the modal instead of quitting the session. The actions use the ctrl
// keys so the plain letters and spaces always belong to the query.
func (m *model) handleSessionsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.sessions
	if state == nil {
		return m, nil
	}

	switch state.mode {
	case sessionsRename:
		return m.handleSessionsRenameKey(msg)
	case sessionsConfirmDelete:
		return m.handleSessionsDeleteKey(msg)
	}

	switch msg.String() {
	case "esc":
		m.sessions = nil
		return m, m.input.focus()

	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	case "up":
		state.move(-1)
		return m, nil

	case "down":
		state.move(1)
		return m, nil

	case "pgup":
		state.move(-m.sessionsRows())
		return m, nil

	case "pgdown":
		state.move(m.sessionsRows())
		return m, nil

	case "enter":
		summary, ok := state.selectedSummary()
		if !ok {
			return m, nil
		}
		if index := m.tabIndexBySessionID(summary.ID); index >= 0 {
			// The session is already open: switch to its tab.
			m.sessions = nil
			return m, m.activateTab(index)
		}
		if m.opts.OpenSession == nil {
			state.setStatus("cannot open the session: no session opener is available", true)
			return m, nil
		}
		opened, err := m.opts.OpenSession(summary.ID)
		if err != nil {
			state.setStatus(fmt.Sprintf("open failed: %v", err), true)
			return m, nil
		}
		if opened == nil || opened.Loop == nil {
			state.setStatus("open failed: the session has no agent loop", true)
			return m, nil
		}
		title := opened.Title
		if title == "" {
			title = summary.Name
		}
		if title == "" {
			title = summary.Title
		}
		m.sessions = nil
		return m, m.appendOpenedTab(opened, title)

	case "ctrl+r":
		summary, ok := state.selectedSummary()
		if !ok {
			return m, nil
		}
		state.mode = sessionsRename
		state.renameBuf = summary.Name
		state.setStatus("", false)
		return m, nil

	case "ctrl+a":
		m.toggleSessionsArchived(state)
		return m, nil

	case "ctrl+p":
		m.toggleSessionsPinned(state)
		return m, nil

	case "ctrl+d":
		summary, ok := state.selectedSummary()
		if !ok {
			return m, nil
		}
		state.mode = sessionsConfirmDelete
		state.pendingDelete = summary.ID
		state.setStatus("", false)
		return m, nil

	case "backspace", "ctrl+h":
		if state.query == "" {
			return m, nil
		}
		keepID := ""
		if summary, ok := state.selectedSummary(); ok {
			keepID = summary.ID
		}
		state.query = dropLastRune(state.query)
		_ = m.reloadSessions(state, keepID)
		return m, nil

	default:
		if msg.Type == tea.KeyRunes {
			keepID := ""
			if summary, ok := state.selectedSummary(); ok {
				keepID = summary.ID
			}
			state.query += string(msg.Runes)
			_ = m.reloadSessions(state, keepID)
		}
		return m, nil
	}
}

// handleSessionsRenameKey edits the new name of the selected session.
func (m *model) handleSessionsRenameKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.sessions
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		state.mode = sessionsList
		state.renameBuf = ""
		return m, nil

	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	case "enter":
		summary, ok := state.selectedSummary()
		name := state.renameBuf
		state.mode = sessionsList
		state.renameBuf = ""
		if !ok {
			return m, nil
		}
		if err := m.opts.Sessions.Rename(summary.ID, name); err != nil {
			state.setStatus(fmt.Sprintf("rename failed: %v", err), true)
			return m, nil
		}
		if err := m.reloadSessions(state, summary.ID); err != nil {
			return m, nil
		}
		state.setStatus("renamed", false)
		return m, nil

	case "backspace", "ctrl+h":
		state.renameBuf = dropLastRune(state.renameBuf)
		return m, nil

	default:
		if msg.Type == tea.KeyRunes {
			state.renameBuf += string(msg.Runes)
		}
		return m, nil
	}
}

// handleSessionsDeleteKey answers the delete confirmation.
//
// The note of the store is shown when the delete is refused (a live
// session cannot be deleted), and the modal stays open with the session
// in the list.
func (m *model) handleSessionsDeleteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.sessions
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "y", "Y":
		id := state.pendingDelete
		index := state.selected
		state.pendingDelete = ""
		state.mode = sessionsList
		if id == "" {
			return m, nil
		}
		if err := m.opts.Sessions.Delete(id); err != nil {
			state.setStatus(fmt.Sprintf("delete failed: %v", err), true)
			return m, nil
		}
		if err := m.reloadSessions(state, ""); err != nil {
			return m, nil
		}
		state.selected = index
		state.clamp()
		state.setStatus("deleted", false)
		return m, nil

	case "n", "N", "esc":
		state.mode = sessionsList
		state.pendingDelete = ""
		return m, nil

	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	default:
		return m, nil
	}
}

// toggleSessionsArchived archives or unarchives the selected session.
func (m *model) toggleSessionsArchived(state *sessionsState) {
	summary, ok := state.selectedSummary()
	if !ok {
		return
	}
	target := !summary.Archived
	if err := m.opts.Sessions.SetArchived(summary.ID, target); err != nil {
		state.setStatus(fmt.Sprintf("archive failed: %v", err), true)
		return
	}
	if err := m.reloadSessions(state, summary.ID); err != nil {
		return
	}
	if target {
		state.setStatus("archived", false)
	} else {
		state.setStatus("unarchived", false)
	}
}

// toggleSessionsPinned pins or unpins the selected session.
func (m *model) toggleSessionsPinned(state *sessionsState) {
	summary, ok := state.selectedSummary()
	if !ok {
		return
	}
	target := !summary.Pinned
	if err := m.opts.Sessions.SetPinned(summary.ID, target); err != nil {
		state.setStatus(fmt.Sprintf("pin failed: %v", err), true)
		return
	}
	if err := m.reloadSessions(state, summary.ID); err != nil {
		return
	}
	if target {
		state.setStatus("pinned", false)
	} else {
		state.setStatus("unpinned", false)
	}
}

// sessionsRows is how many session rows the picker shows at once.
//
// Each row renders as exactly one visual line, so the row count is the
// line count of the list. The rest of the box is fixed: two border
// lines, the title, the filter, two blank lines and the footer lines, so
// the list takes what is left of the available area.
func (m *model) sessionsRows() int {
	rows := m.availableHeight() - 8
	if rows < 1 {
		rows = 1
	}
	return rows
}

// sessionsBox renders the modal of the session picker for the available
// area of the current model height.
func (m *model) sessionsBox(width int) []string {
	return m.sessionsBoxFor(width, m.availableHeight())
}

// sessionsBoxFor renders the modal of the session picker inside the
// available rows: the header, filter and footer stay on screen while the
// list windows around the selection.
func (m *model) sessionsBoxFor(width, available int) []string {
	state := m.sessions
	if state == nil {
		return nil
	}

	// boxLines renders the box with a border and one column of padding on
	// each side, and lipgloss wraps the content at the width it was given
	// minus that padding. A content line that is wider than width-6 wraps
	// onto a second line, which breaks the one-line-per-row accounting of
	// the list, so every line of the modal is cut to this inner width.
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	head := []string{
		m.theme.boxTitle.Render("Sessions"),
		m.theme.dim.Render(truncateEnd(sessionsFilterLine(state.query), contentWidth)),
		"",
	}

	if available < 1 {
		available = 1
	}
	// The rest of the box is fixed: border (2), the three header lines, the
	// blank line before the footer, the status line when there is one and
	// the two footer lines; the list takes the rows that are left.
	rows := available - 2 - len(head) - 3
	if state.status != "" {
		rows--
	}
	if rows < 1 {
		rows = 1
	}

	tail := []string{""}
	if state.status != "" {
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		tail = append(tail, style.Render(truncateEnd(
			stripControlSequences(state.status), contentWidth)))
	}

	switch state.mode {
	case sessionsRename:
		tail = append(tail, m.theme.accent.Render(truncateEnd(
			"rename: "+stripControlSequences(state.renameBuf), contentWidth)))
		tail = append(tail, m.footerStyle(truncateEnd("[enter] save  [esc] cancel", contentWidth)))

	case sessionsConfirmDelete:
		label := state.pendingDelete
		for _, summary := range state.summaries {
			if summary.ID == state.pendingDelete {
				label = summaryLabel(summary)
				break
			}
		}
		tail = append(tail, m.theme.errText.Render(truncateEnd(
			fmt.Sprintf("delete %s? [y]es [n]o", label), contentWidth)))
		tail = append(tail, m.footerStyle(truncateEnd("[y] yes  [n] no  [esc] cancel", contentWidth)))

	default:
		footer := "[enter] resume  [ctrl+r] rename  [esc] close"
		if len(state.summaries) > rows {
			footer = fmt.Sprintf("%s · %d/%d", footer, state.selected+1, len(state.summaries))
		}
		tail = append(tail, m.footerStyle(truncateEnd(footer, contentWidth)))
		tail = append(tail, m.footerStyle(truncateEnd("[ctrl+a] archive  [ctrl+p] pin  [ctrl+d] delete", contentWidth)))
	}

	content := append([]string{}, head...)
	scroll := adjustSessionsScroll(state, rows, len(state.summaries))
	if len(state.summaries) == 0 {
		content = append(content, m.theme.dim.Render(truncateEnd("no sessions match", contentWidth)))
	} else {
		end := scroll + rows
		if end > len(state.summaries) {
			end = len(state.summaries)
		}
		for i := scroll; i < end; i++ {
			content = append(content, m.sessionsRow(i, state.summaries[i], contentWidth))
		}
	}
	content = append(content, tail...)

	return boxLines(m.theme.box, content, width)
}

// sessionsFilterLine renders the filter line, with a placeholder when the
// query is empty.
func sessionsFilterLine(query string) string {
	if query == "" {
		return "filter: type to filter…"
	}
	return "filter: " + stripControlSequences(query)
}

// fitCell cuts a plain cell to width columns with an ellipsis and pads it
// to the exact column width, so the next column starts at a fixed place.
func fitCell(text string, width int) string {
	if width < 1 {
		return ""
	}
	text = truncateEnd(text, width)
	if pad := width - lipgloss.Width(text); pad > 0 {
		text += strings.Repeat(" ", pad)
	}
	return text
}

// sessionsTitleCell composes the markers and the label of a row inside
// the fixed title column. Markers are kept whole when they fit; the label
// takes what is left and is cut with an ellipsis.
func sessionsTitleCell(label string, markers []string, width int) string {
	var parts []string
	used := 0
	for _, marker := range markers {
		sep := 0
		if len(parts) > 0 {
			sep = 1
		}
		cost := sep + lipgloss.Width(marker)
		if used+cost > width {
			continue
		}
		parts = append(parts, marker)
		used += cost
	}
	if label != "" {
		sep := 0
		if len(parts) > 0 {
			sep = 1
		}
		room := width - used - sep
		if room >= 1 {
			parts = append(parts, truncateEnd(label, room))
		}
	}
	return strings.Join(parts, " ")
}

// sessionsRow renders one row of the picker as exactly one visual line.
//
// The columns are fixed: the selection marker and the date cell are 18
// columns, the title cell has the width computed for the box, and the
// project cell starts at a fixed column when there is room for it. The
// date and the project stay muted even on the selected row; the marker
// and title carry the accent.
func (m *model) sessionsRow(index int, summary session.Summary, width int) string {
	marker := "  "
	selected := index == m.sessions.selected
	if selected {
		marker = "> "
	}

	date := summary.Updated.Local().Format("2006-01-02 15:04")
	label := summaryLabel(summary)

	var markerParts []string
	if summary.Pinned {
		markerParts = append(markerParts, "[pin]")
	}
	if summary.Archived {
		markerParts = append(markerParts, "[archived]")
	}
	if tabIndex := m.tabIndexBySessionID(summary.ID); tabIndex >= 0 {
		markerParts = append(markerParts, fmt.Sprintf("[tab %d]", tabIndex+1))
	}
	if current := m.currentSessionID(); current != "" && summary.ID == current {
		markerParts = append(markerParts, "(current)")
	}

	workdir := ""
	if summary.WorkDir != "" {
		if dir := filepath.Base(summary.WorkDir); dir != "." && dir != string(filepath.Separator) {
			workdir = dir
		}
	}

	if width < 1 {
		width = 1
	}
	const dateWidth = 16
	const prefixWidth = 2 + dateWidth
	const gap = 2
	if width <= prefixWidth+gap {
		plain := truncateEnd(marker+date, width)
		if selected && strings.HasPrefix(plain, "> ") {
			return m.theme.accent.Render("> ") + m.theme.dim.Render(plain[2:])
		}
		return m.theme.dim.Render(plain)
	}

	avail := width - prefixWidth - gap
	titleWidth := avail
	projectWidth := 0
	if avail >= 60 {
		// The project column starts at its base width and grows with the
		// room beyond the threshold; the title column stays flexible and
		// is truncated first.
		projectWidth = 18
		if extra := avail - 60; extra > 0 {
			projectWidth += extra / 2
		}
		if projectWidth > 40 {
			projectWidth = 40
		}
		titleWidth = avail - gap - projectWidth
	}
	if titleWidth < 1 {
		titleWidth = 1
	}

	title := sessionsTitleCell(label, markerParts, titleWidth)
	project := ""
	if projectWidth > 0 {
		project = fitCell(workdir, projectWidth)
	}

	var b strings.Builder
	if selected {
		b.WriteString(m.theme.accent.Render(marker))
	} else {
		b.WriteString(m.theme.dim.Render(marker))
	}
	b.WriteString(m.theme.dim.Render(date))
	b.WriteString(m.theme.screen.Render("  "))
	titleStyled := fitCell(title, titleWidth)
	switch {
	case selected:
		b.WriteString(m.theme.accent.Render(titleStyled))
	case summary.Archived:
		b.WriteString(m.theme.dim.Render(titleStyled))
	default:
		b.WriteString(m.theme.text.Render(titleStyled))
	}
	if projectWidth > 0 {
		b.WriteString(m.theme.screen.Render("  "))
		b.WriteString(m.theme.dim.Render(project))
	}
	return b.String()
}

// currentSessionID is the identifier of the session on screen: the session
// of the active tab. The options keep the identifier of the first session
// as a fallback for a model built without a tab.
func (m *model) currentSessionID() string {
	if m.tab != nil {
		if id := m.tabSessionID(m.tab); id != "" {
			return id
		}
	}
	if m.opts.CurrentSessionID != "" {
		return m.opts.CurrentSessionID
	}
	return m.opts.SessionID
}

// summaryLabel is the one-line display label of a session: its name, or
// its title when it has no name.
func summaryLabel(summary session.Summary) string {
	label := summary.Name
	if label == "" {
		label = summary.Title
	}
	label = strings.Join(strings.Fields(stripControlSequences(label)), " ")
	if label == "" {
		label = "(untitled)"
	}
	return label
}

// adjustSessionsScroll moves the window so the selection stays visible.
func adjustSessionsScroll(state *sessionsState, rows, total int) int {
	scroll := state.scroll
	if state.selected < scroll {
		scroll = state.selected
	}
	if state.selected >= scroll+rows {
		scroll = state.selected - rows + 1
	}
	if maxScroll := total - rows; scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	state.scroll = scroll
	return scroll
}

// dropLastRune removes the last character of a text.
func dropLastRune(text string) string {
	runes := []rune(text)
	if len(runes) == 0 {
		return text
	}
	return string(runes[:len(runes)-1])
}
