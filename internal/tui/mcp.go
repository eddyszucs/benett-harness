// The modal of the MCP servers: /mcp.
//
// It lists the configured MCP servers with their sign-in state and lets
// the user sign in to the selected remote server with the browser flow (a)
// or log out of it (l). The list is read-only state; signing in runs
// asynchronously and the row is refreshed when it finishes.
//
// The paste-the-code fallback of the sign-in is not offered here: the modal
// has no input line for a pasted code. A sign-in that cannot open the
// browser says to run `benett mcp auth <name>` in a terminal instead.

package tui

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// MCPAuthState is one MCP server as the /mcp modal shows it.
type MCPAuthState struct {
	// Name is the name of the server in the configuration.
	Name string

	// Type is "stdio" or "http".
	Type string

	// Endpoint is the URL of an HTTP server or the command line of a
	// stdio one.
	Endpoint string

	// Auth is "oauth", "static_header" or "none".
	Auth string

	// Status is "authenticated", "expired", "not_authenticated",
	// "static_header", "unreadable" or "none".
	Status string

	// ExpiresAt is when the access token expires. Zero when unknown.
	ExpiresAt time.Time

	// Disabled reports whether the server is switched off.
	Disabled bool
}

// mcpAuthDoneMsg carries the result of the asynchronous sign-in.
type mcpAuthDoneMsg struct {
	name string
	err  error
}

// mcpState is what the modal of the MCP servers shows.
type mcpState struct {
	// servers are the configured servers and their sign-in state.
	servers []MCPAuthState

	// selected is the index of the selected row.
	selected int

	// running is the name of the server being signed in to, empty when
	// no sign-in is in flight.
	running string

	// status is the last outcome of an action.
	status    string
	statusErr bool
}

// setStatus records the outcome of an action.
func (s *mcpState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// move moves the selection by delta rows, wrapping at both ends.
func (s *mcpState) move(delta int) {
	if len(s.servers) == 0 || delta == 0 {
		return
	}
	n := len(s.servers)
	s.selected = ((s.selected+delta)%n + n) % n
	s.setStatus("", false)
}

// clamp keeps the selection on an existing row.
func (s *mcpState) clamp() {
	if len(s.servers) == 0 {
		s.selected = 0
		return
	}
	if s.selected < 0 {
		s.selected = 0
	}
	if s.selected >= len(s.servers) {
		s.selected = len(s.servers) - 1
	}
}

// selectedServer returns the selected server, if any.
func (s *mcpState) selectedServer() (MCPAuthState, bool) {
	if s == nil || len(s.servers) == 0 || s.selected < 0 || s.selected >= len(s.servers) {
		return MCPAuthState{}, false
	}
	return s.servers[s.selected], true
}

// parseMCPCommand reports whether a prompt is the /mcp command.
func parseMCPCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "mcp"
}

// openMCP opens the MCP servers modal for the active tab.
func (m *model) openMCP() (tea.Model, tea.Cmd) {
	t := m.tab
	if t == nil || t.mcpServersFn == nil {
		m.conv.addNote("the MCP panel was not opened: MCP servers are not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.mcp = &mcpState{servers: t.mcpServersFn()}
	m.mcp.clamp()
	m.input.blur()
	return m, nil
}

// refreshMCP re-reads the servers of the session for the open modal.
func (m *model) refreshMCP() {
	state := m.mcp
	if state == nil {
		return
	}
	if t := m.tab; t != nil && t.mcpServersFn != nil {
		state.servers = t.mcpServersFn()
	}
	state.clamp()
}

// handleMCPKey handles the keys of the MCP servers modal.
func (m *model) handleMCPKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.mcp
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	case "esc":
		m.mcp = nil
		return m, m.input.focus()

	case "up", "k":
		state.move(-1)
	case "down", "j":
		state.move(1)

	case "a":
		return m.authSelectedMCP(state)

	case "l":
		m.logoutSelectedMCP(state)
	}
	return m, nil
}

// authSelectedMCP starts the browser sign-in of the selected server as an
// asynchronous command.
func (m *model) authSelectedMCP(state *mcpState) (tea.Model, tea.Cmd) {
	server, ok := state.selectedServer()
	if !ok {
		state.setStatus("no MCP server selected", true)
		return m, nil
	}
	if state.running != "" {
		state.setStatus(fmt.Sprintf("a sign-in to %s is already in flight", state.running), false)
		return m, nil
	}
	if server.Type != "http" && server.Auth == "none" {
		state.setStatus(fmt.Sprintf("%s is a local stdio server: nothing to sign in to", server.Name), true)
		return m, nil
	}
	t := m.tab
	if t == nil || t.mcpAuthFn == nil {
		state.setStatus("sign-in is not available in this session", true)
		return m, nil
	}

	state.running = server.Name
	state.setStatus(fmt.Sprintf("signing in to %s: complete the sign-in in the browser", server.Name), false)

	fn := t.mcpAuthFn
	name := server.Name
	ctx := m.ctx
	return m, func() tea.Msg {
		return mcpAuthDoneMsg{name: name, err: fn(ctx, name)}
	}
}

// logoutSelectedMCP removes the stored sign-in of the selected server and
// refreshes the list.
func (m *model) logoutSelectedMCP(state *mcpState) {
	server, ok := state.selectedServer()
	if !ok {
		state.setStatus("no MCP server selected", true)
		return
	}
	t := m.tab
	if t == nil || t.mcpLogoutFn == nil {
		state.setStatus("logout is not available in this session", true)
		return
	}
	if err := t.mcpLogoutFn(server.Name); err != nil {
		state.setStatus(fmt.Sprintf("logout failed: %v", err), true)
		return
	}
	state.setStatus("logged out "+server.Name, false)
	m.refreshMCP()
}

// mcpBodyHeight is how many rows the modal may use.
func (m *model) mcpBodyHeight() int {
	height := m.availableHeight() - 10
	if height < 1 {
		height = 1
	}
	return height
}

// mcpAuthLabel renders the sign-in state of a row.
func mcpAuthLabel(server MCPAuthState) string {
	switch server.Status {
	case "authenticated":
		if !server.ExpiresAt.IsZero() {
			return "authenticated (expires " + server.ExpiresAt.UTC().Format(time.RFC3339) + ")"
		}
		return "authenticated"
	case "expired":
		return "expired"
	case "not_authenticated":
		return "not authenticated"
	case "static_header":
		return "static header"
	case "unreadable":
		return "unreadable sign-in"
	default:
		return "none"
	}
}

// mcpBox renders the modal of the MCP servers.
func (m *model) mcpBox(width int) []string {
	state := m.mcp
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render(truncateEnd("MCP servers", contentWidth))}
	content = append(content, "")

	if len(state.servers) == 0 {
		content = append(content, m.theme.dim.Render(truncateEnd(
			"no MCP servers configured — add one with benett mcp add <name> <url>", contentWidth)))
	} else {
		lines := make([]string, len(state.servers))
		selectedLine := 0
		for i, server := range state.servers {
			marker := "  "
			style := m.theme.assistant
			if i == state.selected {
				marker = "> "
				style = m.theme.accent
				selectedLine = i
			}
			name := stripControlSequences(server.Name)
			if server.Disabled {
				name += " (disabled)"
			}
			line := fmt.Sprintf("%s%s  %s  %s  %s",
				marker,
				name,
				stripControlSequences(server.Type),
				stripControlSequences(server.Endpoint),
				mcpAuthLabel(server),
			)
			lines[i] = style.Render(truncateEnd(line, contentWidth))
		}

		height := m.mcpBodyHeight()
		if len(lines) > height {
			start := 0
			if selectedLine >= height {
				start = selectedLine - height + 1
			}
			if start+height > len(lines) {
				start = len(lines) - height
			}
			lines = lines[start : start+height]
			lines = append(lines, m.theme.dim.Render(truncateEnd(
				fmt.Sprintf("lines %d–%d of %d", start+1, start+height, len(state.servers)), contentWidth)))
		}
		content = append(content, lines...)
	}
	content = append(content, "")

	if state.running != "" {
		content = append(content, m.theme.dim.Render(truncateEnd(
			"signing in to "+stripControlSequences(state.running)+"… (browser sign-in; paste fallback: run benett mcp auth in a terminal)", contentWidth)))
	}
	if state.status != "" {
		style := m.theme.dim
		if state.statusErr {
			style = m.theme.failure
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}
	content = append(content,
		m.theme.accent.Render("[esc]")+" "+m.theme.dim.Render("close")+"   "+
			m.theme.accent.Render("[up/down]")+" "+m.theme.dim.Render("select")+"   "+
			m.theme.accent.Render("[a]")+" "+m.theme.dim.Render("sign in")+"   "+
			m.theme.accent.Render("[l]")+" "+m.theme.dim.Render("log out"))

	return boxLines(m.theme.box, content, width)
}
