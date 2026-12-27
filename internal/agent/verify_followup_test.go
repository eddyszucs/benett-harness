package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// gateVerifyFactory is a playbook whose closing step is proven by a shell
// result predicate the configured verification command can satisfy.
const gateVerifyFactory = `---
name: Gate verify job
description: A job whose closing step is proven by the verification command.
metadata:
  openfactories/scope: gate-verify
  openfactories/stage: work
  openfactories/triggers:
    intent:
      - phrases: ["start the gate job"]
  openfactories/closing:
    - step: 2
      id: tests-green
      verify: { on: shell.result, command: "(?i)go test", exit: 0 }
---

## Steps
1. Edit the file.

## Closing steps
2. The tests pass.
`

func TestVerificationGateTreatsANonZeroShellAsUnverified(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		toolUseResponse("call-2", "shell", map[string]any{"command": "go test ./..."}),
		textResponse("candidate"),
		textResponse("final"),
	}}
	shell := &verifyShell{output: "FAIL\nexit status 1"}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission: fixedManager{decision: permission.Allow},
		Verify:     &VerifyOptions{MaxReminders: 1},
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final" {
		t.Errorf("text = %q, want final", resp.Text())
	}
	if len(prov.requests) != 4 {
		t.Fatalf("requests = %d, want 4 (edit, failed shell, candidate, reminder, final)", len(prov.requests))
	}
	last := lastMessage(t, prov.requests[3])
	if last.Role != provider.RoleUser || !strings.Contains(last.Text(), "no successful check observed after the last edit") {
		t.Errorf("a failed shell counted as a check: %+v", last)
	}
}

func TestVerificationStateResetsBetweenRuns(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("candidate"),
		textResponse("final report"),
		textResponse("plain answer"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}),
		Permission: fixedManager{decision: permission.Allow},
		Verify:     &VerifyOptions{MaxReminders: 2},
		MaxTurns:   3,
	})

	first, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if first.Text() != "final report" {
		t.Errorf("first answer = %q, want final report", first.Text())
	}
	if len(prov.requests) != 3 {
		t.Fatalf("requests after the first run = %d, want 3 (edit, candidate, reminder, final report)", len(prov.requests))
	}

	second, err := loop.Run(context.Background(), "just tell me")
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if second.Text() != "plain answer" {
		t.Errorf("second answer = %q, want plain answer", second.Text())
	}
	if len(prov.requests) != 4 {
		t.Fatalf("requests after the second run = %d, want 4: the edits of the first run must not gate the second", len(prov.requests))
	}
	last := lastMessage(t, prov.requests[3])
	if last.Role != provider.RoleUser || last.Text() != "just tell me" {
		t.Errorf("the second run carried a leaked reminder: %+v", last)
	}
}

func TestVerifyCommandIsSkippedWithoutAPermissionLayer(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("candidate"),
		textResponse("final"),
	}}
	shell := &verifyShell{output: "exit status 0"}
	sink := &recordingSink{}
	loop := New(Options{
		Provider: prov,
		Tools:    tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Verify:   &VerifyOptions{Command: "go test ./...", MaxReminders: 1},
		Sink:     sink,
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final" {
		t.Errorf("text = %q, want final", resp.Text())
	}
	if shell.calls != 0 {
		t.Errorf("the verification command ran %d times without a permission layer, want 0", shell.calls)
	}
	if len(prov.requests) != 3 {
		t.Fatalf("requests = %d, want 3 (edit, candidate, reminder, final)", len(prov.requests))
	}
	last := lastMessage(t, prov.requests[2])
	if !strings.Contains(last.Text(), "no successful check observed after the last edit") {
		t.Errorf("the skip did not fall through to the reminder: %+v", last)
	}
	found := false
	for _, notice := range sink.notices {
		if strings.Contains(notice, "no permission layer") {
			found = true
		}
	}
	if !found {
		t.Errorf("notices = %v, want one saying no permission layer is configured", sink.notices)
	}
}

// cancelOnRun is a tool that cancels the context of the run when it runs, so
// the gate meets a canceled context after an edit.
type cancelOnRun struct {
	name   string
	cancel context.CancelFunc
}

// Name implements tools.Tool.
func (c *cancelOnRun) Name() string { return c.name }

// Description implements tools.Tool.
func (c *cancelOnRun) Description() string { return "a tool that cancels the run" }

// Schema implements tools.Tool.
func (c *cancelOnRun) Schema() map[string]any { return map[string]any{"type": "object"} }

// Run implements tools.Tool.
func (c *cancelOnRun) Run(context.Context, map[string]any) (string, error) {
	c.cancel()
	return "tool output", nil
}

func TestVerifyCommandSkipsWhenTheContextIsCanceled(t *testing.T) {
	t.Run("context canceled after the edit", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		edit := &cancelOnRun{name: "write_file", cancel: cancel}
		prov := &fakeProvider{responses: []*provider.Response{
			toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
			textResponse("candidate"),
			textResponse("final"),
		}}
		shell := &verifyShell{output: "exit status 0"}
		sink := &recordingSink{}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(edit, shell),
			Permission: fixedManager{decision: permission.Allow},
			Verify:     &VerifyOptions{Command: "go test ./...", MaxReminders: 1},
			Sink:       sink,
		})

		resp, err := loop.Run(ctx, "change the source")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if resp.Text() != "final" {
			t.Errorf("text = %q, want final", resp.Text())
		}
		if shell.calls != 0 {
			t.Errorf("the verification command ran %d times on a canceled context, want 0", shell.calls)
		}
		if len(prov.requests) != 3 {
			t.Fatalf("requests = %d, want 3 (edit, candidate, reminder, final)", len(prov.requests))
		}
		last := lastMessage(t, prov.requests[2])
		if !strings.Contains(last.Text(), "no successful check observed after the last edit") {
			t.Errorf("the canceled command was not treated as a skip: %+v", last)
		}
		if strings.Contains(last.Text(), "The verification command failed") {
			t.Errorf("the canceled command was reported as a failed check: %q", last.Text())
		}
		assertNoticeContains(t, sink, "canceled")
	})

	t.Run("shell tool returns context canceled", func(t *testing.T) {
		prov := &fakeProvider{responses: []*provider.Response{
			toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
			textResponse("candidate"),
			textResponse("final"),
		}}
		shell := &verifyShell{err: context.Canceled}
		sink := &recordingSink{}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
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
		if shell.calls != 1 {
			t.Errorf("the verification command ran %d times, want 1", shell.calls)
		}
		if len(prov.requests) != 3 {
			t.Fatalf("requests = %d, want 3 (edit, candidate, reminder, final)", len(prov.requests))
		}
		last := lastMessage(t, prov.requests[2])
		if !strings.Contains(last.Text(), "no successful check observed after the last edit") {
			t.Errorf("the canceled command was not treated as a skip: %+v", last)
		}
		if strings.Contains(last.Text(), "The verification command failed") {
			t.Errorf("the canceled command was reported as a failed check: %q", last.Text())
		}
		assertNoticeContains(t, sink, "canceled")
	})
}

// assertNoticeContains fails the test unless a notice carries want.
func assertNoticeContains(t *testing.T, sink *recordingSink, want string) {
	t.Helper()
	for _, notice := range sink.notices {
		if strings.Contains(notice, want) {
			return
		}
	}
	t.Errorf("notices = %v, want one containing %q", sink.notices, want)
}

func TestApplyPatchPathsStopsAtEndPatch(t *testing.T) {
	patch := "*** Add File: before.go\n" +
		"*** Begin Patch\n" +
		"*** Update File: src/a.go\n" +
		"@@\n-a\n+b\n" +
		"*** Delete File: src/b.go\n" +
		"*** End Patch\n" +
		"*** Update File: after.go\n" +
		"@@\n-a\n+b\n"

	paths := applyPatchPaths(patch)
	if len(paths) != 2 || paths[0] != "src/a.go" || paths[1] != "src/b.go" {
		t.Errorf("paths = %v, want [src/a.go src/b.go]: markers outside the patch are not edits", paths)
	}

	if got := applyPatchPaths("*** Update File: no-end.go\n@@\n-a\n+b\n"); len(got) != 0 {
		t.Errorf("paths without an End Patch line = %v, want none", got)
	}

	crlf := "*** Begin Patch\r\n*** Add File: win.go\r\n+x\r\n*** End Patch\r\n*** Add File: out.go\r\n+y\r\n"
	if got := applyPatchPaths(crlf); len(got) != 1 || got[0] != "win.go" {
		t.Errorf("CRLF patch paths = %v, want [win.go]", got)
	}
}

func TestVerifyCommandResultCountsAsFactoryEvidence(t *testing.T) {
	workDir := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("done"),
		textResponse("should not be reached"),
	}}
	shell := &verifyShell{output: "ok\nexit status 0"}
	engine := newFactoryEngine(t, workDir, "gate-verify", gateVerifyFactory)
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
		Verify:     &VerifyOptions{Command: "go test ./..."},
	})

	resp, err := loop.Run(context.Background(), "please start the gate job")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "done" {
		t.Errorf("text = %q, want done", resp.Text())
	}
	if len(prov.requests) != 2 {
		t.Errorf("requests = %d, want 2: the passed verification command closed the factory without a reminder", len(prov.requests))
	}
	if shell.calls != 1 {
		t.Errorf("the verification command ran %d times, want 1", shell.calls)
	}
	if engine.HasActive() {
		t.Error("the factory is still active: the verification command result was not observed as shell evidence")
	}
}

// delegateLoop builds a parent loop with a worker subagent and the given
// tool registry and verification options.
func delegateLoop(t *testing.T, prov provider.Provider, reg *tools.Registry, verify *VerifyOptions) *Loop {
	t.Helper()

	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: fixedManager{decision: permission.Allow},
		Subagents: agentRegistry(t, "worker",
			"---\nname: worker\ndescription: Does the delegated work\n---\n\nYou do the delegated work.\n"),
		SubagentBlocks: []provider.SystemBlock{{Text: "<rules>the rules of the project</rules>"}},
		Verify:         verify,
	})
	if err := reg.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register the task tool: %v", err)
	}
	return loop
}

func TestSubagentEditsCountForTheParentVerificationGate(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("task-1", "worker", "change the source"),
		toolUseResponse("child-1", "write_file", map[string]any{"path": "src/main.go", "content": "x"}),
		textResponse("child done"),
		textResponse("parent candidate"),
		textResponse("parent final"),
	}}
	reg := tools.NewRegistry(&fakeTool{name: "write_file"})
	loop := delegateLoop(t, prov, reg, &VerifyOptions{MaxReminders: 1})

	resp, err := loop.Run(context.Background(), "delegate the change")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "parent final" {
		t.Errorf("text = %q, want parent final", resp.Text())
	}
	if len(prov.requests) != 5 {
		t.Fatalf("requests = %d, want 5 (parent task, child edit, child answer, parent candidate, reminder, parent final)", len(prov.requests))
	}
	last := lastMessage(t, prov.requests[4])
	if last.Role != provider.RoleUser {
		t.Fatalf("the reminder role = %q, want user", last.Role)
	}
	if !strings.Contains(last.Text(), "src/main.go") || !strings.Contains(last.Text(), "no successful check observed after the last edit") {
		t.Errorf("the parent was not reminded about the child's edit: %q", last.Text())
	}
	// The child itself was never reminded: its second request carries only
	// its brief as a user message.
	if got := userTexts(prov.requests[2]); len(got) != 1 {
		t.Errorf("the child carries %d user messages, want its brief only: %v", len(got), got)
	}
}

func TestSubagentShellCheckSuppressesTheParentReminder(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("task-1", "worker", "change and test the source"),
		toolUseResponse("child-1", "write_file", map[string]any{"path": "src/main.go", "content": "x"}),
		toolUseResponse("child-2", "shell", map[string]any{"command": "go test ./..."}),
		textResponse("child done"),
		textResponse("parent answer"),
	}}
	shell := &verifyShell{output: "ok\nexit status 0"}
	reg := tools.NewRegistry(&fakeTool{name: "write_file"}, shell)
	loop := delegateLoop(t, prov, reg, &VerifyOptions{})

	resp, err := loop.Run(context.Background(), "delegate the change")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "parent answer" {
		t.Errorf("text = %q, want parent answer", resp.Text())
	}
	if len(prov.requests) != 5 {
		t.Fatalf("requests = %d, want 5: the child's successful shell verified the edit for the parent", len(prov.requests))
	}
	for _, text := range userTexts(prov.requests[4]) {
		if strings.Contains(text, "no successful check observed after the last edit") {
			t.Errorf("the parent was reminded although the child ran a successful check: %q", text)
		}
	}
}
