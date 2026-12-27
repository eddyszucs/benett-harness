package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// TestVerifyCommandSkipsTheApproverOnAPrompt strengthens the approver check
// of the pass test: with a prompt decision, an approver that would approve
// must still never be asked. The pass test's manager allows the call, so its
// approver assertion alone would hold even if the gate went through the
// normal approval path.
func TestVerifyCommandSkipsTheApproverOnAPrompt(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("candidate"),
		textResponse("final"),
	}}
	shell := &verifyShell{output: "exit status 0"}
	sink := &recordingSink{}
	approverCalled := false
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission: shellDecisionManager{decision: permission.Prompt, mode: permission.ModeDefault},
		Approver: approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) {
			approverCalled = true
			return true, permission.ScopeOnce, nil
		}),
		Verify: &VerifyOptions{Command: "go test ./...", MaxReminders: 1},
		Sink:   sink,
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final" {
		t.Errorf("text = %q, want final", resp.Text())
	}
	if shell.calls != 0 {
		t.Errorf("the verification command ran %d times under a prompt decision, want 0", shell.calls)
	}
	if approverCalled {
		t.Error("the approver was asked about the verification command")
	}
	if len(prov.requests) != 3 {
		t.Fatalf("requests = %d, want 3 (edit, candidate, reminder, final)", len(prov.requests))
	}
	found := false
	for _, notice := range sink.notices {
		if strings.Contains(notice, "prompt") {
			found = true
		}
	}
	if !found {
		t.Errorf("notices = %v, want one naming the prompt decision", sink.notices)
	}
}

// TestVerifyCommandDoesNotFirePreToolUseHooks checks the documented rule
// that no hook sees the verification command: a hook of the user that would
// refuse every shell call must not stop the configured check.
func TestVerifyCommandDoesNotFirePreToolUseHooks(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("done"),
	}}
	shell := &verifyShell{output: "ok\nexit status 0"}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreToolUse,
			Matcher: "shell",
			Command: "exit 1",
			Source:  hooks.SourceUser,
		}}, nil),
		Verify: &VerifyOptions{Command: "go test ./..."},
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "done" {
		t.Errorf("text = %q, want done", resp.Text())
	}
	if shell.calls != 1 {
		t.Errorf("the verification command ran %d times, want 1: a hook must not stop it", shell.calls)
	}
	if len(prov.requests) != 2 {
		t.Fatalf("requests = %d, want 2: the passed check lets the answer through", len(prov.requests))
	}
}

// TestVerifyCommandToolErrorIsAFailure checks that a verification command
// whose shell tool returns an error is a failed check, not a pass, and that
// the error reaches the model with the reminder.
func TestVerifyCommandToolErrorIsAFailure(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("candidate"),
		textResponse("final"),
	}}
	shell := &verifyShell{err: errors.New("cannot start the shell")}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission: fixedManager{decision: permission.Allow},
		Verify:     &VerifyOptions{Command: "go test ./...", MaxReminders: 1},
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final" {
		t.Errorf("text = %q, want final", resp.Text())
	}
	if shell.calls != 1 {
		t.Fatalf("the verification command ran %d times, want 1", shell.calls)
	}
	if len(prov.requests) != 3 {
		t.Fatalf("requests = %d, want 3 (edit, candidate, failure, final)", len(prov.requests))
	}
	last := lastMessage(t, prov.requests[2])
	if last.Role != provider.RoleUser {
		t.Fatalf("last message role = %q, want user", last.Role)
	}
	if !strings.Contains(last.Text(), "cannot start the shell") {
		t.Errorf("the failure message does not carry the tool error: %q", last.Text())
	}
}

// TestVerificationGateIgnoresAFailedEdit checks that only successful edits
// start the gate: a write_file call that returned an error must not hold the
// answer back.
func TestVerificationGateIgnoresAFailedEdit(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file", fail: true}),
		Permission: fixedManager{decision: permission.Allow},
		Verify:     &VerifyOptions{},
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "done" {
		t.Errorf("text = %q, want done", resp.Text())
	}
	if len(prov.requests) != 2 {
		t.Errorf("requests = %d, want 2: a failed edit must not trigger the gate", len(prov.requests))
	}
}

// TestVerifyCommandWithoutAShellToolFallsThroughToTheReminder checks the
// skip path of a missing shell tool: a notice says why and the reminder
// still holds the answer back.
func TestVerifyCommandWithoutAShellToolFallsThroughToTheReminder(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("candidate"),
		textResponse("final"),
	}}
	sink := &recordingSink{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}),
		Permission: fixedManager{decision: permission.Allow},
		Verify:     &VerifyOptions{Command: "go test ./...", MaxReminders: 1},
		Sink:       sink,
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final" {
		t.Errorf("text = %q, want final", resp.Text())
	}
	if len(prov.requests) != 3 {
		t.Fatalf("requests = %d, want 3 (edit, candidate, reminder, final)", len(prov.requests))
	}
	last := lastMessage(t, prov.requests[2])
	if !strings.Contains(last.Text(), "no successful check observed after the last edit") {
		t.Errorf("the gate did not fall through to the reminder: %q", last.Text())
	}
	found := false
	for _, notice := range sink.notices {
		if strings.Contains(notice, "no shell tool is registered") {
			found = true
		}
	}
	if !found {
		t.Errorf("notices = %v, want one saying no shell tool is registered", sink.notices)
	}
}

// TestVerifyReminderNamesAtMostFiveFiles checks the cap on the changed files
// the reminder names.
func TestVerifyReminderNamesAtMostFiveFiles(t *testing.T) {
	files := []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go", "g.go"}
	text := verifyReminderText(files)
	for _, want := range []string{"a.go", "b.go", "c.go", "d.go", "e.go", "and 2 more"} {
		if !strings.Contains(text, want) {
			t.Errorf("the reminder does not contain %q: %q", want, text)
		}
	}
	if strings.Contains(text, "f.go") || strings.Contains(text, "g.go") {
		t.Errorf("the reminder names files past the cap: %q", text)
	}
}
