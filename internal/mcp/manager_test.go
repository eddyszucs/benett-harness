// Copyright of the file: the tests of the manager of the MCP servers.

package mcp

import (
	"context"
	"strings"
	"testing"
)

func TestManagerStartsTheServersAndRegistersTheirTools(t *testing.T) {
	registry := newTestRegistry()
	manager := NewManager([]Server{helperServer(t, "modern")}, registry, nil)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	names := registry.Names()
	if len(names) != 1 || names[0] != "helper/echo" {
		t.Fatalf("the tools = %v, want [helper/echo]", names)
	}

	// The tool of the server is callable.
	tool, ok := registry.Get("helper/echo")
	if !ok {
		t.Fatal("the tool of the server is not registered")
	}

	out, err := tool.Run(context.Background(), map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "echo: hi" {
		t.Errorf("the result = %q, want %q", out, "echo: hi")
	}

	if len(manager.Failures()) != 0 {
		t.Errorf("the failures = %v, want none", manager.Failures())
	}

	sessions := manager.Sessions()
	if len(sessions) != 1 {
		t.Fatalf("the sessions = %v, want one", sessions)
	}
	if sessions[0].Name != "helper" || sessions[0].Tools != 1 {
		t.Errorf("the session = %+v, want the helper with one tool", sessions[0])
	}

	_ = manager.Close()
}

func TestManagerReportsAServerThatDidNotComeUp(t *testing.T) {
	registry := newTestRegistry()

	broken := helperServer(t, "broken")
	broken.Name = "broken"

	manager := NewManager([]Server{broken, helperServer(t, "modern")}, registry, nil)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	failures := manager.Failures()
	if len(failures) != 1 {
		t.Fatalf("the failures = %v, want one", failures)
	}
	if !strings.Contains(failures[0].Error(), "broken") {
		t.Errorf("the failure = %q, want it to name the server", failures[0])
	}

	// The other server still came up: one broken server does not stop
	// the session.
	names := registry.Names()
	if len(names) != 1 || names[0] != "helper/echo" {
		t.Fatalf("the tools = %v, want the tools of the server that came up", names)
	}

	_ = manager.Close()
}

func TestManagerSkipsADisabledServer(t *testing.T) {
	registry := newTestRegistry()

	disabled := helperServer(t, "modern")
	disabled.Disabled = true

	manager := NewManager([]Server{disabled}, registry, nil)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if len(registry.Names()) != 0 {
		t.Errorf("the tools = %v, want none", registry.Names())
	}
	if len(manager.Failures()) != 0 {
		t.Errorf("the failures = %v, want none", manager.Failures())
	}
}

func TestManagerStartsTheServersOnlyOnce(t *testing.T) {
	registry := newTestRegistry()
	manager := NewManager([]Server{helperServer(t, "modern")}, registry, nil)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// The second start did not register the tools a second time: the
	// registry refuses a duplicate name, and the failure would be
	// reported.
	if len(manager.Failures()) != 0 {
		t.Errorf("the failures = %v, want none", manager.Failures())
	}

	_ = manager.Close()
}
