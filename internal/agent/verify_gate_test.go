package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// verifyShell is a shell tool whose output is scripted, so the gate can be
// exercised without running a real command.
type verifyShell struct {
	output string
	err    error
	calls  int
	args   map[string]any
}

// Name implements tools.Tool.
func (s *verifyShell) Name() string { return "shell" }

// Description implements tools.Tool.
func (s *verifyShell) Description() string { return "a scripted shell" }

// Schema implements tools.Tool.
func (s *verifyShell) Schema() map[string]any { return map[string]any{"type": "object"} }

// Run implements tools.Tool.
func (s *verifyShell) Run(_ context.Context, args map[string]any) (string, error) {
	s.calls++
	s.args = args
	return s.output, s.err
}

// verifyStub is a named tool stub that returns a scripted output and exit
// status, for the auxiliary calls of the tests (shell_output, edit_file).
type verifyStub struct {
	name   string
	output string
	calls  int
	input  map[string]any
}

// Name implements tools.Tool.
func (s *verifyStub) Name() string { return s.name }

// Description implements tools.Tool.
func (s *verifyStub) Description() string { return "a scripted tool" }

// Schema implements tools.Tool.
func (s *verifyStub) Schema() map[string]any { return map[string]any{"type": "object"} }

// Run implements tools.Tool.
func (s *verifyStub) Run(_ context.Context, args map[string]any) (string, error) {
	s.calls++
	s.input = args
	return s.output, nil
}

// verifyRecorder records the events of a run.
type verifyRecorder struct {
	events []session.Event
}

// Record implements Recorder.
func (r *verifyRecorder) Record(ev session.Event) error {
	r.events = append(r.events, ev)
	return nil
}

// verifyCheckpointer records the turn boundaries of a run.
type verifyCheckpointer struct {
	turns []int
}

// BeginTurn implements Checkpointer.
func (c *verifyCheckpointer) BeginTurn(turn int) { c.turns = append(c.turns, turn) }

// EndTurn implements Checkpointer.
func (c *verifyCheckpointer) EndTurn() {}

// shellDecisionManager allows every tool call except a shell command, which
// gets the scripted decision, and reports the given mode.
type shellDecisionManager struct {
	decision permission.Decision
	mode     permission.Mode
}

// Decide implements permission.Manager.
func (m shellDecisionManager) Decide(_ context.Context, call permission.ToolCall) (permission.Decision, error) {
	if call.Name == "shell" {
		return m.decision, nil
	}
	return permission.Allow, nil
}

// Remember implements permission.Manager.
func (m shellDecisionManager) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

// Mode implements the optional Mode() interface of the loop.
func (m shellDecisionManager) Mode() permission.Mode { return m.mode }

// userTexts returns the text of every user message of a request.
func userTexts(req provider.Request) []string {
	var out []string
	for _, message := range req.Messages {
		if message.Role == provider.RoleUser {
			out = append(out, message.Text())
		}
	}
	return out
}

// lastMessage returns the last message of a request.
func lastMessage(t *testing.T, req provider.Request) provider.Message {
	t.Helper()
	if len(req.Messages) == 0 {
		t.Fatal("the request carries no messages")
	}
	return req.Messages[len(req.Messages)-1]
}

func TestVerificationGateRemindsAfterAnUnverifiedEdit(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("done"),
		toolUseResponse("call-2", "shell", map[string]any{"command": "go test ./..."}),
		textResponse("all green"),
	}}
	shell := &verifyShell{output: "ok\nexit status 0"}
	recorder := &verifyRecorder{}
	checkpointer := &verifyCheckpointer{}
	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission:   fixedManager{decision: permission.Allow},
		Verify:       &VerifyOptions{},
		Recorder:     recorder,
		Checkpointer: checkpointer,
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "all green" {
		t.Errorf("text = %q, want all green", resp.Text())
	}
	if len(prov.requests) != 4 {
		t.Fatalf("requests = %d, want 4 (edit, candidate, reminder, answer)", len(prov.requests))
	}

	// The third request is the one that carries the reminder.
	last := lastMessage(t, prov.requests[2])
	if last.Role != provider.RoleUser {
		t.Fatalf("the reminder message role = %q, want user", last.Role)
	}
	reminder := last.Text()
	if !strings.Contains(reminder, "src/main.go") {
		t.Errorf("the reminder does not name the changed file: %q", reminder)
	}
	if !strings.Contains(reminder, "no successful check observed after the last edit") {
		t.Errorf("the reminder does not say what is missing: %q", reminder)
	}

	// The candidate answer was accepted only after the successful shell.
	if got := userTexts(prov.requests[1]); len(got) != 1 {
		t.Errorf("the candidate request carries %d user messages, want 1: %v", len(got), got)
	}

	// The reminder is recorded as a user_message event and moves the turn
	// counters like the factory reminder does.
	found := false
	for _, ev := range recorder.events {
		if ev.Type == session.EventUserMessage && ev.Message != nil &&
			len(ev.Message.Blocks) == 1 && strings.Contains(ev.Message.Blocks[0], "no successful check observed after the last edit") {
			found = true
		}
	}
	if !found {
		t.Errorf("the reminder was not recorded as a user_message event")
	}
	if loop.UserTurns() != 2 {
		t.Errorf("user turns = %d, want 2 (prompt and reminder)", loop.UserTurns())
	}
	if len(checkpointer.turns) != 2 || checkpointer.turns[0] != 1 || checkpointer.turns[1] != 2 {
		t.Errorf("checkpoint turns = %v, want [1 2]", checkpointer.turns)
	}
}

func TestVerificationGateIgnoresDocumentationOnlyEdits(t *testing.T) {
	docs := []string{"notes.md", "docs/guide.MARKDOWN", "README.txt", "a.rst", "b.adoc", "c.org", "d.mdx"}
	for _, path := range docs {
		t.Run("doc "+path, func(t *testing.T) {
			prov := &fakeProvider{responses: []*provider.Response{
				toolUseResponse("call-1", "write_file", map[string]any{"path": path}),
				textResponse("done"),
			}}
			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}),
				Permission: fixedManager{decision: permission.Allow},
				Verify:     &VerifyOptions{},
			})
			resp, err := loop.Run(context.Background(), "write the notes")
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if resp.Text() != "done" {
				t.Errorf("text = %q, want done", resp.Text())
			}
			if len(prov.requests) != 2 {
				t.Errorf("requests = %d, want 2: a docs-only edit must not trigger the gate", len(prov.requests))
			}
		})
	}

	source := []string{"src/main.go", "Makefile", "notes.md.go"}
	for _, path := range source {
		t.Run("source "+path, func(t *testing.T) {
			prov := &fakeProvider{responses: []*provider.Response{
				toolUseResponse("call-1", "write_file", map[string]any{"path": path}),
				textResponse("done"),
				textResponse("final"),
			}}
			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}),
				Permission: fixedManager{decision: permission.Allow},
				Verify:     &VerifyOptions{MaxReminders: 1},
			})
			if _, err := loop.Run(context.Background(), "write the source"); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(prov.requests) != 3 {
				t.Errorf("requests = %d, want 3: a source edit must trigger the gate", len(prov.requests))
			}
		})
	}
}

func TestVerificationGateStopsAfterTheReminderCap(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("done once"),
		textResponse("done twice"),
		textResponse("final"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}),
		Permission: fixedManager{decision: permission.Allow},
		Verify:     &VerifyOptions{},
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final" {
		t.Errorf("text = %q, want final", resp.Text())
	}
	if len(prov.requests) != 4 {
		t.Fatalf("requests = %d, want 4 (edit, candidate, reminder, reminder, final answer is the 4th request)", len(prov.requests))
	}

	// The conversation carries the initial prompt and exactly two
	// reminders: the candidate answers of requests 2 and 3 were turned
	// back, and request 3 (the fourth request) was let through.
	reminders := 0
	for _, message := range loop.Messages() {
		if message.Role == provider.RoleUser && strings.Contains(message.Text(), "no successful check observed after the last edit") {
			reminders++
		}
	}
	if reminders != 2 {
		t.Errorf("reminders in the conversation = %d, want 2 (the default cap)", reminders)
	}
	last := lastMessage(t, prov.requests[3])
	if last.Role != provider.RoleUser || !strings.Contains(last.Text(), "no successful check observed after the last edit") {
		t.Errorf("the second reminder did not reach the model: %+v", last)
	}
}

func TestVerificationGateDoesNotExtendPastTheTurnCap(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("final report"),
	}}
	shell := &verifyShell{output: "ok\nexit status 0"}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission: fixedManager{decision: permission.Allow},
		Verify:     &VerifyOptions{Command: "go test ./..."},
		MaxTurns:   2,
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final report" {
		t.Errorf("text = %q, want final report", resp.Text())
	}
	if len(prov.requests) != 2 {
		t.Fatalf("requests = %d, want 2: the gate must not extend the run past the cap", len(prov.requests))
	}
	if shell.calls != 0 {
		t.Errorf("the verification command ran %d times on the final turn, want 0", shell.calls)
	}
	for _, message := range loop.Messages() {
		if message.Role == provider.RoleUser && strings.Contains(message.Text(), "no successful check observed after the last edit") {
			t.Errorf("a reminder was injected on the final turn: %q", message.Text())
		}
	}
}

func TestVerificationGateNeverRunsForADelegatedLoop(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("done"),
	}}
	shell := &verifyShell{output: "ok\nexit status 0"}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission: fixedManager{decision: permission.Allow},
		Verify:     &VerifyOptions{Command: "go test ./..."},
		Delegated:  true,
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "done" {
		t.Errorf("text = %q, want done", resp.Text())
	}
	if len(prov.requests) != 2 {
		t.Fatalf("requests = %d, want 2: a delegated loop has no verification gate", len(prov.requests))
	}
	if shell.calls != 0 {
		t.Errorf("the verification command ran %d times for a delegated loop, want 0", shell.calls)
	}
}

func TestVerificationGateCountsASuccessfulShellAfterTheLastEdit(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		toolUseResponse("call-2", "shell", map[string]any{"command": "go build ./..."}),
		textResponse("done"),
	}}
	shell := &verifyShell{output: "exit status 0"}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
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
	if len(prov.requests) != 3 {
		t.Fatalf("requests = %d, want 3: a successful shell after the edit verifies it", len(prov.requests))
	}
}

func TestVerificationGateIgnoresAShellBeforeTheLastEdit(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		toolUseResponse("call-2", "shell", map[string]any{"command": "go build ./..."}),
		toolUseResponse("call-3", "edit_file", map[string]any{"path": "src/main.go"}),
		textResponse("done"),
		textResponse("final"),
	}}
	shell := &verifyShell{output: "exit status 0"}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, &fakeTool{name: "edit_file"}, shell),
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
	if len(prov.requests) != 5 {
		t.Fatalf("requests = %d, want 5 (edit, shell, edit, candidate, reminder, final)", len(prov.requests))
	}
	last := lastMessage(t, prov.requests[4])
	if last.Role != provider.RoleUser || !strings.Contains(last.Text(), "no successful check observed after the last edit") {
		t.Errorf("the edit after the shell did not reset the verification: %+v", last)
	}
}

func TestVerificationGateIgnoresBackgroundAndOutputCalls(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		toolUseResponse("call-2", "shell", map[string]any{"command": "go test", "background": true}),
		toolUseResponse("call-3", "shell_output", map[string]any{"handle": "shell_1"}),
		textResponse("done"),
		textResponse("final"),
	}}
	shell := &verifyShell{output: "exit status 0"}
	output := &verifyStub{name: "shell_output", output: "exit status 0"}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell, output),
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
	if len(prov.requests) != 5 {
		t.Fatalf("requests = %d, want 5: a background shell and shell_output are not checks", len(prov.requests))
	}
	last := lastMessage(t, prov.requests[4])
	if last.Role != provider.RoleUser || !strings.Contains(last.Text(), "no successful check observed after the last edit") {
		t.Errorf("a background or output call counted as a check: %+v", last)
	}
}

func TestApplyPatchMarksEveryNonDocFileAsEdited(t *testing.T) {
	cases := []struct {
		name   string
		patch  string
		remind bool
	}{
		{
			name:   "an update of a source file",
			patch:  "*** Begin Patch\n*** Update File: src/main.go\n@@\n-a\n+b\n*** End Patch",
			remind: true,
		},
		{
			name:   "a docs-only patch",
			patch:  "*** Begin Patch\n*** Add File: notes.md\n+hello\n*** End Patch",
			remind: false,
		},
		{
			name:   "a mixed patch counts the source file",
			patch:  "*** Begin Patch\n*** Add File: notes.md\n+hello\n*** Update File: src/main.go\n@@\n-a\n+b\n*** End Patch",
			remind: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prov := &fakeProvider{responses: []*provider.Response{
				toolUseResponse("call-1", "apply_patch", map[string]any{"patch": tc.patch}),
				textResponse("done"),
				textResponse("final"),
			}}
			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(&fakeTool{name: "apply_patch"}),
				Permission: fixedManager{decision: permission.Allow},
				Verify:     &VerifyOptions{MaxReminders: 1},
			})
			if _, err := loop.Run(context.Background(), "apply the patch"); err != nil {
				t.Fatalf("Run: %v", err)
			}
			want := 2
			if tc.remind {
				want = 3
			}
			if len(prov.requests) != want {
				t.Errorf("requests = %d, want %d", len(prov.requests), want)
			}
		})
	}
}

func TestVerifyCommandRunsWhenPermittedAndPasses(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("done"),
	}}
	shell := &verifyShell{output: "all good\nexit status 0"}
	sink := &recordingSink{}
	approverCalled := false
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission: fixedManager{decision: permission.Allow},
		Approver: approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) {
			approverCalled = true
			return false, permission.ScopeOnce, nil
		}),
		Verify: &VerifyOptions{Command: "go test ./..."},
		Sink:   sink,
	})

	resp, err := loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "done" {
		t.Errorf("text = %q, want done", resp.Text())
	}
	if len(prov.requests) != 2 {
		t.Fatalf("requests = %d, want 2: a passing command lets the answer through", len(prov.requests))
	}
	if shell.calls != 1 {
		t.Fatalf("the verification command ran %d times, want 1", shell.calls)
	}
	if got := shell.args["command"]; got != "go test ./..." {
		t.Errorf("command = %v, want the configured command", got)
	}
	timeout, ok := shell.args["timeout_ms"].(int)
	if !ok || timeout <= 0 || timeout > 120000 {
		t.Errorf("timeout_ms = %v, want a bounded positive timeout", shell.args["timeout_ms"])
	}
	if approverCalled {
		t.Error("the approver was asked about the verification command")
	}
	found := false
	for _, notice := range sink.notices {
		if strings.Contains(notice, "verification command passed") {
			found = true
		}
	}
	if !found {
		t.Errorf("notices = %v, want a pass notice", sink.notices)
	}
}

func TestVerifyCommandIsSkippedWithoutAnAllowDecision(t *testing.T) {
	cases := []struct {
		name       string
		manager    permission.Manager
		wantNotice string
	}{
		{
			name:       "prompt is not allow",
			manager:    shellDecisionManager{decision: permission.Prompt, mode: permission.ModeDefault},
			wantNotice: "prompt",
		},
		{
			name:       "deny is not allow",
			manager:    shellDecisionManager{decision: permission.Deny, mode: permission.ModeDefault},
			wantNotice: "deny",
		},
		{
			name:       "plan mode is read-only",
			manager:    shellDecisionManager{decision: permission.Allow, mode: permission.ModePlan},
			wantNotice: "plan mode",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prov := &fakeProvider{responses: []*provider.Response{
				toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
				textResponse("candidate"),
				textResponse("final"),
			}}
			shell := &verifyShell{output: "exit status 0"}
			sink := &recordingSink{}
			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
				Permission: tc.manager,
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
			if shell.calls != 0 {
				t.Errorf("the verification command ran %d times, want 0", shell.calls)
			}
			if len(prov.requests) != 3 {
				t.Fatalf("requests = %d, want 3 (edit, candidate, reminder, final)", len(prov.requests))
			}
			last := lastMessage(t, prov.requests[2])
			if last.Role != provider.RoleUser || !strings.Contains(last.Text(), "no successful check observed after the last edit") {
				t.Errorf("the gate did not fall through to the reminder: %+v", last)
			}
			found := false
			for _, notice := range sink.notices {
				if strings.Contains(notice, tc.wantNotice) {
					found = true
				}
			}
			if !found {
				t.Errorf("notices = %v, want one naming %q", sink.notices, tc.wantNotice)
			}
		})
	}
}

func TestVerifyCommandFailureInjectsItsOutput(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("candidate"),
		textResponse("final"),
	}}
	shell := &verifyShell{output: "FAIL TestThing\nboom\nexit status 1"}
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
	if len(prov.requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(prov.requests))
	}
	if shell.calls != 1 {
		t.Errorf("the verification command ran %d times, want 1", shell.calls)
	}
	last := lastMessage(t, prov.requests[2])
	if last.Role != provider.RoleUser {
		t.Fatalf("last message role = %q, want user", last.Role)
	}
	text := last.Text()
	for _, want := range []string{"go test ./...", "FAIL TestThing", "boom"} {
		if !strings.Contains(text, want) {
			t.Errorf("the failure message does not contain %q: %q", want, text)
		}
	}
}

func TestVerifyCommandFailureOutputIsCappedAndRedacted(t *testing.T) {
	// Assembled at run time so the fixture never spells a credential shape
	// in the repository (see CONTRIBUTING.md).
	secret := "AKIA" + "ABCDEFGHIJKLMNOP"
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("candidate"),
		textResponse("final"),
	}}
	shell := &verifyShell{output: secret + "\n" + strings.Repeat("x", 20000) + "\nexit status 1"}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}, shell),
		Permission: fixedManager{decision: permission.Allow},
		Verify:     &VerifyOptions{Command: "go test ./...", MaxReminders: 1},
	})

	if _, err := loop.Run(context.Background(), "change the source"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	last := lastMessage(t, prov.requests[2])
	text := last.Text()
	if strings.Contains(text, secret) {
		t.Errorf("the failure message carries the secret: %q", text)
	}
	if !strings.Contains(text, "[REDACTED]") {
		t.Errorf("the failure message does not show the redaction: %q", text)
	}
	if !strings.Contains(text, "[truncated]") {
		t.Errorf("the failure message does not announce the cap: %q", text)
	}
	if len(text) > 6*1024 {
		t.Errorf("the failure message is %d bytes, want it bounded", len(text))
	}
}

func TestVerificationReminderAndFactoryReminderShareOneMessage(t *testing.T) {
	workDir := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "src/main.go"}),
		textResponse("I am done"),
		textResponse("final report"),
	}}
	engine := newFactoryEngine(t, workDir, "attest-job", intentAttestFactory)
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}),
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
		Verify:     &VerifyOptions{},
		MaxTurns:   3,
	})

	resp, err := loop.Run(context.Background(), "please start the attest job")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final report" {
		t.Errorf("text = %q, want final report", resp.Text())
	}
	if len(prov.requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(prov.requests))
	}

	const verifyPhrase = "no successful check observed after the last edit"
	merged := 0
	for _, text := range userTexts(prov.requests[2]) {
		hasVerify := strings.Contains(text, verifyPhrase)
		hasFactory := strings.Contains(text, "Factories stop check")
		if hasVerify && !hasFactory {
			t.Errorf("the verify reminder traveled without the factory reminder: %q", text)
		}
		if hasFactory && !hasVerify {
			t.Errorf("the factory reminder traveled in its own message: %q", text)
		}
		if hasVerify && hasFactory {
			merged++
		}
	}
	if merged != 1 {
		t.Errorf("merged reminders = %d, want exactly one message with both texts", merged)
	}
}
