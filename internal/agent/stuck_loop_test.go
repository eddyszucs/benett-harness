package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// scriptedTool is a tool whose result is a function of its arguments.
type scriptedTool struct {
	name string
	runs int
	run  func(args map[string]any) (string, error)
}

func (t *scriptedTool) Name() string        { return t.name }
func (t *scriptedTool) Description() string { return "a scripted test tool" }
func (t *scriptedTool) Schema() map[string]any {
	return map[string]any{"type": "object"}
}
func (t *scriptedTool) Run(_ context.Context, args map[string]any) (string, error) {
	t.runs++
	return t.run(args)
}

// lastToolResultContent returns the last tool result block of a request.
func lastToolResultContent(req provider.Request) (provider.Content, bool) {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		message := req.Messages[i]
		if message.Role != provider.RoleTool {
			continue
		}
		for j := len(message.Content) - 1; j >= 0; j-- {
			if message.Content[j].Type == provider.BlockToolResult {
				return message.Content[j], true
			}
		}
	}
	return provider.Content{}, false
}

// requestHasRecovery reports whether the request carries the stuck-loop
// recovery as a user message.
func requestHasRecovery(req provider.Request) bool {
	for _, message := range req.Messages {
		if message.Role == provider.RoleUser && strings.Contains(message.Text(), "Recovery:") {
			return true
		}
	}
	return false
}

// stuckLoop builds a loop with one scripted tool and an allowing permission
// manager.
func stuckLoop(t *testing.T, prov provider.Provider, tool tools.Tool, opts ...func(*Options)) *Loop {
	t.Helper()
	options := Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Allow},
	}
	for _, opt := range opts {
		opt(&options)
	}
	return New(options)
}

func TestIdenticalFailingCallIsRefusedAfterTwoFailures(t *testing.T) {
	args := map[string]any{"n": 1}
	tool := &scriptedTool{name: "flaky", run: func(map[string]any) (string, error) {
		return "", errors.New("boom")
	}}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "flaky", args),
		toolUseResponse("call-2", "flaky", args),
		toolUseResponse("call-3", "flaky", args),
		toolUseResponse("call-4", "flaky", args),
		finalResponse("done"),
	}}
	recorder := &eventRecorder{}
	loop := stuckLoop(t, prov, tool, func(o *Options) { o.Recorder = recorder })

	resp, err := loop.Run(context.Background(), "go")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "done" {
		t.Fatalf("final answer = %q, want done", resp.Text())
	}
	if tool.runs != 2 {
		t.Fatalf("the tool ran %d times, want 2: the third and fourth call must be refused", tool.runs)
	}
	if len(prov.requests) != 5 {
		t.Fatalf("provider requests = %d, want 5", len(prov.requests))
	}

	for i := 1; i <= 2; i++ {
		result, ok := lastToolResultContent(prov.requests[i])
		if !ok || !result.IsError || !strings.Contains(result.Text, "boom") {
			t.Fatalf("request %d result = %+v, want a real tool error", i, result)
		}
	}
	if requestHasRecovery(prov.requests[1]) {
		t.Fatal("the recovery was injected before the second failure")
	}
	for i := 2; i < len(prov.requests); i++ {
		if !requestHasRecovery(prov.requests[i]) {
			t.Fatalf("request %d does not carry the recovery user message", i)
		}
	}
	second := prov.requests[2]
	foundRecovery := false
	for _, message := range second.Messages {
		if message.Role != provider.RoleUser {
			continue
		}
		text := message.Text()
		if strings.Contains(text, "Recovery:") && strings.Contains(text, "flaky") &&
			strings.Contains(text, "failed twice") && strings.Contains(text, "boom") {
			foundRecovery = true
		}
	}
	if !foundRecovery {
		t.Fatalf("the recovery message does not name the tool and the error: %+v", second.Messages)
	}

	for i := 3; i <= 4; i++ {
		result, ok := lastToolResultContent(prov.requests[i])
		if !ok || !result.IsError {
			t.Fatalf("request %d refusal result = %+v, want an error result", i, result)
		}
		if !strings.Contains(result.Text, "duplicate call refused") || !strings.Contains(result.Text, "failed twice") {
			t.Fatalf("request %d refusal = %q, want the duplicate refusal", i, result.Text)
		}
	}

	recorded := false
	for _, ev := range recorder.events {
		if ev.Type != session.EventUserMessage || ev.Message == nil {
			continue
		}
		for _, block := range ev.Message.Blocks {
			if strings.Contains(block, "Recovery:") {
				recorded = true
			}
		}
	}
	if !recorded {
		t.Error("the recovery was not recorded as a user_message event")
	}
}

func TestDifferentArgumentsDoNotTriggerTheDuplicateGate(t *testing.T) {
	tool := &scriptedTool{name: "flaky", run: func(map[string]any) (string, error) {
		return "", errors.New("boom")
	}}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "flaky", map[string]any{"n": 1}),
		toolUseResponse("call-2", "flaky", map[string]any{"n": 1}),
		toolUseResponse("call-3", "flaky", map[string]any{"n": 2}),
		toolUseResponse("call-4", "flaky", map[string]any{"n": 2}),
		finalResponse("done"),
	}}
	loop := stuckLoop(t, prov, tool)

	if _, err := loop.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.runs != 4 {
		t.Fatalf("tool ran %d times, want 4", tool.runs)
	}
	for i := 1; i <= 4; i++ {
		result, ok := lastToolResultContent(prov.requests[i])
		if !ok {
			t.Fatalf("request %d has no tool result", i)
		}
		if strings.Contains(result.Text, "duplicate call refused") {
			t.Fatalf("request %d result = %q, want no duplicate refusal", i, result.Text)
		}
	}
}

func TestASuccessResetsTheFailureStreak(t *testing.T) {
	tool := &scriptedTool{name: "flaky", run: func(args map[string]any) (string, error) {
		if ok, _ := args["ok"].(bool); ok {
			return "ok\n", nil
		}
		return "", errors.New("boom")
	}}
	args := map[string]any{"n": 1}
	successArgs := map[string]any{"ok": true}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "flaky", args),
		toolUseResponse("call-2", "flaky", args),
		toolUseResponse("call-3", "flaky", successArgs),
		toolUseResponse("call-4", "flaky", args),
		toolUseResponse("call-5", "flaky", args),
		finalResponse("done"),
	}}
	loop := stuckLoop(t, prov, tool)

	if _, err := loop.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.runs != 5 {
		t.Fatalf("tool ran %d times, want 5: a success must reset the streak", tool.runs)
	}
	for i := 1; i <= 5; i++ {
		result, ok := lastToolResultContent(prov.requests[i])
		if !ok {
			t.Fatalf("request %d has no tool result", i)
		}
		if strings.Contains(result.Text, "duplicate call refused") {
			t.Fatalf("request %d result = %q, want no duplicate refusal", i, result.Text)
		}
	}
}

func TestASteerResetsTheStuckStreak(t *testing.T) {
	args := map[string]any{"n": 1}
	var loop *Loop
	steered := false
	tool := &scriptedTool{name: "flaky", run: func(map[string]any) (string, error) {
		if !steered {
			steered = true
			loop.EnqueueSteer("change the approach")
		}
		return "", errors.New("boom")
	}}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "flaky", args),
		toolUseResponse("call-2", "flaky", args),
		toolUseResponse("call-3", "flaky", args),
		finalResponse("done"),
	}}
	loop = stuckLoop(t, prov, tool)

	if _, err := loop.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.runs != 3 {
		t.Fatalf("the tool ran %d times, want 3: a steer resets the streak so the third call is not refused", tool.runs)
	}
	if len(prov.requests) != 4 {
		t.Fatalf("provider requests = %d, want 4", len(prov.requests))
	}
	if !containsUserText(prov.requests[1], "change the approach") {
		t.Fatal("the steer did not reach the second request")
	}
	if requestHasRecovery(prov.requests[1]) {
		t.Fatal("the first failure injected a recovery")
	}
	for i := 2; i <= 3; i++ {
		result, ok := lastToolResultContent(prov.requests[i])
		if !ok || !result.IsError || !strings.Contains(result.Text, "boom") {
			t.Fatalf("request %d result = %+v, want the real tool failure", i, result)
		}
		if strings.Contains(result.Text, "duplicate call refused") {
			t.Fatalf("request %d result = %q, want no duplicate refusal after a steer reset", i, result.Text)
		}
	}
	if requestHasRecovery(prov.requests[2]) {
		t.Fatal("the recovery was injected before the second failure after the steer")
	}
	if !requestHasRecovery(prov.requests[3]) {
		t.Fatal("the recovery did not reach the request after the second failure")
	}
}

func TestAShellNonZeroExitCountsAsFailure(t *testing.T) {
	tool := &scriptedTool{name: "shell", run: func(map[string]any) (string, error) {
		return "failed output\nexit status 1", nil
	}}
	args := map[string]any{"command": "false"}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "shell", args),
		toolUseResponse("call-2", "shell", args),
		toolUseResponse("call-3", "shell", args),
		finalResponse("done"),
	}}
	loop := stuckLoop(t, prov, tool)

	if _, err := loop.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.runs != 2 {
		t.Fatalf("shell tool ran %d times, want 2", tool.runs)
	}
	first, ok := lastToolResultContent(prov.requests[1])
	if !ok || first.IsError {
		t.Fatalf("first shell result = %+v, want a non-error output result", first)
	}
	third, ok := lastToolResultContent(prov.requests[3])
	if !ok || !third.IsError || !strings.Contains(third.Text, "duplicate call refused") {
		t.Fatalf("third shell result = %+v, want the duplicate refusal", third)
	}
}

func TestPollingToolsAreExemptFromStuckDetection(t *testing.T) {
	for _, name := range []string{"shell_output", "agent_wait"} {
		t.Run(name, func(t *testing.T) {
			tool := &scriptedTool{name: name, run: func(map[string]any) (string, error) {
				return "", errors.New("not done yet")
			}}
			args := map[string]any{"handle": "job_1"}
			responses := make([]*provider.Response, 0, 5)
			for i := 0; i < 4; i++ {
				responses = append(responses, toolUseResponse("call-"+string(rune('1'+i)), name, args))
			}
			responses = append(responses, finalResponse("done"))
			prov := &fakeProvider{responses: responses}
			loop := stuckLoop(t, prov, tool)

			if _, err := loop.Run(context.Background(), "go"); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if tool.runs != 4 {
				t.Fatalf("the polling tool ran %d times, want 4", tool.runs)
			}
			for i := 1; i <= 4; i++ {
				result, ok := lastToolResultContent(prov.requests[i])
				if !ok {
					t.Fatalf("request %d has no tool result", i)
				}
				if strings.Contains(result.Text, "duplicate call refused") {
					t.Fatalf("request %d result = %q, want no refusal for a polling tool", i, result.Text)
				}
			}
		})
	}
}

func TestStuckRecoveryDoesNotExtendTheTurnCap(t *testing.T) {
	tool := &scriptedTool{name: "flaky", run: func(map[string]any) (string, error) {
		return "", errors.New("boom")
	}}
	args := map[string]any{"n": 1}
	prov := &fakeProvider{responses: []*provider.Response{
		{
			Content: []provider.Content{
				{Type: provider.BlockToolUse, ID: "call-1", Name: "flaky", Input: args},
				{Type: provider.BlockToolUse, ID: "call-2", Name: "flaky", Input: args},
			},
			StopReason: "tool_use",
		},
		finalResponse("wrapped up"),
	}}
	loop := stuckLoop(t, prov, tool, func(o *Options) { o.MaxTurns = 2 })

	resp, err := loop.Run(context.Background(), "go")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "wrapped up" {
		t.Fatalf("final answer = %q, want wrapped up", resp.Text())
	}
	if len(prov.requests) != 2 {
		t.Fatalf("provider requests = %d, want 2 (the cap)", len(prov.requests))
	}
	if tool.runs != 2 {
		t.Fatalf("tool ran %d times, want 2", tool.runs)
	}
	if !requestHasRecovery(prov.requests[1]) {
		t.Error("the recovery did not reach the final turn's request")
	}
}

func TestStuckRecoveryQueueKeepsAllQueuedMessages(t *testing.T) {
	var state stuckState
	input := map[string]any{"n": 1}
	state.observe("first", input, "first: boom", true, -1, false)
	state.observe("first", input, "first: boom", true, -1, false)
	state.observe("second", input, "second: bang", true, -1, false)
	state.observe("second", input, "second: bang", true, -1, false)

	recovery := state.takeRecovery()
	if !strings.Contains(recovery, "the call first") || !strings.Contains(recovery, "the call second") {
		t.Fatalf("recovery = %q, want both queued messages", recovery)
	}
	if !strings.Contains(recovery, "\n\n") {
		t.Fatalf("recovery = %q, want a blank line between queued messages", recovery)
	}
	if got := state.takeRecovery(); got != "" {
		t.Fatalf("takeRecovery after drain = %q, want empty", got)
	}
}

func TestPollingSuccessDoesNotResetTheFailureStreak(t *testing.T) {
	args := map[string]any{"n": 1}
	flaky := &scriptedTool{name: "flaky", run: func(map[string]any) (string, error) {
		return "", errors.New("boom")
	}}
	poll := &scriptedTool{name: "shell_output", run: func(map[string]any) (string, error) {
		return "still running\n", nil
	}}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "flaky", args),
		toolUseResponse("call-2", "flaky", args),
		toolUseResponse("call-3", "shell_output", map[string]any{"handle": "job_1"}),
		toolUseResponse("call-4", "flaky", args),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(flaky, poll),
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if flaky.runs != 2 {
		t.Fatalf("flaky ran %d times, want 2: a successful poll must not reset the streak", flaky.runs)
	}
	if poll.runs != 1 {
		t.Fatalf("shell_output ran %d times, want 1", poll.runs)
	}
	result, ok := lastToolResultContent(prov.requests[4])
	if !ok || !result.IsError || !strings.Contains(result.Text, "duplicate call refused") {
		t.Fatalf("fourth call result = %+v, want the duplicate refusal", result)
	}
}

func TestShellExitStatusIsReadBeforeTheResultIsBounded(t *testing.T) {
	raw := strings.Repeat("x", 200) + "\nexit status 1"
	tool := &scriptedTool{name: "shell", run: func(map[string]any) (string, error) {
		return raw, nil
	}}
	args := map[string]any{"command": "false"}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "shell", args),
		toolUseResponse("call-2", "shell", args),
		toolUseResponse("call-3", "shell", args),
		finalResponse("done"),
	}}
	loop := stuckLoop(t, prov, tool, func(o *Options) { o.MaxToolResultBytes = 20 })

	if _, err := loop.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.runs != 2 {
		t.Fatalf("shell ran %d times, want 2: the exit status must be read before bounding", tool.runs)
	}
	first, ok := lastToolResultContent(prov.requests[1])
	if !ok || first.IsError {
		t.Fatalf("first shell result = %+v, want a non-error output result", first)
	}
	if strings.Contains(first.Text, "exit status 1") {
		t.Fatalf("the bounded result still contains the exit line (%q); the test is not exercising the cap", first.Text)
	}
	third, ok := lastToolResultContent(prov.requests[3])
	if !ok || !third.IsError {
		t.Fatalf("third shell result = %+v, want the duplicate refusal as an error", third)
	}
}

func TestFirstLineBoundedKeepsPrefixOnInvalidUTF8(t *testing.T) {
	line := strings.Repeat("a", 10) + "\xff" + strings.Repeat("b", 189)
	got := firstLineBounded(line, 200)
	if !utf8.ValidString(got) {
		t.Fatalf("firstLineBounded returned invalid UTF-8: %q", got)
	}
	if len(got) <= 100 {
		t.Fatalf("firstLineBounded kept only %d bytes, want the long prefix", len(got))
	}
	if strings.Contains(got, "\xff") {
		t.Fatalf("firstLineBounded kept the invalid byte: %q", got)
	}

	split := strings.Repeat("a", 99) + "â‚¬" + strings.Repeat("b", 50)
	cut := firstLineBounded(split, 100)
	if !utf8.ValidString(cut) || len(cut) != 99 {
		t.Fatalf("firstLineBounded with a split rune = %q (len %d), want 99 valid bytes", cut, len(cut))
	}
}
