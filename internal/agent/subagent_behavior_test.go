package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// behaviorSubagentSink records the life of the subagents of a session.
type behaviorSubagentSink struct {
	started    []string
	activities []string
	finished   []string
	failed     []string
}

var _ SubagentSink = (*behaviorSubagentSink)(nil)

// TextDelta implements provider.EventSink.
func (s *behaviorSubagentSink) TextDelta(string) {}

// ToolCallStarted implements provider.EventSink.
func (s *behaviorSubagentSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *behaviorSubagentSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *behaviorSubagentSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *behaviorSubagentSink) ToolResult(string, string, string, bool) {}

// TokenUsage implements provider.EventSink.
func (s *behaviorSubagentSink) TokenUsage(provider.Usage) {}

// SubagentStarted implements SubagentSink.
func (s *behaviorSubagentSink) SubagentStarted(name string) {
	s.started = append(s.started, name)
}

// SubagentActivity implements SubagentSink.
func (s *behaviorSubagentSink) SubagentActivity(name, activity string) {
	s.activities = append(s.activities, activity)
}

// SubagentFinished implements SubagentSink.
func (s *behaviorSubagentSink) SubagentFinished(name string, usage provider.Usage) {
	s.finished = append(s.finished, name)
}

// SubagentFailed implements SubagentSink.
func (s *behaviorSubagentSink) SubagentFailed(name string, err error) {
	s.failed = append(s.failed, name)
}

// TestTheConversationOfTheChildDoesNotReachTheParent checks what the parent
// learns about the work of a subagent.
//
// The parent gets the result of the child and nothing else: the text of the
// child is the conversation of the child, and a parent that reads it would
// carry the whole investigation into its own context.
func TestTheConversationOfTheChildDoesNotReachTheParent(t *testing.T) {
	sink := &behaviorSubagentSink{}
	child := &childSink{name: "reviewer", sink: sink}

	child.TextDelta("the text of the child")
	child.ToolCallStarted("call-1", "read_file")
	child.ToolCallDelta("call-1", `{"path":`)
	child.ToolResult("call-1", "read_file", "the output of the tool", false)
	child.TokenUsage(provider.Usage{InputTokens: 10, OutputTokens: 5})

	if len(sink.activities) != 0 {
		t.Errorf("the parent was told about %v, want nothing until a tool call is over",
			sink.activities)
	}

	child.ToolCallCompleted("call-1", "read_file", map[string]any{"path": "a.go"})

	if len(sink.activities) != 1 {
		t.Fatalf("the parent was told about %v, want one line", sink.activities)
	}
	if sink.activities[0] != "read_file a.go" {
		t.Errorf("the parent was told %q, want the line that names the target", sink.activities[0])
	}
}

// TestAChildWithoutASinkIsSilent checks that a session that does not report
// the subagents does not break when a subagent works.
func TestAChildWithoutASinkIsSilent(t *testing.T) {
	child := &childSink{name: "reviewer"}

	child.TextDelta("the text of the child")
	child.ToolCallCompleted("call-1", "read_file", map[string]any{"path": "a.go"})
	child.ToolResult("call-1", "read_file", "the output of the tool", false)
}

// TestTruncateResultAnnouncesTheCut checks the cap of the result of a
// subagent.
//
// A result that stops in the middle without saying so reads as the whole
// answer, and the model would act on a part of it.
func TestTruncateResultAnnouncesTheCut(t *testing.T) {
	result := truncateResult(strings.Repeat("a", maxSubagentResultBytes+10))

	if !strings.HasPrefix(result, strings.Repeat("a", maxSubagentResultBytes)) {
		t.Error("the result does not keep the head of the answer")
	}
	if !strings.Contains(result, "[truncated 10 bytes]") {
		t.Errorf("the result does not report the cut: %q", result[len(result)-40:])
	}

	short := truncateResult("a short answer")
	if short != "a short answer" {
		t.Errorf("the result = %q, want it unchanged", short)
	}
}

// TestTheRefusedTaskToolRefuses checks the task tool of a subagent.
//
// The depth limit is one: a subagent does not spawn another subagent. The
// tool stays in the registry of the child, so a model that calls it anyway
// reads a precise answer.
func TestTheRefusedTaskToolRefuses(t *testing.T) {
	tool := &refusedTask{}

	if tool.Name() != taskToolName {
		t.Errorf("the name is %q, want %q", tool.Name(), taskToolName)
	}
	if !strings.Contains(tool.Description(), "depth limit") {
		t.Errorf("the description %q does not name the depth limit", tool.Description())
	}

	schema := tool.Schema()
	properties, _ := schema["properties"].(map[string]any)
	for _, name := range []string{"agent", "prompt"} {
		if _, ok := properties[name]; !ok {
			t.Errorf("the schema does not declare the argument %q", name)
		}
	}

	out, err := tool.Run(context.Background(), map[string]any{
		"agent":  "reviewer",
		"prompt": "review the code",
	})
	if err == nil {
		t.Fatalf("the call was accepted, got the output %q", out)
	}
	if !strings.Contains(err.Error(), "depth limit") {
		t.Errorf("the error %q does not name the depth limit", err)
	}
}

// TestActivityOfNamesTheTarget checks the one line that reports what a
// subagent is doing.
//
// The path and the command are what the user would judge, so they come
// first.
func TestActivityOfNamesTheTarget(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args map[string]any
		want string
	}{
		{
			name: "the path of a file",
			tool: "read_file",
			args: map[string]any{"path": "internal/app/app.go"},
			want: "read_file internal/app/app.go",
		},
		{
			name: "the command of a shell call",
			tool: "shell",
			args: map[string]any{"command": "go test ./..."},
			want: "shell go test ./...",
		},
		{
			name: "a tool without a target",
			tool: "todo",
			args: map[string]any{"todos": []any{}},
			want: "todo",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := activityOf(tc.tool, tc.args); got != tc.want {
				t.Errorf("the line is %q, want %q", got, tc.want)
			}
		})
	}
}

// TestTheSubagentThatFailsIsReported checks that a subagent that fails is
// reported to the session.
//
// The parent gets the name of the agent and the reason, so the user knows
// which part of the work did not happen.
func TestTheSubagentThatFailsIsReported(t *testing.T) {
	sink := &behaviorSubagentSink{}

	prov := &failingProvider{failAt: 0}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
		Sink:       sink,
		Subagents: behaviorAgentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n"),
	})

	_, err := loop.Spawn(context.Background(), "reviewer", "review the code")
	if err == nil {
		t.Fatal("Spawn returned no error although the subagent failed")
	}
	if !strings.Contains(err.Error(), "reviewer") {
		t.Errorf("the error %q does not name the agent", err)
	}
	if len(sink.failed) != 1 || sink.failed[0] != "reviewer" {
		t.Errorf("the session was told about %v, want the failure of the reviewer", sink.failed)
	}
}

// behaviorAgentRegistry writes a subagent into a throwaway directory and
// returns the registry that holds it.
func behaviorAgentRegistry(t *testing.T, name, content string) *subagent.Registry {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, name+".md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	reg, err := subagent.Load(dir, filepath.Join(dir, "no-user-agents"), nil)
	if err != nil {
		t.Fatalf("subagent.Load: %v", err)
	}
	return reg
}
