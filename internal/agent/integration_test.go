package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// scriptedProvider replays scripted responses and records the requests it
// was given, so the test can assert on what the model actually saw.
type scriptedProvider struct {
	responses []*provider.Response
	index     int
	requests  []provider.Request
}

// Name implements provider.Provider.
func (p *scriptedProvider) Name() string { return "scripted" }

// Complete implements provider.Provider.
func (p *scriptedProvider) Complete(_ context.Context, req provider.Request) (*provider.Response, error) {
	p.requests = append(p.requests, req)
	if p.index >= len(p.responses) {
		return nil, errors.New("scripted provider: no scripted response left")
	}
	resp := p.responses[p.index]
	p.index++
	return resp, nil
}

// ContextWindow implements provider.Provider.
func (p *scriptedProvider) ContextWindow(string) int { return 1000 }

// allowAll approves every tool call.
type allowAll struct{}

// Decide implements permission.Manager.
func (allowAll) Decide(context.Context, permission.ToolCall) (permission.Decision, error) {
	return permission.Allow, nil
}

// Remember implements permission.Manager.
func (allowAll) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

// denyAll refuses every tool call.
type denyAll struct{}

// Decide implements permission.Manager.
func (denyAll) Decide(context.Context, permission.ToolCall) (permission.Decision, error) {
	return permission.Deny, nil
}

// Remember implements permission.Manager.
func (denyAll) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

// toolUseResponse builds a response that asks for one tool call.
func toolUseResponse(id, name string, input map[string]any) *provider.Response {
	return &provider.Response{
		Content: []provider.Content{{
			Type:  provider.BlockToolUse,
			ID:    id,
			Name:  name,
			Input: input,
		}},
		StopReason: "tool_use",
	}
}

// finalResponse builds the response that ends the conversation.
func finalResponse(text string) *provider.Response {
	return &provider.Response{
		Content:    []provider.Content{{Type: provider.BlockText, Text: text}},
		StopReason: "end_turn",
	}
}

// lastToolResult returns the tool result block the loop fed back to the model.
func lastToolResult(t *testing.T, req provider.Request) provider.Content {
	t.Helper()

	if len(req.Messages) == 0 {
		t.Fatal("the request carries no messages")
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != provider.RoleTool {
		t.Fatalf("the last message role = %q, want %q", last.Role, provider.RoleTool)
	}
	if len(last.Content) == 0 {
		t.Fatal("the tool result message carries no content")
	}
	return last.Content[0]
}

func TestLoopWritesAFileThroughTheRealTool(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")

	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{
			"path":    path,
			"content": "hello\n",
		}),
		finalResponse("the file is written"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewWriteFile()),
		Permission: allowAll{},
		Model:      "test-model",
	})

	resp, err := loop.Run(context.Background(), "write the file")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "the file is written" {
		t.Errorf("text = %q, want %q", resp.Text(), "the file is written")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the file was not written: %v", err)
	}
	if string(data) != "hello\n" {
		t.Errorf("file content = %q, want %q", data, "hello\n")
	}

	if len(prov.requests) != 2 {
		t.Fatalf("the provider was called %d times, want 2", len(prov.requests))
	}
	if got := len(prov.requests[1].Messages); got != 3 {
		t.Fatalf("the second request carries %d messages, want 3 (user, assistant, tool result)", got)
	}

	result := lastToolResult(t, prov.requests[1])
	if result.ToolUseID != "call-1" {
		t.Errorf("tool result id = %q, want call-1", result.ToolUseID)
	}
	if result.IsError {
		t.Error("the tool result is marked as an error")
	}
	if !strings.Contains(result.Text, path) {
		t.Errorf("tool result = %q, want it to mention the written file", result.Text)
	}
}

func TestLoopReadsAFileThroughTheRealTool(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "in.txt")
	if err := os.WriteFile(path, []byte("first\nsecond\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "read_file", map[string]any{"path": path}),
		finalResponse("the file is read"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewReadFile()),
		Permission: allowAll{},
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "read the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(prov.requests) != 2 {
		t.Fatalf("the provider was called %d times, want 2", len(prov.requests))
	}

	result := lastToolResult(t, prov.requests[1])
	if result.IsError {
		t.Fatalf("the tool result is an error: %q", result.Text)
	}
	if !strings.Contains(result.Text, "first") || !strings.Contains(result.Text, "second") {
		t.Errorf("tool result = %q, want it to carry the content of the file", result.Text)
	}
}

func TestLoopReportsAFailedToolToTheModel(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.txt")

	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "read_file", map[string]any{"path": missing}),
		finalResponse("the file does not exist"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewReadFile()),
		Permission: allowAll{},
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "read the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	result := lastToolResult(t, prov.requests[1])
	if !result.IsError {
		t.Error("the failed tool was not reported to the model as an error")
	}
	if result.Text == "" {
		t.Error("the error message is empty")
	}
}

func TestLoopReportsADeniedToolCallToTheModel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "denied.txt")

	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{
			"path":    path,
			"content": "hello\n",
		}),
		finalResponse("understood"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewWriteFile()),
		Permission: denyAll{},
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "write the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the file exists although the permission layer denied the call: %v", err)
	}

	result := lastToolResult(t, prov.requests[1])
	if !result.IsError {
		t.Error("the denial was not reported to the model as an error")
	}
	if !strings.Contains(result.Text, "permission denied") {
		t.Errorf("tool result = %q, want it to say that the call was denied", result.Text)
	}
}
