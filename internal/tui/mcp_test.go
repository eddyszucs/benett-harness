package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/mcp"
)

// TestTheHelpListsTheMCPServers checks that the help overlay says which
// MCP servers are there.
//
// The tools of a server are the tools of the model, and the user has to
// know which servers answer: a tool of a server the user forgot about is a
// tool the model may call.
func TestTheHelpListsTheMCPServers(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})

	m := newModel(context.Background(), Options{
		Loop: loop,
		MCPSessions: func() []mcp.Session {
			return []mcp.Session{
				{Name: "filesystem", Tools: 16, Version: mcp.VersionModern},
			}
		},
	})

	box := strings.Join(m.helpBox(80), "\n")

	if !strings.Contains(box, "MCP servers") {
		t.Errorf("the help does not have an MCP section:\n%s", box)
	}
	if !strings.Contains(box, "filesystem") {
		t.Errorf("the help does not name the server:\n%s", box)
	}
	if !strings.Contains(box, "16 tools") {
		t.Errorf("the help does not say how many tools the server has:\n%s", box)
	}
	if !strings.Contains(box, mcp.VersionModern) {
		t.Errorf("the help does not say which protocol the server speaks:\n%s", box)
	}
}

// TestTheHelpHasNoMCPSectionWithoutAServer checks that the help overlay
// does not have an empty MCP section.
func TestTheHelpHasNoMCPSectionWithoutAServer(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})

	m := newModel(context.Background(), Options{
		Loop: loop,
		MCPSessions: func() []mcp.Session {
			return nil
		},
	})

	if box := strings.Join(m.helpBox(80), "\n"); strings.Contains(box, "MCP servers") {
		t.Errorf("the help has an MCP section without any server:\n%s", box)
	}
}

// TestTheHelpSurvivesWithoutAnMCPManager checks that the help overlay does
// not break when there is no MCP server at all.
func TestTheHelpSurvivesWithoutAnMCPManager(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})

	m := newModel(context.Background(), Options{
		Loop: loop,
	})

	box := strings.Join(m.helpBox(80), "\n")
	if strings.Contains(box, "MCP servers") {
		t.Errorf("the help has an MCP section without any server:\n%s", box)
	}
}
