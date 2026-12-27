// The modal of the export dialog.
//
// /export saves the active tab's session as a portable document — Markdown
// for reading or JSON for tooling, optionally without the tool exchanges —
// to the clipboard or to a file. Everything that leaves the session goes
// through Store.Export, so it is scrubbed for known credential patterns
// on the way out; the footer says so in plain words, because the redaction
// is best-effort and not a guarantee that nothing secret remains.
//
// Like /fork and /sessions the dialog is not a turn: the prompt is cleared
// and kept in the history, and nothing enters the conversation or the
// transcript.

package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// exportDestination is where an export goes.
type exportDestination int

const (
	// exportClipboard copies the export to the system clipboard.
	exportClipboard exportDestination = iota

	// exportFile writes the export to a file.
	exportFile
)

// exportState is what the modal of the export dialog shows.
type exportState struct {
	// sessionID is the session being exported.
	sessionID string

	// format is the export format: "md" or "json".
	format string

	// includeTools keeps the tool calls and results in the export.
	includeTools bool

	// dest is where the export goes.
	dest exportDestination

	// editingPath reports that the path field of file mode has the
	// keyboard.
	editingPath bool

	// pathBuf is the path being typed in file mode.
	pathBuf string

	// status is the last result of an action, shown above the footer.
	status string

	// statusErr reports that the status is an error.
	statusErr bool
}

// parseExportCommand reports whether a prompt is the /export command.
func parseExportCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "export"
}

// setStatus records the result of an action.
func (s *exportState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// openExport opens the export dialog for the active tab's session.
//
// The same guard as /fork and /sessions: a request in flight keeps the
// transcript changing under the exporter, so the dialog waits for the run
// to end and the note says it was not opened.
func (m *model) openExport() (tea.Model, tea.Cmd) {
	if m.running {
		m.conv.addNote("the export dialog was not opened: a request is running")
		m.scroll = 0
		return m, nil
	}
	if m.opts.Sessions == nil {
		m.conv.addNote("the export dialog was not opened: no session store is available")
		m.scroll = 0
		return m, nil
	}
	id := m.currentSessionID()
	if id == "" {
		m.conv.addNote("the export dialog was not opened: the active tab has no session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.export = &exportState{
		sessionID:    id,
		format:       "md",
		includeTools: true,
		dest:         exportClipboard,
	}
	m.input.blur()
	return m, nil
}

// handleExportKey handles the keys of the export dialog.
//
// The modal owns the keyboard while it is open: escape closes it (or
// leaves the path field back to the choices) instead of quitting, and the
// letters choose the format, whether tools are included and the
// destination. While the path field edits, the letters belong to the path.
func (m *model) handleExportKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.export
	if state == nil {
		return m, nil
	}

	if msg.String() == "ctrl+c" {
		m.stop()
		return m, tea.Quit
	}

	if state.editingPath {
		switch msg.String() {
		case "esc":
			state.editingPath = false
			return m, nil

		case "enter":
			if strings.TrimSpace(state.pathBuf) == "" {
				state.setStatus("enter a path to write to", true)
				return m, nil
			}
			state.editingPath = false
			m.executeExport(state)
			return m, nil

		case "backspace", "ctrl+h":
			state.pathBuf = dropLastRune(state.pathBuf)
			return m, nil

		default:
			if msg.Type == tea.KeyRunes {
				state.pathBuf += string(msg.Runes)
			}
			return m, nil
		}
	}

	switch msg.String() {
	case "esc":
		m.export = nil
		return m, m.input.focus()

	case "m":
		state.format = "md"
		state.setStatus("", false)
		return m, nil

	case "j":
		state.format = "json"
		state.setStatus("", false)
		return m, nil

	case "t":
		state.includeTools = !state.includeTools
		state.setStatus("", false)
		return m, nil

	case "f":
		state.dest = exportFile
		state.editingPath = true
		state.setStatus("", false)
		return m, nil

	case "c":
		state.dest = exportClipboard
		state.editingPath = false
		state.setStatus("", false)
		return m, nil

	case "enter":
		if state.dest == exportFile {
			state.editingPath = true
			return m, nil
		}
		m.executeExport(state)
		return m, nil

	default:
		return m, nil
	}
}

// executeExport builds the export and sends it to the destination of the
// dialog, recording the result in its status line.
func (m *model) executeExport(state *exportState) {
	exported, err := m.opts.Sessions.Export(state.sessionID, session.ExportOptions{
		IncludeTools: state.includeTools,
	})
	if err != nil {
		state.setStatus(fmt.Sprintf("export failed: %v", err), true)
		return
	}

	var data []byte
	if state.format == "json" {
		data, err = exported.JSON()
		if err != nil {
			state.setStatus(fmt.Sprintf("export failed: %v", err), true)
			return
		}
	} else {
		data = []byte(exported.Markdown())
	}

	if state.dest == exportFile {
		path := strings.TrimSpace(state.pathBuf)
		if !filepath.IsAbs(path) {
			path = filepath.Join(m.workDir, path)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			state.setStatus(fmt.Sprintf("write failed: %v", err), true)
			return
		}
		state.setStatus(fmt.Sprintf("wrote %s (%d bytes)", path, len(data)), false)
		return
	}

	if m.copyText == nil {
		state.setStatus("copy failed: no clipboard is available", true)
		return
	}
	if err := m.copyText(string(data)); err != nil {
		state.setStatus(fmt.Sprintf("copy failed: %v", err), true)
		return
	}
	state.setStatus("copied to clipboard", false)
}

// exportBox renders the modal of the export dialog.
func (m *model) exportBox(width int) []string {
	state := m.export
	if state == nil {
		return nil
	}

	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Export session")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"from "+stripControlSequences(state.sessionID), contentWidth)))
	content = append(content, "")

	formatLabel := "Markdown (reading)"
	ext := "md"
	if state.format == "json" {
		formatLabel = "JSON (tooling)"
		ext = "json"
	}
	toolsLabel := "on"
	if !state.includeTools {
		toolsLabel = "off"
	}
	destLabel := "clipboard"
	if state.dest == exportFile {
		destLabel = "file"
	}
	plainChoices := fmt.Sprintf("format: %s   tools: %s   to: %s", formatLabel, toolsLabel, destLabel)
	if lipgloss.Width(plainChoices) > contentWidth {
		content = append(content, truncateEnd(plainChoices, contentWidth))
	} else {
		content = append(content,
			"format: "+m.theme.accent.Render(formatLabel)+
				"   tools: "+m.theme.accent.Render(toolsLabel)+
				"   to: "+m.theme.accent.Render(destLabel))
	}

	if state.dest == exportFile {
		path := stripControlSequences(state.pathBuf)
		if path == "" {
			path = "export-" + shortExportID(state.sessionID) + "." + ext + "  (type a path, relative to the workdir)"
		}
		content = append(content, truncateEnd("path: "+path, contentWidth))
	}

	if state.status != "" {
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(
			stripControlSequences(state.status), contentWidth)))
	}

	// The honest wording: the export was scrubbed for known credential
	// patterns, best-effort, never guaranteed clean.
	content = append(content, m.theme.dim.Render(truncateEnd(
		"scrubbed for known credential patterns (best-effort redaction)", contentWidth)))

	if state.editingPath {
		content = append(content, m.footerStyle(truncateEnd(
			"[enter] write  [backspace] edit path  [esc] back", contentWidth)))
	} else {
		content = append(content, m.footerStyle(truncateEnd(
			"[m] markdown  [j] json  [t] tools  [f] file  [c] clipboard", contentWidth)))
		content = append(content, m.footerStyle(truncateEnd(
			"[enter] export  [esc] close", contentWidth)))
	}

	return boxLines(m.theme.box, content, width)
}

// shortExportID is the short suffix of a session id used in a default
// export file name.
func shortExportID(id string) string {
	if len(id) > 4 {
		return id[len(id)-4:]
	}
	return id
}
