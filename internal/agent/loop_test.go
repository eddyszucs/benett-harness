package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// fakeProvider replays scripted responses.
type fakeProvider struct {
	responses []*provider.Response
	index     int
	requests  []provider.Request
}

// Name implements provider.Provider.
func (f *fakeProvider) Name() string { return "fake" }

// Complete implements provider.Provider.
func (f *fakeProvider) Complete(_ context.Context, req provider.Request) (*provider.Response, error) {
	f.requests = append(f.requests, req)
	if f.index >= len(f.responses) {
		return nil, errors.New("fake provider: no scripted response left")
	}
	resp := f.responses[f.index]
	f.index++
	return resp, nil
}

// ContextWindow implements provider.Provider.
func (f *fakeProvider) ContextWindow(string) int { return 1000 }

// fakeTool records that it ran.
type fakeTool struct {
	name  string
	ran   bool
	fail  bool
	input map[string]any
}

// Name implements tools.Tool.
func (f *fakeTool) Name() string { return f.name }

// Description implements tools.Tool.
func (f *fakeTool) Description() string { return "a fake tool" }

// Schema implements tools.Tool.
func (f *fakeTool) Schema() map[string]any { return map[string]any{"type": "object"} }

// Run implements tools.Tool.
func (f *fakeTool) Run(_ context.Context, args map[string]any) (string, error) {
	f.ran = true
	f.input = args
	if f.fail {
		return "", errors.New("the tool failed")
	}
	return "tool output", nil
}

// fixedManager returns the same decision for every call.
type fixedManager struct {
	decision permission.Decision
}

func (m fixedManager) Decide(context.Context, permission.ToolCall) (permission.Decision, error) {
	return m.decision, nil
}

func (m fixedManager) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

func textResponse(text string) *provider.Response {
	return &provider.Response{
		Content:    []provider.Content{{Type: provider.BlockText, Text: text}},
		StopReason: "end_turn",
	}
}

func toolResponse(id, name string) *provider.Response {
	return &provider.Response{
		Content: []provider.Content{{
			Type:  provider.BlockToolUse,
			ID:    id,
			Name:  name,
			Input: map[string]any{"path": "a.go"},
		}},
		StopReason: "tool_use",
	}
}

func TestLoopReturnsTheFinalAnswer(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("hello")}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
	})

	resp, err := loop.Run(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "hello" {
		t.Errorf("text = %q, want %q", resp.Text(), "hello")
	}

	if len(loop.Messages()) != 2 {
		t.Fatalf("conversation has %d messages, want 2 (user + assistant)", len(loop.Messages()))
	}
	if loop.Messages()[0].Role != provider.RoleUser {
		t.Errorf("first message role = %q, want %q", loop.Messages()[0].Role, provider.RoleUser)
	}
}

func TestLoopRunsAToolAndFeedsTheResultBack(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("done"),
	}}
	tool := &fakeTool{name: "fake_tool"}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Allow},
	})

	resp, err := loop.Run(context.Background(), "do it")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "done" {
		t.Errorf("text = %q, want %q", resp.Text(), "done")
	}
	if !tool.ran {
		t.Error("the tool did not run")
	}

	if len(prov.requests) != 2 {
		t.Fatalf("the provider was called %d times, want 2", len(prov.requests))
	}

	second := prov.requests[1].Messages
	last := second[len(second)-1]
	if last.Role != provider.RoleTool {
		t.Fatalf("last message role = %q, want %q", last.Role, provider.RoleTool)
	}
	if last.Content[0].Text != "tool output" {
		t.Errorf("tool result = %q, want %q", last.Content[0].Text, "tool output")
	}
	if last.Content[0].ToolUseID != "call-1" {
		t.Errorf("tool result id = %q, want call-1", last.Content[0].ToolUseID)
	}
}

func TestDeniedToolIsNotRun(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("understood"),
	}}
	tool := &fakeTool{name: "fake_tool"}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Deny},
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.ran {
		t.Error("the tool ran even though the permission layer denied it")
	}

	second := prov.requests[1].Messages
	last := second[len(second)-1]
	if !last.Content[0].IsError {
		t.Error("the denial was not reported as an error to the model")
	}
}

func TestUnknownToolIsReportedToTheModel(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "missing_tool"),
		textResponse("ok"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	second := prov.requests[1].Messages
	last := second[len(second)-1]
	if !last.Content[0].IsError {
		t.Fatal("the unknown tool was not reported as an error")
	}
	if got := last.Content[0].Text; got == "" {
		t.Error("the error message is empty")
	}
}

func TestLoopStopsAtMaxTurns(t *testing.T) {
	responses := make([]*provider.Response, 5)
	for i := range responses {
		responses[i] = toolResponse(fmt.Sprintf("call-%d", i), "fake_tool")
	}
	prov := &fakeProvider{responses: responses}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "fake_tool"}),
		Permission: fixedManager{decision: permission.Allow},
		MaxTurns:   3,
	})

	_, err := loop.Run(context.Background(), "loop forever")
	if err == nil {
		t.Fatal("Run returned no error: the turn cap must stop the loop")
	}
	if !strings.Contains(err.Error(), "gave up after 3 turns") {
		t.Errorf("error = %q, want the turn cap to be named", err)
	}
	if len(prov.requests) != 3 {
		t.Errorf("the provider was called %d times, want 3", len(prov.requests))
	}
	if len(prov.requests[2].Tools) != 0 {
		t.Errorf("the final request offers %d tools, want none", len(prov.requests[2].Tools))
	}
}

func TestLoopAsksTheApproverWhenThePolicyPrompts(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("done"),
	}}
	tool := &fakeTool{name: "fake_tool"}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Prompt},
		Approver:   approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) { return true, permission.ScopeOnce, nil }),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !tool.ran {
		t.Error("the tool did not run after the user approved it")
	}
}

func TestUnansweredPromptIsADenial(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("done"),
	}}
	tool := &fakeTool{name: "fake_tool"}

	// No approver: nobody can answer, so the call must be refused.
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Prompt},
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.ran {
		t.Error("the tool ran although nobody could approve it")
	}
}

// approverFunc adapts a function to the permission.Approver interface.
type approverFunc func(permission.ToolCall) (bool, permission.Scope, error)

// Approve implements permission.Approver.
func (f approverFunc) Approve(_ context.Context, call permission.ToolCall) (bool, permission.Scope, error) {
	return f(call)
}
