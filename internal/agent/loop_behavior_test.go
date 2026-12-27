package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// cancelProvider answers with the error of the context.
//
// A provider that is asked after the session was canceled fails that way,
// and the loop has to let the failure through instead of carrying on.
type cancelProvider struct{}

var _ provider.Provider = (*cancelProvider)(nil)

// Name implements provider.Provider.
func (p *cancelProvider) Name() string { return "cancel" }

// Complete implements provider.Provider.
func (p *cancelProvider) Complete(ctx context.Context, _ provider.Request) (*provider.Response, error) {
	return nil, ctx.Err()
}

// ContextWindow implements provider.Provider.
func (p *cancelProvider) ContextWindow(string) int { return 1000 }

// behaviorTool is a tool that records that it ran.
type behaviorTool struct {
	name string
	ran  bool
	fail bool
}

var _ tools.Tool = (*behaviorTool)(nil)

// Name implements tools.Tool.
func (t *behaviorTool) Name() string { return t.name }

// Description implements tools.Tool.
func (t *behaviorTool) Description() string { return "a tool of a test" }

// Schema implements tools.Tool.
func (t *behaviorTool) Schema() map[string]any { return map[string]any{"type": "object"} }

// Run implements tools.Tool.
func (t *behaviorTool) Run(context.Context, map[string]any) (string, error) {
	t.ran = true
	if t.fail {
		return "", errors.New("the tool failed")
	}
	return "tool output", nil
}

// behaviorManager is a permission manager with a fixed decision and a
// failure the test can ask for.
type behaviorManager struct {
	decision    permission.Decision
	decideErr   error
	rememberErr error
}

var _ permission.Manager = behaviorManager{}

// Decide implements permission.Manager.
func (m behaviorManager) Decide(context.Context, permission.ToolCall) (permission.Decision, error) {
	return m.decision, m.decideErr
}

// Remember implements permission.Manager.
func (m behaviorManager) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return m.rememberErr
}

// behaviorApprover asks the user through a function.
type behaviorApprover func(permission.ToolCall) (bool, permission.Scope, error)

var _ permission.Approver = behaviorApprover(nil)

// Approve implements permission.Approver.
func (a behaviorApprover) Approve(_ context.Context, call permission.ToolCall) (bool, permission.Scope, error) {
	return a(call)
}

// failingRecorder refuses every event of a session.
type failingRecorder struct{}

var _ Recorder = (*failingRecorder)(nil)

// Record implements Recorder.
func (r *failingRecorder) Record(session.Event) error {
	return errors.New("the disk is full")
}

// failingSpawner fails every subagent.
type failingSpawner struct{}

var _ tools.Spawner = (*failingSpawner)(nil)

// Spawn implements tools.Spawner.
func (s *failingSpawner) Spawn(context.Context, string, string) (string, error) {
	return "", errors.New("the agent \"reviewer\" failed")
}

// streamingProvider streams its answer to the sink.
type streamingProvider struct {
	responses []*provider.Response
	index     int
}

var _ provider.Streamer = (*streamingProvider)(nil)

// Name implements provider.Provider.
func (p *streamingProvider) Name() string { return "streaming" }

// Complete implements provider.Provider. A provider that streams is never
// asked for the whole answer.
func (p *streamingProvider) Complete(context.Context, provider.Request) (*provider.Response, error) {
	return nil, errors.New("the streaming provider must be streamed")
}

// Stream implements provider.Streamer.
func (p *streamingProvider) Stream(_ context.Context, _ provider.Request, sink provider.EventSink) (*provider.Response, error) {
	if p.index >= len(p.responses) {
		return nil, errors.New("streaming provider: no scripted response left")
	}
	resp := p.responses[p.index]
	p.index++

	if text := resp.Text(); text != "" {
		sink.TextDelta(text)
	}
	sink.TokenUsage(resp.Usage)
	return resp, nil
}

// ContextWindow implements provider.Provider.
func (p *streamingProvider) ContextWindow(string) int { return 1000 }

// behaviorEventSink records what a session tells its sink.
type behaviorEventSink struct {
	text  []string
	usage []provider.Usage
}

var _ provider.EventSink = (*behaviorEventSink)(nil)

// TextDelta implements provider.EventSink.
func (s *behaviorEventSink) TextDelta(text string) { s.text = append(s.text, text) }

// ToolCallStarted implements provider.EventSink.
func (s *behaviorEventSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *behaviorEventSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *behaviorEventSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *behaviorEventSink) ToolResult(string, string, string, bool) {}

// TokenUsage implements provider.EventSink.
func (s *behaviorEventSink) TokenUsage(usage provider.Usage) {
	s.usage = append(s.usage, usage)
}

// TestARunThatIsCanceledStops checks that a canceled session ends.
//
// The cancellation travels through the context, and the run has to end with
// it instead of going on with a model that is not there anymore.
func TestARunThatIsCanceledStops(t *testing.T) {
	loop := New(Options{
		Provider:   &cancelProvider{},
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := loop.Run(ctx, "the task")
	if err == nil {
		t.Fatal("the canceled run returned no error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the error %q does not carry the cancellation", err)
	}
}

// TestTheMaxTurnsLimitIsReported checks what the model is told when the run
// runs out of turns and has no final report.
//
// The limit is a fact of the session, and the error names it, so the user
// can raise it. The last turn carries the wrap-up block with the tools
// disabled; a tool call the model emits anyway is dropped and the run gives
// up because no text was produced.
func TestTheMaxTurnsLimitIsReported(t *testing.T) {
	responses := make([]*provider.Response, 5)
	for i := range responses {
		responses[i] = toolUseResponse("call-"+string(rune('a'+i)), "behavior_tool", nil)
	}
	prov := &scriptedProvider{responses: responses}
	tool := &behaviorTool{name: "behavior_tool"}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: allowAll{},
		MaxTurns:   3,
	})

	_, err := loop.Run(context.Background(), "loop forever")
	if err == nil {
		t.Fatal("the run returned no error although the turn cap was reached")
	}
	if !strings.Contains(err.Error(), "gave up after 3 turns") {
		t.Fatalf("the error %q does not name the limit", err)
	}
	if len(prov.requests) != 3 {
		t.Fatalf("the provider was called %d times, want 3", len(prov.requests))
	}
	if len(prov.requests[2].Tools) != 0 {
		t.Errorf("the final turn offers %d tools, want none", len(prov.requests[2].Tools))
	}
	if !tool.ran {
		t.Error("the tool did not run on the turns before the cap")
	}
}

// TestAFailingToolIsReportedToTheModel checks that a tool that fails does
// not end the run.
//
// The model has to read the failure and to decide what to do about it, so
// the error is a tool result and not the end of the request.
func TestAFailingToolIsReportedToTheModel(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "behavior_tool", map[string]any{}),
		finalResponse("the tool did not work"),
	}}
	tool := &behaviorTool{name: "behavior_tool", fail: true}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: allowAll{},
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	result := lastToolResult(t, prov.requests[1])
	if !result.IsError {
		t.Error("the failed tool was not reported as an error to the model")
	}
	if !strings.Contains(result.Text, "behavior_tool") {
		t.Errorf("the tool result = %q, want it to name the tool", result.Text)
	}
	if !strings.Contains(result.Text, "the tool failed") {
		t.Errorf("the tool result = %q, want it to carry the failure", result.Text)
	}
}

// TestThePermissionErrorsStopTheRun checks the failures of the permission
// layer.
//
// A decision that could not be taken is not a permission: the run fails
// instead of running a call nobody allowed.
func TestThePermissionErrorsStopTheRun(t *testing.T) {
	cases := []struct {
		name    string
		manager permission.Manager
		approve permission.Approver
		want    string
	}{
		{
			name:    "the decision fails",
			manager: behaviorManager{decision: permission.Allow, decideErr: errors.New("the policy cannot be read")},
			want:    "permission check for behavior_tool",
		},
		{
			name:    "the approval fails",
			manager: behaviorManager{decision: permission.Prompt},
			approve: behaviorApprover(func(permission.ToolCall) (bool, permission.Scope, error) {
				return false, permission.ScopeOnce, errors.New("the modal was closed")
			}),
			want: "approval for behavior_tool",
		},
		{
			name: "the decision cannot be remembered",
			manager: behaviorManager{
				decision:    permission.Prompt,
				rememberErr: errors.New("the allowlist cannot be written"),
			},
			approve: behaviorApprover(func(permission.ToolCall) (bool, permission.Scope, error) {
				return true, permission.ScopeOnce, nil
			}),
			want: "record approval for behavior_tool",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prov := &scriptedProvider{responses: []*provider.Response{
				toolUseResponse("call-1", "behavior_tool", map[string]any{}),
				finalResponse("done"),
			}}
			tool := &behaviorTool{name: "behavior_tool"}

			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(tool),
				Permission: tc.manager,
				Approver:   tc.approve,
			})

			_, err := loop.Run(context.Background(), "do it")
			if err == nil {
				t.Fatal("the run returned no error although the permission layer failed")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error %q does not contain %q", err, tc.want)
			}
			if tool.ran {
				t.Error("the tool ran although the permission layer failed")
			}
		})
	}
}

// TestTheUnknownToolSuggestsTheNameOfTheServerTool checks the hint of an
// unknown tool.
//
// The tools of an MCP server are called "server/tool", and a model that
// knows the tool and forgets the server calls it by its bare name. The error
// says what the name is, so the model calls it again.
func TestTheUnknownToolSuggestsTheNameOfTheServerTool(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "read_file", map[string]any{}),
		finalResponse("ok"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&behaviorTool{name: "fs/read_file"}),
		Permission: allowAll{},
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	result := lastToolResult(t, prov.requests[1])
	if !result.IsError {
		t.Fatal("the unknown tool was not reported as an error")
	}
	if !strings.Contains(result.Text, `the tool is called "fs/read_file"`) {
		t.Errorf("the tool result = %q, want it to name the tool of the server", result.Text)
	}
}

// TestResetClearsTheConversation checks that a reset leaves nothing of the
// previous request behind.
func TestResetClearsTheConversation(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{finalResponse("the answer")}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
	})

	if _, err := loop.Run(context.Background(), "the task"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(loop.Messages()) == 0 {
		t.Fatal("the conversation is empty after the run")
	}

	loop.Reset()
	if got := len(loop.Messages()); got != 0 {
		t.Errorf("the conversation holds %d messages after the reset, want none", got)
	}
}

// TestSetApproverInstallsTheApprover checks that the approver of the
// interactive session is used.
//
// The loop is built before the interface exists, so the approver is
// installed afterwards and the calls that wait for it have to find it.
func TestSetApproverInstallsTheApprover(t *testing.T) {
	newLoop := func(tool *behaviorTool) *Loop {
		prov := &scriptedProvider{responses: []*provider.Response{
			toolUseResponse("call-1", "behavior_tool", map[string]any{}),
			finalResponse("done"),
		}}
		return New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: behaviorManager{decision: permission.Prompt},
		})
	}

	refused := &behaviorTool{name: "behavior_tool"}
	loop := newLoop(refused)
	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if refused.ran {
		t.Fatal("the tool ran although nobody could approve it")
	}

	approved := &behaviorTool{name: "behavior_tool"}
	loop = newLoop(approved)
	loop.SetApprover(behaviorApprover(func(permission.ToolCall) (bool, permission.Scope, error) {
		return true, permission.ScopeOnce, nil
	}))
	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !approved.ran {
		t.Error("the tool did not run although the user approved it")
	}
}

// TestTheRecorderFailureStopsTheRun checks that a session that cannot be
// written fails loudly.
//
// A session that cannot be written is a session that is not remembered, and
// a run that pretends otherwise loses the work of the user.
func TestTheRecorderFailureStopsTheRun(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{finalResponse("the answer")}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
		Recorder:   &failingRecorder{},
	})

	_, err := loop.Run(context.Background(), "the task")
	if err == nil {
		t.Fatal("the run returned no error although the transcript could not be written")
	}
	if !strings.Contains(err.Error(), "the disk is full") {
		t.Fatalf("the error %q does not carry the failure of the recorder", err)
	}
}

// TestTheSessionWithoutAProviderFails checks the wiring of the session.
//
// A session without a provider has nothing to answer with, and the run has
// to say so instead of waiting for a model that is not there.
func TestTheSessionWithoutAProviderFails(t *testing.T) {
	loop := New(Options{
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
	})

	_, err := loop.Run(context.Background(), "the task")
	if err == nil {
		t.Fatal("the run returned no error although no provider is configured")
	}
	if !strings.Contains(err.Error(), "no provider configured") {
		t.Fatalf("the error %q does not report the missing provider", err)
	}
}

// TestTheSessionWithoutAPermissionManagerAllowsTheCall checks the session
// that has no permission layer.
//
// A session without a permission layer is a session that asks nobody, and
// nobody says no.
func TestTheSessionWithoutAPermissionManagerAllowsTheCall(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "behavior_tool", map[string]any{}),
		finalResponse("done"),
	}}
	tool := &behaviorTool{name: "behavior_tool"}

	loop := New(Options{
		Provider: prov,
		Tools:    tools.NewRegistry(tool),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !tool.ran {
		t.Error("the tool did not run although nobody could refuse it")
	}
}

// TestTheUserCanRefuseACall checks that a refusal of the user stops the
// call.
//
// The model has to read the refusal, so it knows that the work was not done
// and does not claim that it was.
func TestTheUserCanRefuseACall(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "behavior_tool", map[string]any{}),
		finalResponse("the tool was refused"),
	}}
	tool := &behaviorTool{name: "behavior_tool"}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: behaviorManager{decision: permission.Prompt},
		Approver: behaviorApprover(func(permission.ToolCall) (bool, permission.Scope, error) {
			return false, permission.ScopeOnce, nil
		}),
	})

	if _, err := loop.Run(context.Background(), "do it"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if tool.ran {
		t.Fatal("the tool ran although the user refused it")
	}

	result := lastToolResult(t, prov.requests[1])
	if !result.IsError {
		t.Fatal("the refusal was not reported as an error to the model")
	}
	if !strings.Contains(result.Text, "permission denied") {
		t.Errorf("the tool result = %q, want it to carry the refusal", result.Text)
	}
}

// TestTheStreamingProviderReachesTheSink checks the path of a provider that
// can stream.
//
// The interface of the session is the same whether the answer arrives in one
// piece or in fragments, so the sink has to see the text either way.
func TestTheStreamingProviderReachesTheSink(t *testing.T) {
	cases := []struct {
		name     string
		provider provider.Provider
	}{
		{
			name: "a provider that streams",
			provider: &streamingProvider{responses: []*provider.Response{
				finalResponse("the streamed answer"),
			}},
		},
		{
			name: "a provider that cannot stream",
			provider: &scriptedProvider{responses: []*provider.Response{
				finalResponse("the whole answer"),
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sink := &behaviorEventSink{}

			loop := New(Options{
				Provider:   tc.provider,
				Tools:      tools.NewRegistry(),
				Permission: allowAll{},
				Sink:       sink,
			})

			if _, err := loop.Run(context.Background(), "the task"); err != nil {
				t.Fatalf("Run: %v", err)
			}

			if len(sink.text) != 1 {
				t.Fatalf("the sink received %d fragments of text, want 1", len(sink.text))
			}
			if !strings.Contains(sink.text[0], "answer") {
				t.Errorf("the sink received %q, want the answer", sink.text[0])
			}
			if len(sink.usage) != 1 {
				t.Errorf("the sink received %d reports of the usage, want 1", len(sink.usage))
			}
		})
	}
}

// TestTheSubagentThatFailsIsReportedToTheModel checks that a subagent that
// fails is an error the model can read.
//
// The tool never returns a fabricated success: a result that pretends to be
// the answer of the subagent would be worse than a failure.
func TestTheSubagentThatFailsIsReportedToTheModel(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "task", map[string]any{
			"agent":  "reviewer",
			"prompt": "review the code",
		}),
		finalResponse("the subagent did not work"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewTask(&failingSpawner{})),
		Permission: allowAll{},
	})

	if _, err := loop.Run(context.Background(), "ask the reviewer"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	result := lastToolResult(t, prov.requests[1])
	if !result.IsError {
		t.Fatal("the failed subagent was not reported as an error to the model")
	}
	if !strings.Contains(result.Text, "reviewer") {
		t.Errorf("the tool result = %q, want it to name the agent", result.Text)
	}
}
