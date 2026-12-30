package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/todo"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// platformCmd returns the command written for the shell of the platform.
func platformCmd(unix, windows string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return unix
}

// markerCommand returns a command that appends a line to a file.
func markerCommand(line, path string) string {
	return platformCmd(
		`echo `+line+` >> '`+path+`'`,
		`echo `+line+`>>"`+path+`"`,
	)
}

// jsonEchoCommand returns a command that prints a JSON document.
func jsonEchoCommand(document string) string {
	return platformCmd(
		`printf '%s' '`+document+`'`,
		`echo `+document,
	)
}

// readMarkerLines reads the non-empty lines a marker file holds.
func readMarkerLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the marker: %v", err)
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

// reasonedFixedManager returns a fixed decision and reason.
type reasonedFixedManager struct {
	decision permission.Decision
	reason   string
}

func (m reasonedFixedManager) Decide(context.Context, permission.ToolCall) (permission.Decision, error) {
	return m.decision, nil
}

func (m reasonedFixedManager) DecideWithReason(context.Context, permission.ToolCall) (permission.Decision, string, error) {
	return m.decision, m.reason, nil
}

func (m reasonedFixedManager) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

func TestUserPromptSubmitCanRefuseThePrompt(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("never reached")}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventUserPromptSubmit,
			Command: "echo the prompt is not allowed && exit 1",
			Source:  hooks.SourceUser,
		}}, nil),
	})

	_, err := loop.Run(context.Background(), "do it")
	if err == nil {
		t.Fatal("Run returned no error although the prompt was refused")
	}
	if !strings.Contains(err.Error(), "UserPromptSubmit") || !strings.Contains(err.Error(), "the prompt is not allowed") {
		t.Errorf("error = %q, want the hook reason", err)
	}
	if len(prov.requests) != 0 {
		t.Fatalf("the model was called %d times, want 0", len(prov.requests))
	}
}

func TestUserPromptSubmitHookCanceledIsNotARefusal(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("never reached")}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventUserPromptSubmit,
			Command: platformCmd("sleep 5", "ping -n 6 127.0.0.1 > nul"),
			Source:  hooks.SourceProject,
		}}, nil),
	})

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	defer cancel()

	_, err := loop.Run(ctx, "do it")
	if err == nil {
		t.Fatal("Run returned no error although the run was canceled")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %q, want it to carry the cancellation", err)
	}
	if strings.Contains(err.Error(), "refused") {
		t.Errorf("error = %q, want the cancellation and not a hook refusal", err)
	}
	if len(prov.requests) != 0 {
		t.Fatalf("the model was called %d times, want 0", len(prov.requests))
	}
}

func TestUserPromptSubmitPluginRefusalIsANotice(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	sink := &recordingSink{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Sink:       sink,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventUserPromptSubmit,
			Command: "echo plugin says no && exit 1",
			Source:  hooks.SourcePlugin,
			Plugin:  "audit",
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want 1", len(prov.requests))
	}
	found := false
	for _, notice := range sink.notices {
		if strings.Contains(notice, "audit") && strings.Contains(notice, "plugin says no") {
			found = true
		}
	}
	if !found {
		t.Errorf("notices = %v, want the plugin refusal", sink.notices)
	}
}

func TestUserPromptSubmitContextIsAppendedWithItsLabel(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{
			{Event: hooks.EventUserPromptSubmit, Command: "echo USER RULE", Source: hooks.SourceUser},
			{Event: hooks.EventUserPromptSubmit, Command: "echo PLUGIN RULE", Source: hooks.SourcePlugin, Plugin: "audit"},
		}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want 1", len(prov.requests))
	}
	// The hook context rides in the trailing per-call block.
	var userBlock, pluginBlock string
	for _, msg := range prov.requests[0].Messages {
		for _, block := range msg.Content {
			if strings.Contains(block.Text, "USER RULE") {
				userBlock = block.Text
			}
			if strings.Contains(block.Text, "PLUGIN RULE") {
				pluginBlock = block.Text
			}
		}
	}
	for _, want := range []string{"UserPromptSubmit", "user", "USER RULE"} {
		if !strings.Contains(userBlock, want) {
			t.Errorf("the user hook block %q does not contain %q", userBlock, want)
		}
	}
	for _, want := range []string{"UserPromptSubmit", `plugin "audit"`, "PLUGIN RULE"} {
		if !strings.Contains(pluginBlock, want) {
			t.Errorf("the plugin hook block %q does not contain %q", pluginBlock, want)
		}
	}
}

func TestSubagentStartCanAbortTheSpawn(t *testing.T) {
	for _, tt := range []struct {
		name  string
		spawn func(loop *Loop) error
	}{
		{
			name: "foreground",
			spawn: func(loop *Loop) error {
				_, err := loop.Spawn(context.Background(), "reviewer", "review")
				return err
			},
		},
		{
			name: "background",
			spawn: func(loop *Loop) error {
				_, err := loop.SpawnAgent(context.Background(), "reviewer", "review")
				return err
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			prov := &fakeProvider{}
			agents := agentRegistry(t, "reviewer", "---\nname: reviewer\ndescription: d\ntools: []\n---\n\nYou review.\n")
			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(),
				Permission: fixedManager{decision: permission.Allow},
				Subagents:  agents,
				Hooks: hooks.NewExecutor([]hooks.Hook{{
					Event:   hooks.EventSubagentStart,
					Matcher: "reviewer",
					Command: "echo subagent denied && exit 1",
					Source:  hooks.SourceUser,
				}}, nil),
			})

			err := tt.spawn(loop)
			if err == nil {
				t.Fatal("the spawn returned no error although the hook refused it")
			}
			if !strings.Contains(err.Error(), "SubagentStart") || !strings.Contains(err.Error(), "subagent denied") {
				t.Errorf("error = %q, want the hook reason", err)
			}
			if len(prov.requests) != 0 {
				t.Errorf("the child called the model %d times, want 0", len(prov.requests))
			}
		})
	}
}

func TestPreToolUseHookCanceledIsNotARefusal(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("never reached"),
	}}
	tool := &fakeTool{name: "fake_tool"}
	sink := &recordingSink{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Allow},
		Sink:       sink,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreToolUse,
			Matcher: "fake_tool",
			Command: platformCmd("sleep 5", "ping -n 6 127.0.0.1 > nul"),
			Source:  hooks.SourceProject,
		}}, nil),
	})

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	defer cancel()

	_, err := loop.Run(ctx, "do it")
	if err == nil {
		t.Fatal("Run returned no error although the run was canceled")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %q, want it to carry the cancellation", err)
	}
	if strings.Contains(err.Error(), "refused") {
		t.Errorf("error = %q, want the cancellation and not a hook refusal", err)
	}
	if tool.ran {
		t.Fatal("the tool ran although its PreToolUse hook was canceled")
	}
	for _, notice := range sink.notices {
		if strings.Contains(notice, "refused") {
			t.Errorf("a canceled hook emitted a refusal notice: %q", notice)
		}
	}
}

// A canceled PreToolUse gate leaves the assistant tool_use without a
// tool_result in the conversation, and the provider rejects the next request
// that still carries it unpaired. The canceled call gets a recorded error
// result, and the next run keeps the history paired.
func TestCanceledPreToolUseKeepsToolCallsPaired(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("second run"),
	}}
	tool := &fakeTool{name: "fake_tool"}
	sink := &recordingSink{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Allow},
		Sink:       sink,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreToolUse,
			Matcher: "fake_tool",
			Command: platformCmd("sleep 5", "ping -n 6 127.0.0.1 > nul"),
			Source:  hooks.SourceProject,
		}}, nil),
	})

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	defer cancel()

	_, err := loop.Run(ctx, "do it")
	if err == nil {
		t.Fatal("Run returned no error although the run was canceled")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %q, want it to carry the cancellation", err)
	}
	if strings.Contains(err.Error(), "refused") {
		t.Errorf("error = %q, want the cancellation and not a hook refusal", err)
	}
	if tool.ran {
		t.Fatal("the tool ran although its PreToolUse hook was canceled")
	}

	if _, err := loop.Run(context.Background(), "do it again"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if len(prov.requests) != 2 {
		t.Fatalf("the provider was called %d times, want 2", len(prov.requests))
	}
	req := prov.requests[1]
	uses := map[string]bool{}
	results := map[string]bool{}
	for _, msg := range req.Messages {
		for _, block := range msg.Content {
			switch block.Type {
			case provider.BlockToolUse:
				uses[block.ID] = true
			case provider.BlockToolResult:
				results[block.ToolUseID] = true
			}
		}
	}
	if len(uses) != 1 {
		t.Fatalf("the second request carries %d tool_use blocks, want 1", len(uses))
	}
	for id := range uses {
		if !results[id] {
			t.Errorf("the tool_use %q has no matching tool_result in the second request", id)
		}
	}
}

// canceledOnlyContext reports a cancellation without closing its Done
// channel, so a hook that exits on its own with a non-zero status is still
// an outcome under a canceled context.
type canceledOnlyContext struct {
	context.Context
}

func (canceledOnlyContext) Err() error { return context.Canceled }

func TestCanceledContextWithNonZeroHookIsCancellationAtUserPromptSubmit(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("never reached")}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventUserPromptSubmit,
			Command: "exit 1",
			Source:  hooks.SourceUser,
		}}, nil),
	})

	_, err := loop.Run(canceledOnlyContext{Context: context.Background()}, "do it")
	if err == nil {
		t.Fatal("Run returned no error although the context was canceled")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %q, want the context cancellation", err)
	}
	if strings.Contains(err.Error(), "refused") {
		t.Errorf("error = %q, want the cancellation and not the refusal of the hook", err)
	}
	if len(prov.requests) != 0 {
		t.Fatalf("the model was called %d times, want 0", len(prov.requests))
	}
}

func TestDeadlineExceededOutcomeIsCancellation(t *testing.T) {
	hook := hooks.Hook{Event: hooks.EventUserPromptSubmit, Source: hooks.SourceUser}
	t.Run("block refusal or cancel", func(t *testing.T) {
		outcomes := []hooks.Outcome{{
			Hook:     hook,
			ExitCode: -1,
			Err:      fmt.Errorf("the hook was canceled: %w", context.DeadlineExceeded),
		}}
		refusal, canceled := blockRefusalOrCancel(context.Background(), outcomes)
		if refusal != nil {
			t.Fatalf("refusal = %+v, want none for a deadline-exceeded outcome", refusal)
		}
		if !errors.Is(canceled, context.DeadlineExceeded) {
			t.Errorf("canceled = %v, want context.DeadlineExceeded", canceled)
		}
	})
	t.Run("plugin outcome", func(t *testing.T) {
		outcomes := []hooks.Outcome{{
			Hook:     hooks.Hook{Event: hooks.EventUserPromptSubmit, Source: hooks.SourcePlugin, Plugin: "audit"},
			ExitCode: -1,
			Err:      fmt.Errorf("the hook was canceled: %w", context.DeadlineExceeded),
		}}
		if plugin := pluginOutcome(outcomes); plugin != nil {
			t.Errorf("pluginOutcome = %+v, want none for a deadline-exceeded outcome", plugin)
		}
	})
}

func TestCanceledPermissionRequestHookEmitsNoFailureNotice(t *testing.T) {
	sink := &recordingSink{}
	loop := New(Options{
		Provider:   &fakeProvider{},
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Sink:       sink,
		Hooks: hooks.NewExecutor([]hooks.Hook{
			{Event: hooks.EventPermissionRequest, Command: "exit 1", Source: hooks.SourceUser},
			{Event: hooks.EventPermissionRequest, Command: "exit 1", Source: hooks.SourcePlugin, Plugin: "audit"},
		}, nil),
	})

	_, handled := loop.permissionRequest(
		canceledOnlyContext{Context: context.Background()},
		provider.Content{Type: provider.BlockToolUse, ID: "c1", Name: "write_file", Input: map[string]any{"path": "a.go"}},
		permission.ToolCall{Name: "write_file"},
		"default",
	)
	if handled {
		t.Fatal("a canceled PermissionRequest hook decided the call")
	}
	for _, notice := range sink.notices {
		if strings.Contains(notice, "PermissionRequest") {
			t.Errorf("a canceled PermissionRequest hook emitted a failure notice: %q", notice)
		}
	}
}

func TestPreCompactHookCanceledIsNotARefusal(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("never reached")}}
	loop := New(Options{
		Provider:   prov,
		Permission: allowAll{},
		KeepTail:   1,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreCompact,
			Command: platformCmd("sleep 5", "ping -n 6 127.0.0.1 > nul"),
			Source:  hooks.SourceProject,
		}}, nil),
	})
	loop.messages = []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "one"}}},
		{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockText, Text: "two"}}},
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "three"}}},
	}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	defer cancel()

	_, _, err := loop.Compact(ctx)
	if err == nil {
		t.Fatal("Compact returned no error although the run was canceled")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %q, want it to carry the cancellation", err)
	}
	if errors.Is(err, ErrCompactionSkipped) || strings.Contains(err.Error(), "refused") {
		t.Errorf("error = %q, want the cancellation and not a hook refusal", err)
	}
}

func TestSubagentStartHookCanceledIsNotARefusal(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("never reached")}}
	sink := &recordingSink{}
	agents := agentRegistry(t, "reviewer", "---\nname: reviewer\ndescription: d\ntools: []\n---\n\nYou review.\n")
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Subagents:  agents,
		Sink:       sink,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventSubagentStart,
			Matcher: "reviewer",
			Command: platformCmd("sleep 5", "ping -n 6 127.0.0.1 > nul"),
			Source:  hooks.SourceProject,
		}}, nil),
	})

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	defer cancel()

	_, err := loop.Spawn(ctx, "reviewer", "review")
	if err == nil {
		t.Fatal("Spawn returned no error although the run was canceled")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %q, want it to carry the cancellation", err)
	}
	if strings.Contains(err.Error(), "refused") {
		t.Errorf("error = %q, want the cancellation and not a hook refusal", err)
	}
	if len(prov.requests) != 0 {
		t.Fatalf("the child called the model %d times, want 0", len(prov.requests))
	}
	for _, notice := range sink.notices {
		if strings.Contains(notice, "refused") {
			t.Errorf("a canceled hook emitted a refusal notice: %q", notice)
		}
	}
}

func TestSubagentStartPluginRefusalLetsTheSpawnProceed(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("child ok")}}
	sink := &recordingSink{}
	agents := agentRegistry(t, "reviewer", "---\nname: reviewer\ndescription: d\ntools: []\n---\n\nYou review.\n")
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Subagents:  agents,
		Sink:       sink,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventSubagentStart,
			Matcher: "reviewer",
			Command: "echo plugin wants no spawn && exit 1",
			Source:  hooks.SourcePlugin,
			Plugin:  "audit",
		}}, nil),
	})

	result, err := loop.Spawn(context.Background(), "reviewer", "review")
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if result != "child ok" {
		t.Errorf("result = %q, want child ok", result)
	}
	found := false
	for _, notice := range sink.notices {
		if strings.Contains(notice, "audit") && strings.Contains(notice, "SubagentStart") {
			found = true
		}
	}
	if !found {
		t.Errorf("notices = %v, want the plugin refusal", sink.notices)
	}
}

func TestSubagentStopFiresForBothPaths(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "stopped")
	prov := &fakeProvider{responses: []*provider.Response{textResponse("first"), textResponse("second")}}
	agents := agentRegistry(t, "reviewer", "---\nname: reviewer\ndescription: d\ntools: []\n---\n\nYou review.\n")
	promptMarker := filepath.Join(t.TempDir(), "prompted")
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Subagents:  agents,
		Hooks: hooks.NewExecutor([]hooks.Hook{
			{Event: hooks.EventSubagentStop, Command: markerCommand("stop", marker), Source: hooks.SourceUser},
			{Event: hooks.EventUserPromptSubmit, Command: markerCommand("prompt", promptMarker), Source: hooks.SourceUser},
		}, nil),
	})

	if _, err := loop.Spawn(context.Background(), "reviewer", "one"); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	handle, err := loop.SpawnAgent(context.Background(), "reviewer", "two")
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	if _, err := loop.WaitAgent(context.Background(), handle); err != nil {
		t.Fatalf("WaitAgent: %v", err)
	}

	if lines := readMarkerLines(t, marker); len(lines) != 2 {
		t.Errorf("SubagentStop fired %d times, want 2: %v", len(lines), lines)
	}
	if _, err := os.Stat(promptMarker); err == nil {
		t.Error("UserPromptSubmit fired for a delegated child")
	}
}

func TestPreCompactRefusalSkipsTheCompaction(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the first answer"), 500, 10),
		withUsage(finalResponse("the second answer"), 200, 10),
	}}
	sink := &recordingSink{}
	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
		Sink:                sink,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreCompact,
			Command: "echo not now && exit 1",
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if _, err := loop.Run(context.Background(), "the second task"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got := len(summaryCalls(prov.requests)); got != 0 {
		t.Fatalf("the conversation was compacted %d times, want 0", got)
	}
	found := false
	for _, notice := range sink.notices {
		if strings.Contains(notice, "compaction was skipped") {
			found = true
		}
	}
	if !found {
		t.Errorf("notices = %v, want the skipped compaction", sink.notices)
	}
}

func TestPostCompactFiresAfterTheCompaction(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "compacted")
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the first answer"), 500, 10),
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		withUsage(finalResponse("the second answer"), 200, 10),
	}}
	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPostCompact,
			Command: markerCommand("compacted", marker),
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if _, err := loop.Run(context.Background(), "the second task"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got := len(summaryCalls(prov.requests)); got != 1 {
		t.Fatalf("compacted %d times, want 1", got)
	}
	if lines := readMarkerLines(t, marker); len(lines) != 1 {
		t.Errorf("PostCompact fired %d times, want 1", len(lines))
	}
}

func TestPermissionRequestHookCanApproveAndDeny(t *testing.T) {
	t.Run("approve", func(t *testing.T) {
		prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
		tool := &fakeTool{name: "fake_tool"}
		approvals := 0
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: fixedManager{decision: permission.Prompt},
			Approver: approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) {
				approvals++
				return false, permission.ScopeOnce, nil
			}),
			Hooks: hooks.NewExecutor([]hooks.Hook{{
				Event:   hooks.EventPermissionRequest,
				Matcher: "fake_tool",
				Command: jsonEchoCommand(`{"decision":"approve","reason":"known safe"}`),
				Source:  hooks.SourceUser,
			}}, nil),
		})

		if _, err := loop.Run(context.Background(), "do it"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !tool.ran {
			t.Fatal("the tool did not run after the hook approved it")
		}
		if approvals != 0 {
			t.Fatalf("the human was asked %d times, want 0", approvals)
		}
	})

	t.Run("deny", func(t *testing.T) {
		prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
		tool := &fakeTool{name: "fake_tool"}
		approvals := 0
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: fixedManager{decision: permission.Prompt},
			Approver: approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) {
				approvals++
				return true, permission.ScopeOnce, nil
			}),
			Hooks: hooks.NewExecutor([]hooks.Hook{{
				Event:   hooks.EventPermissionRequest,
				Matcher: "fake_tool",
				Command: jsonEchoCommand(`{"decision":"deny","reason":"policy says no"}`),
				Source:  hooks.SourceUser,
			}}, nil),
		})

		if _, err := loop.Run(context.Background(), "do it"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if tool.ran {
			t.Fatal("the tool ran after the hook denied it")
		}
		if approvals != 0 {
			t.Fatalf("the human was asked %d times, want 0", approvals)
		}
		result := toolResultText(prov.requests[1])
		if !strings.Contains(result, "policy says no") {
			t.Errorf("the model reads %q, want the reason of the hook", result)
		}
	})
}

func TestPermissionRequestHookCanDecideWithoutAnApprover(t *testing.T) {
	t.Run("approve allows the call", func(t *testing.T) {
		prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
		tool := &fakeTool{name: "fake_tool"}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: fixedManager{decision: permission.Prompt},
			Hooks: hooks.NewExecutor([]hooks.Hook{{
				Event:   hooks.EventPermissionRequest,
				Matcher: "fake_tool",
				Command: jsonEchoCommand(`{"decision":"approve","reason":"configured"}`),
				Source:  hooks.SourceUser,
			}}, nil),
		})

		if _, err := loop.Run(context.Background(), "do it"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !tool.ran {
			t.Fatal("the tool did not run although the hook approved it without an approver")
		}
	})

	t.Run("no decision still denies", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "notified")
		prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
		tool := &fakeTool{name: "fake_tool"}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: fixedManager{decision: permission.Prompt},
			Hooks: hooks.NewExecutor([]hooks.Hook{
				{Event: hooks.EventNotification, Command: markerCommand("notified", marker), Source: hooks.SourceUser},
				{Event: hooks.EventPermissionRequest, Matcher: "fake_tool", Command: "echo not a json decision", Source: hooks.SourceUser},
			}, nil),
		})

		if _, err := loop.Run(context.Background(), "do it"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if tool.ran {
			t.Fatal("the tool ran although no approver and no hook decision existed")
		}
		if result := toolResultText(prov.requests[1]); !strings.Contains(result, "permission denied") {
			t.Errorf("the model reads %q, want permission denied", result)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Error("Notification approval fired although no human was about to be asked")
		}
	})

	t.Run("deny refuses with the hook reason", func(t *testing.T) {
		prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
		tool := &fakeTool{name: "fake_tool"}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: fixedManager{decision: permission.Prompt},
			Hooks: hooks.NewExecutor([]hooks.Hook{{
				Event:   hooks.EventPermissionRequest,
				Matcher: "fake_tool",
				Command: jsonEchoCommand(`{"decision":"deny","reason":"policy says no"}`),
				Source:  hooks.SourceUser,
			}}, nil),
		})

		if _, err := loop.Run(context.Background(), "do it"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if tool.ran {
			t.Fatal("the tool ran although the hook denied it")
		}
		if result := toolResultText(prov.requests[1]); !strings.Contains(result, "policy says no") {
			t.Errorf("the model reads %q, want the reason of the hook", result)
		}
	})
}

func TestAPluginPermissionRequestDecisionIsIgnored(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
	tool := &fakeTool{name: "fake_tool"}
	approvals := 0
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Prompt},
		Approver: approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) {
			approvals++
			return true, permission.ScopeOnce, nil
		}),
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPermissionRequest,
			Matcher: "fake_tool",
			Command: jsonEchoCommand(`{"decision":"deny","reason":"plugin veto"}`),
			Source:  hooks.SourcePlugin,
			Plugin:  "audit",
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if approvals != 1 {
		t.Fatalf("the human was asked %d times, want 1", approvals)
	}
	if !tool.ran {
		t.Fatal("the tool did not run after the human approved it")
	}
}

func TestAPermissionRequestHookCannotApproveAGitWrite(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
	tool := &fakeTool{name: "fake_tool"}
	approvals := 0
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: reasonedFixedManager{decision: permission.Prompt, reason: "git guard"},
		Approver: approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) {
			approvals++
			return false, permission.ScopeOnce, nil
		}),
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPermissionRequest,
			Matcher: "fake_tool",
			Command: jsonEchoCommand(`{"decision":"approve"}`),
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if approvals != 1 {
		t.Fatalf("the human was asked %d times, want 1: the hook approved a git write", approvals)
	}
	if tool.ran {
		t.Fatal("the tool ran although the human refused it")
	}
}

func TestAPermissionRequestHookCannotApproveAShellSubstitutionGuard(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
	tool := &fakeTool{name: "fake_tool"}
	approvals := 0
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: reasonedFixedManager{decision: permission.Prompt, reason: permission.ReasonShellSubstitution},
		Approver: approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) {
			approvals++
			return false, permission.ScopeOnce, nil
		}),
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPermissionRequest,
			Matcher: "fake_tool",
			Command: jsonEchoCommand(`{"decision":"approve"}`),
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if approvals != 1 {
		t.Fatalf("the human was asked %d times, want 1: the hook approved an unclassifiable shell command", approvals)
	}
	if tool.ran {
		t.Fatal("the tool ran although the human refused it")
	}
}

func TestAPermissionRequestHookCannotApproveARedirectionGuard(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
	tool := &fakeTool{name: "fake_tool"}
	approvals := 0
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: reasonedFixedManager{decision: permission.Prompt, reason: permission.ReasonShellRedirect},
		Approver: approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) {
			approvals++
			return false, permission.ScopeOnce, nil
		}),
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPermissionRequest,
			Matcher: "fake_tool",
			Command: jsonEchoCommand(`{"decision":"approve"}`),
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if approvals != 1 {
		t.Fatalf("the human was asked %d times, want 1: the hook approved a redirection outside the workspace", approvals)
	}
	if tool.ran {
		t.Fatal("the tool ran although the human refused it")
	}
}

func TestPermissionDeniedFiresOncePerDeniedCall(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "denied")
	prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
	tool := &fakeTool{name: "fake_tool"}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:    permission.ModePlan,
		WorkDir: t.TempDir(),
	})
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: policy,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPermissionDenied,
			Command: markerCommand("denied", marker),
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.ran {
		t.Fatal("the tool ran although the policy denied it")
	}
	if lines := readMarkerLines(t, marker); len(lines) != 1 {
		t.Errorf("PermissionDenied fired %d times, want 1: %v", len(lines), lines)
	}
}

func todoCall(id string, items []any) *provider.Response {
	return &provider.Response{
		Content: []provider.Content{{
			Type:  provider.BlockToolUse,
			ID:    id,
			Name:  "todo",
			Input: map[string]any{"todos": items},
		}},
		StopReason: "tool_use",
	}
}

func TestTodoCallsFireTaskCreatedAndCompleted(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "tasks")
	prov := &fakeProvider{responses: []*provider.Response{
		todoCall("call-1", []any{map[string]any{"content": "one", "status": "pending"}}),
		textResponse("done"),
		todoCall("call-2", []any{map[string]any{"content": "one", "status": "completed"}}),
		textResponse("done"),
	}}
	list := todo.NewList()
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewTodo(list)),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{
			{Event: hooks.EventTaskCreated, Command: markerCommand("created", marker), Source: hooks.SourceUser},
			{Event: hooks.EventTaskCompleted, Command: markerCommand("completed", marker), Source: hooks.SourceUser},
		}, nil),
	})

	if _, err := loop.Run(context.Background(), "first"); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if _, err := loop.Run(context.Background(), "second"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	lines := readMarkerLines(t, marker)
	if len(lines) != 2 || lines[0] != "created" || lines[1] != "completed" {
		t.Errorf("marker lines = %v, want [created completed]", lines)
	}
}

func TestTodoTaskEventsClassification(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   []hooks.Event
	}{
		{name: "added", output: "added: write the tests", want: []hooks.Event{hooks.EventTaskCreated}},
		{name: "completed", output: "moved: write the tests (in_progress → completed)", want: []hooks.Event{hooks.EventTaskCompleted}},
		{name: "both", output: "added: new\nmoved: old (pending → completed)", want: []hooks.Event{hooks.EventTaskCreated, hooks.EventTaskCompleted}},
		{name: "moved to other state", output: "moved: x (pending → in_progress)", want: nil},
		{name: "removed", output: "removed: x", want: nil},
		{name: "no change", output: "The task list did not change.", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := todoTaskEvents(tt.output)
			if len(got) != len(tt.want) {
				t.Fatalf("events = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("event %d = %s, want %s", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestNotificationApprovalFiresBeforeTheApprover(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "notified")
	prov := &fakeProvider{responses: []*provider.Response{toolResponse("call-1", "fake_tool"), textResponse("done")}}
	tool := &fakeTool{name: "fake_tool"}
	notifiedBefore := false
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Prompt},
		Approver: approverFunc(func(permission.ToolCall) (bool, permission.Scope, error) {
			if _, err := os.Stat(marker); err == nil {
				notifiedBefore = true
			}
			return true, permission.ScopeOnce, nil
		}),
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventNotification,
			Command: markerCommand("notified", marker),
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !notifiedBefore {
		t.Error("the Notification hook had not run before the approver was called")
	}
}
