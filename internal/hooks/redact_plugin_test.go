package hooks

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Assembled at run time so no secret-shaped literal stands in the tree
// (the repository rule for fixtures; the scanner refuses the literal).
var testSecret = "sk-ant-" + "api03-" + strings.Repeat("A", 24) + "0123456789"

// secretRequest returns a request whose every free-text field carries the
// secret, so a payload that leaks any of them is caught.
func secretRequest(event Event) Request {
	return Request{
		Event:      event,
		ToolName:   "read_file",
		ToolInput:  map[string]any{"path": "config.json", "api_key": testSecret, "nested": map[string]any{"list": []any{testSecret, "harmless"}}},
		ToolOutput: "opened with " + testSecret,
		Prompt:     "use " + testSecret,
		Brief:      "brief with " + testSecret,
		Result:     "failed: " + testSecret,
		Reason:     "because " + testSecret,
		Category:   "shell " + testSecret,
		Trigger:    "auto " + testSecret,
		Kind:       "plan " + testSecret,
		AgentName:  "agent " + testSecret,
		SessionID:  "session-1",
		WorkDir:    "demo",
	}
}

func TestAPluginHookReceivesARedactedPayload(t *testing.T) {
	req := secretRequest(EventPostToolUse)
	originalInput := req.ToolInput

	executor := NewExecutor([]Hook{{
		Event:   EventPostToolUse,
		Command: catCommand(),
		Source:  SourcePlugin,
		Plugin:  "web",
	}}, nil)

	outcomes := executor.Fire(context.Background(), req)
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times, want 1", len(outcomes))
	}
	if strings.Contains(outcomes[0].Output, testSecret) {
		t.Fatalf("the plugin hook received the secret:\n%s", outcomes[0].Output)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(outcomes[0].Output), &payload); err != nil {
		t.Fatalf("the hook did not read a JSON payload: %v\n%s", err, outcomes[0].Output)
	}
	for _, field := range []string{"tool_response", "prompt", "brief", "result", "reason", "category", "trigger", "kind", "agent_name"} {
		got, _ := payload[field].(string)
		if !strings.Contains(got, "[REDACTED]") {
			t.Errorf("%s = %q, want the redaction marker", field, got)
		}
	}
	input, ok := payload["tool_input"].(map[string]any)
	if !ok {
		t.Fatalf("tool_input = %v, want a map", payload["tool_input"])
	}
	if input["api_key"] != "[REDACTED]" {
		t.Errorf("tool_input.api_key = %v, want [REDACTED]", input["api_key"])
	}
	nested, _ := input["nested"].(map[string]any)
	list, _ := nested["list"].([]any)
	if len(list) != 2 || list[0] != "[REDACTED]" || list[1] != "harmless" {
		t.Errorf("tool_input.nested.list = %v, want [REDACTED] and harmless", list)
	}

	// The caller keeps its own copy of the arguments.
	if originalInput["api_key"] != testSecret {
		t.Errorf("the request was mutated: api_key = %v", originalInput["api_key"])
	}
}

func TestAUserHookReceivesTheRawPayload(t *testing.T) {
	executor := NewExecutor([]Hook{{
		Event:   EventPostToolUse,
		Command: catCommand(),
		Source:  SourceUser,
	}}, nil)

	outcomes := executor.Fire(context.Background(), secretRequest(EventPostToolUse))
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times, want 1", len(outcomes))
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(outcomes[0].Output), &payload); err != nil {
		t.Fatalf("the hook did not read a JSON payload: %v\n%s", err, outcomes[0].Output)
	}
	if payload["tool_response"] != "opened with "+testSecret {
		t.Errorf("tool_response = %v, want the raw output", payload["tool_response"])
	}
	input, _ := payload["tool_input"].(map[string]any)
	if input["api_key"] != testSecret {
		t.Errorf("tool_input.api_key = %v, want the raw secret", input["api_key"])
	}
}

func TestAPluginMCPHookReceivesARedactedPayload(t *testing.T) {
	var calledArgs map[string]any
	executor := NewExecutor([]Hook{{
		Event:  EventPostToolUse,
		MCP:    "security/scan",
		Source: SourcePlugin,
		Plugin: "web",
	}}, nil)
	executor.MCPFunc = func(_ context.Context, serverTool string, args map[string]any) (string, bool, error) {
		calledArgs = args
		return "ok", false, nil
	}

	outcomes := executor.Fire(context.Background(), secretRequest(EventPostToolUse))
	if len(outcomes) != 1 {
		t.Fatalf("the hook ran %d times, want 1", len(outcomes))
	}
	encoded, err := json.Marshal(calledArgs)
	if err != nil {
		t.Fatalf("encode the captured args: %v", err)
	}
	if strings.Contains(string(encoded), testSecret) {
		t.Fatalf("the plugin MCP handler received the secret: %s", encoded)
	}
	input, _ := calledArgs["tool_input"].(map[string]any)
	if input["api_key"] != "[REDACTED]" {
		t.Errorf("tool_input.api_key = %v, want [REDACTED]", input["api_key"])
	}
	if calledArgs["tool_response"] != "opened with [REDACTED]" {
		t.Errorf("tool_response = %v, want the redacted output", calledArgs["tool_response"])
	}
}

func TestAUserMCPHookReceivesTheRawPayload(t *testing.T) {
	var calledArgs map[string]any
	executor := NewExecutor([]Hook{{
		Event:  EventPostToolUse,
		MCP:    "security/scan",
		Source: SourceUser,
	}}, nil)
	executor.MCPFunc = func(_ context.Context, serverTool string, args map[string]any) (string, bool, error) {
		calledArgs = args
		return "ok", false, nil
	}

	executor.Fire(context.Background(), secretRequest(EventPostToolUse))
	input, _ := calledArgs["tool_input"].(map[string]any)
	if input["api_key"] != testSecret {
		t.Errorf("tool_input.api_key = %v, want the raw secret", input["api_key"])
	}
	if calledArgs["tool_response"] != "opened with "+testSecret {
		t.Errorf("tool_response = %v, want the raw output", calledArgs["tool_response"])
	}
}
