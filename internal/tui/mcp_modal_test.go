package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func testMCPServers() []MCPAuthState {
	return []MCPAuthState{
		{
			Name:      "docs",
			Type:      "http",
			Endpoint:  "https://docs.example/mcp",
			Auth:      "oauth",
			Status:    "authenticated",
			ExpiresAt: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC),
		},
		{
			Name:     "pending",
			Type:     "http",
			Endpoint: "https://pending.example/mcp",
			Auth:     "oauth",
			Status:   "not_authenticated",
		},
		{
			Name:     "static",
			Type:     "http",
			Endpoint: "https://static.example/mcp",
			Auth:     "static_header",
			Status:   "static_header",
		},
		{
			Name:     "local",
			Type:     "stdio",
			Endpoint: "node server.js",
			Auth:     "none",
			Status:   "none",
		},
	}
}

func TestMCPModalOpensAndRenders(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.mcpServersFn = testMCPServers

	sendPrompt(t, m, "/mcp")
	if m.mcp == nil {
		t.Fatal("the MCP modal did not open")
	}
	if m.running {
		t.Error("the MCP modal raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt holds %q after opening the modal", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/mcp" {
		t.Errorf("history = %v, want /mcp kept", m.input.history)
	}

	box := strings.Join(m.mcpBox(120), "\n")
	for _, want := range []string{
		"MCP servers",
		"docs",
		"https://docs.example/mcp",
		"authenticated (expires 2027-01-02T03:04:05Z)",
		"pending",
		"not authenticated",
		"static",
		"static header",
		"local",
		"node server.js",
		"none",
		"[a]", "sign in",
		"[l]", "log out",
		"[esc]", "close",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the MCP modal does not show %q:\n%s", want, box)
		}
	}

	view := m.View()
	if !strings.Contains(view, "MCP servers") {
		t.Errorf("the screen does not draw the MCP modal:\n%s", view)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.mcp != nil {
		t.Error("escape did not close the MCP modal")
	}
}

// The footer of the MCP modal is truncated to the content width at narrow
// terminals instead of wrapping into extra rows or overflowing the box.
func TestMCPModalFooterFitsNarrowWidths(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.mcpServersFn = func() []MCPAuthState {
		return []MCPAuthState{{Name: "docs", Type: "http", Endpoint: "https://docs.example/mcp", Auth: "oauth", Status: "authenticated"}}
	}
	sendPrompt(t, m, "/mcp")

	for _, width := range []int{24, 40, 80} {
		box := m.mcpBox(width)
		foundFooter := false
		for i, line := range box {
			plain := stripControlSequences(line)
			if w := lipgloss.Width(line); w > width {
				t.Errorf("width %d: box line %d is %d columns wide: %q", width, i+1, w, plain)
			}
			if strings.Contains(plain, "[esc]") {
				foundFooter = true
				if w := lipgloss.Width(line); w > width {
					t.Errorf("width %d: the footer is %d columns wide: %q", width, w, plain)
				}
			}
		}
		if !foundFooter {
			t.Errorf("width %d: the footer is missing:\n%s", width, strings.Join(box, "\n"))
		}
	}
}

func TestMCPModalIsAllowedWhileRunning(t *testing.T) {
	m := newTestModel(t)
	m.mcpServersFn = testMCPServers
	m.running = true

	sendPrompt(t, m, "/mcp")
	if m.mcp == nil {
		t.Fatal("the MCP modal did not open while a request is running")
	}
	if !m.running {
		t.Error("opening the MCP modal changed the running flag")
	}
}

func TestMCPModalSignInRunsAsynchronously(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	authenticated := false
	authCalls := 0
	m.mcpServersFn = func() []MCPAuthState {
		state := MCPAuthState{Name: "pending", Type: "http", Endpoint: "https://pending.example/mcp", Auth: "oauth", Status: "not_authenticated"}
		if authenticated {
			state.Status = "authenticated"
			state.ExpiresAt = time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
		}
		return []MCPAuthState{state}
	}
	m.mcpAuthFn = func(ctx context.Context, name string) error {
		authCalls++
		if ctx == nil {
			t.Error("the auth function got a nil context")
		}
		if name != "pending" {
			t.Errorf("the auth function got %q, want pending", name)
		}
		authenticated = true
		return nil
	}

	sendPrompt(t, m, "/mcp")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if cmd == nil {
		t.Fatal("pressing a returned no command")
	}
	if m.mcp.running != "pending" {
		t.Errorf("running = %q, want pending while the sign-in is in flight", m.mcp.running)
	}
	if authCalls != 0 {
		t.Errorf("the auth function ran synchronously %d times", authCalls)
	}

	// A second a while the first is in flight does not start another.
	_, cmdAgain := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if cmdAgain != nil {
		t.Error("a second sign-in started while one was in flight")
	}

	msg := cmd()
	done, ok := msg.(mcpAuthDoneMsg)
	if !ok {
		t.Fatalf("the command returned %T, want mcpAuthDoneMsg", msg)
	}
	if done.name != "pending" || done.err != nil {
		t.Errorf("the done message = %+v", done)
	}
	if authCalls != 1 {
		t.Errorf("auth calls = %d, want 1", authCalls)
	}

	m.Update(msg)
	if m.mcp.running != "" {
		t.Errorf("running = %q after the sign-in finished", m.mcp.running)
	}
	box := strings.Join(m.mcpBox(120), "\n")
	if !strings.Contains(box, "signed in to pending") {
		t.Errorf("the modal does not report the sign-in:\n%s", box)
	}
	if !strings.Contains(box, "authenticated (expires 2027-01-02T03:04:05Z)") {
		t.Errorf("the row was not refreshed after the sign-in:\n%s", box)
	}
}

func TestMCPModalSignInFailureIsShown(t *testing.T) {
	m := newTestModel(t)
	m.mcpServersFn = func() []MCPAuthState {
		return []MCPAuthState{{Name: "pending", Type: "http", Endpoint: "https://pending.example/mcp", Auth: "oauth", Status: "not_authenticated"}}
	}
	m.mcpAuthFn = func(context.Context, string) error {
		return errors.New("could not open a browser: run benett mcp auth pending in a terminal")
	}

	sendPrompt(t, m, "/mcp")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if cmd == nil {
		t.Fatal("pressing a returned no command")
	}
	m.Update(cmd())

	box := strings.Join(m.mcpBox(120), "\n")
	if !strings.Contains(box, "sign-in failed") || !strings.Contains(box, "benett mcp auth pending") {
		t.Errorf("the failure and its hint are not shown:\n%s", box)
	}
	if m.mcp.running != "" {
		t.Errorf("running = %q after a failed sign-in", m.mcp.running)
	}
}

func TestMCPModalLogout(t *testing.T) {
	m := newTestModel(t)
	authenticated := true
	loggedOut := ""
	m.mcpServersFn = func() []MCPAuthState {
		status := "not_authenticated"
		if authenticated {
			status = "authenticated"
		}
		return []MCPAuthState{{Name: "docs", Type: "http", Endpoint: "https://docs.example/mcp", Auth: "oauth", Status: status}}
	}
	m.mcpLogoutFn = func(name string) error {
		loggedOut = name
		authenticated = false
		return nil
	}

	sendPrompt(t, m, "/mcp")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("l")})
	if loggedOut != "docs" {
		t.Errorf("logout called with %q, want docs", loggedOut)
	}
	box := strings.Join(m.mcpBox(120), "\n")
	if !strings.Contains(box, "logged out docs") {
		t.Errorf("the modal does not report the logout:\n%s", box)
	}
	if !strings.Contains(box, "not authenticated") {
		t.Errorf("the row was not refreshed after the logout:\n%s", box)
	}

	// A failed logout is reported and the error is not swallowed.
	m.mcpLogoutFn = func(string) error { return errors.New("disk full") }
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("l")})
	box = strings.Join(m.mcpBox(120), "\n")
	if !strings.Contains(box, "logout failed") || !strings.Contains(box, "disk full") {
		t.Errorf("the failed logout is not reported:\n%s", box)
	}
}

func TestMCPModalStdioServerHasNothingToSignInTo(t *testing.T) {
	m := newTestModel(t)
	called := false
	m.mcpServersFn = func() []MCPAuthState {
		return []MCPAuthState{{Name: "local", Type: "stdio", Endpoint: "node server.js", Auth: "none", Status: "none"}}
	}
	m.mcpAuthFn = func(context.Context, string) error {
		called = true
		return nil
	}

	sendPrompt(t, m, "/mcp")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if cmd != nil {
		t.Error("signing in to a stdio server started a command")
	}
	if called {
		t.Error("the auth function was called for a stdio server")
	}
	box := strings.Join(m.mcpBox(120), "\n")
	if !strings.Contains(box, "nothing to sign in to") {
		t.Errorf("the refusal is not shown:\n%s", box)
	}
}

func TestMCPModalMovementAndSelection(t *testing.T) {
	m := newTestModel(t)
	servers := []MCPAuthState{
		{Name: "one", Type: "http", Endpoint: "https://one.example/mcp", Auth: "oauth", Status: "not_authenticated"},
		{Name: "two", Type: "http", Endpoint: "https://two.example/mcp", Auth: "oauth", Status: "not_authenticated"},
	}
	signed := ""
	m.mcpServersFn = func() []MCPAuthState { return servers }
	m.mcpAuthFn = func(_ context.Context, name string) error {
		signed = name
		return nil
	}

	sendPrompt(t, m, "/mcp")
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.mcp.selected != 1 {
		t.Fatalf("selected = %d after down, want 1", m.mcp.selected)
	}
	// Wrapping from the last row to the first.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.mcp.selected != 0 {
		t.Errorf("selected = %d after wrapping, want 0", m.mcp.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.mcp.selected != 1 {
		t.Errorf("selected = %d after up, want 1", m.mcp.selected)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if cmd == nil {
		t.Fatal("pressing a returned no command")
	}
	m.Update(cmd())
	if signed != "two" {
		t.Errorf("signed in to %q, want the selected server two", signed)
	}
}

func TestMCPModalUnavailableAndShadowing(t *testing.T) {
	t.Run("not available", func(t *testing.T) {
		m := newTestModel(t)
		sendPrompt(t, m, "/mcp")
		if m.mcp != nil {
			t.Fatal("the modal opened without an MCP function")
		}
		view := strings.Join(m.conv.render(100, ""), "\n")
		if !strings.Contains(view, "MCP servers are not available") {
			t.Errorf("the refusal is not noted:\n%s", view)
		}
	})

	t.Run("a skill named mcp is shadowed", func(t *testing.T) {
		m := newTestModel(t)
		m.mcpServersFn = testMCPServers
		sendPrompt(t, m, "/mcp")
		if m.mcp == nil {
			t.Fatal("the builtin /mcp did not open over the skill")
		}
	})
}

func TestMCPHintAndHelp(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/mc")})
	hint := m.skillHint(120)
	if len(hint) != 1 || !strings.Contains(hint[0], "/mcp") {
		t.Errorf("skillHint = %v, want /mcp suggested", hint)
	}

	help := strings.Join(m.helpBox(160), "\n")
	if !strings.Contains(help, "/mcp") {
		t.Errorf("the help does not list /mcp:\n%s", help)
	}
}
