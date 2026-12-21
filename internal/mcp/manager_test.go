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
	safeName := providerToolName("helper", "echo")
	if len(names) != 1 || names[0] != safeName {
		t.Fatalf("the tools = %v, want [%s]", names, safeName)
	}

	// The tool of the server is callable by its wire-safe name, while its
	// permission rules keep the documented server/tool spelling.
	tool, ok := registry.Get(safeName)
	if !ok {
		t.Fatal("the tool of the server is not registered")
	}
	if got := tool.(interface{ PermissionName() string }).PermissionName(); got != "helper/echo" {
		t.Errorf("permission name = %q, want helper/echo", got)
	}

	out, err := tool.Run(context.Background(), map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// The output of a tool of a server is fenced: it is the text of a
	// third party and the model has to know it is data.
	if !strings.Contains(out, "echo: hi") {
		t.Errorf("the result = %q, want it to hold the output of the tool", out)
	}
	if !strings.HasPrefix(out, `<mcp_output server="helper" tool="echo">`) {
		t.Errorf("the result = %q, want the fence of the harness around it", out)
	}
	if !strings.HasSuffix(out, "</mcp_output>") {
		t.Errorf("the result = %q, want the fence of the harness closed", out)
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
	if len(names) != 1 || names[0] != providerToolName("helper", "echo") {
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

func TestManagerCallToolResolvesANamespacedServerName(t *testing.T) {
	server := helperServer(t, "modern")
	server.Name = "my-plugin/helper"

	manager := NewManager([]Server{server}, newTestRegistry(), nil)
	defer manager.Close()

	out, failed, err := manager.CallTool(context.Background(), "my-plugin/helper/echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if failed {
		t.Errorf("CallTool reported an error result: %s", out)
	}
	if !strings.Contains(out, "echo: hi") {
		t.Errorf("the result = %q, want the echo of the helper", out)
	}
}

func TestResolveToolPrefersTheLongestServerName(t *testing.T) {
	short := &session{server: Server{Name: "my-plugin"}}
	long := &session{server: Server{Name: "my-plugin/helper"}}

	target, tool := resolveTool([]*session{short, long}, "my-plugin/helper/echo")
	if target != long || tool != "echo" {
		t.Errorf("resolveTool = (%v, %q), want the long server and echo", target, tool)
	}
	target, tool = resolveTool([]*session{long, short}, "my-plugin/echo")
	if target != short || tool != "echo" {
		t.Errorf("resolveTool = (%v, %q), want the short server and echo", target, tool)
	}
	if target, _ := resolveTool([]*session{short}, "other/echo"); target != nil {
		t.Errorf("resolveTool matched %v, want nil", target)
	}
}
