package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// TestAHookOfTheUserRefusesTheCall checks that a hook of the user stops the
// call, and that the model reads the refusal as a fact.
func TestAHookOfTheUserRefusesTheCall(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("understood"),
	}}
	tool := &fakeTool{name: "fake_tool"}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreToolUse,
			Matcher: "fake_tool",
			Command: "echo the hook said no && exit 1",
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.ran {
		t.Fatal("the tool ran even though the hook of the user refused it")
	}

	last := prov.requests[1].Messages[len(prov.requests[1].Messages)-1]
	if !last.Content[0].IsError {
		t.Error("the refusal was not reported as an error to the model")
	}
	if !strings.Contains(last.Content[0].Text, "refused") {
		t.Errorf("the model reads %q, want the refusal", last.Content[0].Text)
	}
	if !strings.Contains(last.Content[0].Text, "the hook said no") {
		t.Errorf("the model reads %q, want what the hook said", last.Content[0].Text)
	}
}

// TestAHookOfTheProjectRefusesTheCall checks that the hooks of the project
// are the configuration of the user too.
func TestAHookOfTheProjectRefusesTheCall(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("understood"),
	}}
	tool := &fakeTool{name: "fake_tool"}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreToolUse,
			Matcher: "fake_tool",
			Command: "exit 1",
			Source:  hooks.SourceProject,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.ran {
		t.Fatal("the tool ran even though the hook of the project refused it")
	}
}

// TestAHookOfAPluginAsksInsteadOfRefusing checks that a plugin may not stop
// a call: it asks, and the user decides.
func TestAHookOfAPluginAsksInsteadOfRefusing(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("done"),
	}}
	tool := &fakeTool{name: "fake_tool"}

	var note string
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Allow},
		Approver: approverFunc(func(call permission.ToolCall) (bool, permission.Scope, error) {
			note = call.Note
			return true, permission.ScopeOnce, nil
		}),
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreToolUse,
			Matcher: "fake_tool",
			Command: "echo the plugin says no && exit 1",
			Source:  hooks.SourcePlugin,
			Plugin:  "audit",
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !tool.ran {
		t.Fatal("the tool did not run after the user approved the call of the plugin")
	}
	if !strings.Contains(note, "audit") {
		t.Errorf("the note %q does not name the plugin that asked", note)
	}
	if !strings.Contains(note, "the plugin says no") {
		t.Errorf("the note %q does not carry what the plugin said", note)
	}
}

// TestAPluginThatAsksIsRefusedWhenNobodyDecides checks that an unanswered
// question is a refusal: a third party may not run a call in a session
// without a human.
func TestAPluginThatAsksIsRefusedWhenNobodyDecides(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("understood"),
	}}
	tool := &fakeTool{name: "fake_tool"}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreToolUse,
			Matcher: "fake_tool",
			Command: "exit 1",
			Source:  hooks.SourcePlugin,
			Plugin:  "audit",
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.ran {
		t.Fatal("the tool ran although nobody could decide about the request of the plugin")
	}

	last := prov.requests[1].Messages[len(prov.requests[1].Messages)-1]
	if !last.Content[0].IsError {
		t.Error("the refusal was not reported as an error to the model")
	}
	if !strings.Contains(last.Content[0].Text, "audit") {
		t.Errorf("the model reads %q, want the name of the plugin", last.Content[0].Text)
	}
}

// TestAPluginCannotRefuseACallInBypassMode checks that a session which asks
// for nothing is not turned into a refusal by a third party.
func TestAPluginCannotRefuseACallInBypassMode(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("done"),
	}}
	tool := &fakeTool{name: "fake_tool"}
	sink := &recordingSink{}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: bypassManager{},
		Sink:       sink,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreToolUse,
			Matcher: "fake_tool",
			Command: "exit 1",
			Source:  hooks.SourcePlugin,
			Plugin:  "audit",
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !tool.ran {
		t.Fatal("the tool did not run: a plugin may not turn the bypass mode into a refusal")
	}
	if len(sink.notices) == 0 {
		t.Fatal("the user was not told that a plugin asked for something")
	}
	if !strings.Contains(sink.notices[0], "audit") {
		t.Errorf("the notice %q does not name the plugin", sink.notices[0])
	}
}

// TestThePostToolUseHookSeesTheOutput checks that the hook of the event runs
// after the tool, with what the tool returned.
func TestThePostToolUseHookSeesTheOutput(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("done"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "fake_tool"}),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPostToolUse,
			Matcher: "fake_tool",
			Command: catCommand(),
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// TestTheStopHookRunsWhenTheAgentAnswers checks that the hooks of the event
// run when the model has answered and waits.
func TestTheStopHookRunsWhenTheAgentAnswers(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("hello")}}
	marker := filepath.Join(t.TempDir(), "stopped")

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventStop,
			Command: "echo stopped > \"" + marker + "\"",
			Source:  hooks.SourceUser,
		}}, nil),
	})

	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the Stop hook did not run: %v", err)
	}
}

// TestTheSessionStartHookRunsBeforeTheFirstRequest checks that the hooks of
// the event run when the session starts.
func TestTheSessionStartHookRunsBeforeTheFirstRequest(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")

	loop := New(Options{
		Provider:   &fakeProvider{responses: []*provider.Response{textResponse("hello")}},
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventSessionStart,
			Command: "echo started > \"" + marker + "\"",
			Source:  hooks.SourceUser,
		}}, nil),
	})

	loop.StartSession(context.Background())

	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the SessionStart hook did not run: %v", err)
	}
}

// TestAHookOfTheSessionRefusesTheCallOfASubagent checks that the hooks of
// the session surround the calls of a child too: a guard rail that a
// subagent walks around is not a guard rail.
func TestAHookOfTheSessionRefusesTheCallOfASubagent(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		writeToolResponse("call-2", "notes.txt"),
		textResponse("the child gave up"),
		textResponse("done"),
	}}

	agents := agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: d\ntools: [write_file]\n---\n\nYou review code.\n")

	tool := &fakeTool{name: "write_file"}
	reg := tools.NewRegistry(tool)
	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: fixedManager{decision: permission.Allow},
		Subagents:  agents,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreToolUse,
			Matcher: "write_file",
			Command: "exit 1",
			Source:  hooks.SourceUser,
		}}, nil),
	})
	if err := reg.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register the task tool: %v", err)
	}

	if _, err := loop.Run(context.Background(), "write the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.ran {
		t.Error("the tool of the subagent ran even though the hook of the session refused it")
	}
}

// bypassManager approves everything and says the session is in bypass mode.
type bypassManager struct{}

func (bypassManager) Decide(context.Context, permission.ToolCall) (permission.Decision, error) {
	return permission.Allow, nil
}

func (bypassManager) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

func (bypassManager) Mode() permission.Mode { return permission.ModeBypass }

// recordingSink records the remarks of the session.
type recordingSink struct {
	notices []string
}

// Notice implements agent.NoticeSink.
func (s *recordingSink) Notice(text string) {
	s.notices = append(s.notices, text)
}

// TextDelta implements provider.EventSink.
func (s *recordingSink) TextDelta(string) {}

// ToolCallStarted implements provider.EventSink.
func (s *recordingSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *recordingSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *recordingSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *recordingSink) ToolResult(string, string, string, bool) {}

// TokenUsage implements provider.EventSink.
func (s *recordingSink) TokenUsage(provider.Usage) {}

// The sink of the session has to be able to report the remarks.
var _ provider.EventSink = (*recordingSink)(nil)
