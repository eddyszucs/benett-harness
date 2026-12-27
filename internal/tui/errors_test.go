package tui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// drainEvents runs the events of a run through the model until the
// wanted one arrives.
//
// The run happens on its own goroutine, so a test that checks what a
// failed run reports has to wait for the event.
func drainEvents(t *testing.T, m *model, wanted func(tea.Msg) bool) tea.Msg {
	t.Helper()

	deadline := time.After(5 * time.Second)
	for {
		select {
		case msg := <-m.sink.ch:
			m.Update(msg)
			if wanted(msg) {
				return msg
			}
		case <-deadline:
			t.Fatal("the run did not report the expected event")
			return nil
		}
	}
}

// Every event of the run reaches the program as a message: the sink is
// the only way the loop talks to the interface.
func TestTheSinkPushesTheEventsOfTheSession(t *testing.T) {
	cases := []struct {
		name string
		push func(*eventSink)
		want tea.Msg
	}{
		{
			name: "a remark of the session",
			push: func(s *eventSink) { s.Notice("the hook ran") },
			want: noticeMsg{text: "the hook ran"},
		},
		{
			name: "a compaction",
			push: func(s *eventSink) { s.Compacted(14, 6) },
			want: compactedMsg{replaced: 14, kept: 6},
		},
		{
			name: "a subagent that starts",
			push: func(s *eventSink) { s.SubagentStarted("reviewer") },
			want: subagentStartedMsg{name: "reviewer"},
		},
		{
			name: "a subagent at work",
			push: func(s *eventSink) { s.SubagentActivity("reviewer", "read_file app.go") },
			want: subagentActivityMsg{name: "reviewer", activity: "read_file app.go"},
		},
		{
			name: "a subagent that finished",
			push: func(s *eventSink) { s.SubagentFinished("reviewer", provider.Usage{InputTokens: 10}) },
			want: subagentFinishedMsg{name: "reviewer", usage: provider.Usage{InputTokens: 10}},
		},
		{
			name: "a subagent that failed",
			push: func(s *eventSink) { s.SubagentFailed("reviewer", errors.New("it crashed")) },
			want: subagentFailedMsg{name: "reviewer", err: errors.New("it crashed")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sink := newEventSink()

			tc.push(sink)

			select {
			case got := <-sink.ch:
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("the event is %#v, want %#v", got, tc.want)
				}
			default:
				t.Fatal("the event never arrived")
			}
		})
	}
}

// The session needs a loop: without one there is nothing to drive.
func TestRunWithoutALoopFails(t *testing.T) {
	err := Run(context.Background(), Options{})
	if err == nil {
		t.Fatal("the session started without a loop")
	}
	if !strings.Contains(err.Error(), "no agent loop") {
		t.Fatalf("the failure is %v, want the missing loop", err)
	}
}

// failingProvider is a model that cannot be reached.
type failingProvider struct {
	err error
}

// Name implements provider.Provider.
func (p *failingProvider) Name() string { return "stub" }

// Complete implements provider.Provider.
func (p *failingProvider) Complete(context.Context, provider.Request) (*provider.Response, error) {
	return nil, p.err
}

// ContextWindow implements provider.Provider.
func (p *failingProvider) ContextWindow(string) int { return 1000 }

// A run that fails is reported in the conversation, and the session
// stops: a failure is a fact, not a state the session stays in.
func TestAFailedRunIsReported(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "the provider fails",
			err:  errors.New("the provider is unreachable"),
			want: "the provider is unreachable",
		},
		{
			name: "the message is too long",
			err:  errors.New("the message is too long for the context window"),
			want: "the message is too long",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newModel(context.Background(), Options{
				Loop:  agent.New(agent.Options{Provider: &failingProvider{err: tc.err}}),
				Model: "stub/model",
			})
			m.loop.SetSink(m.sink)

			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("do something")})
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})

			msg := drainEvents(t, m, func(msg tea.Msg) bool {
				_, ok := msg.(errorMsg)
				return ok
			})

			failure := msg.(errorMsg)
			if !errors.Is(failure.err, tc.err) {
				t.Fatalf("the failure is %v, want %v", failure.err, tc.err)
			}

			if m.running {
				t.Error("the session still runs after the failure")
			}

			view := m.View()
			if !strings.Contains(view, tc.want) {
				t.Errorf("the view does not report the failure:\n%s", view)
			}
			if !strings.Contains(view, symFailure) {
				t.Errorf("the view does not mark the failure:\n%s", view)
			}
		})
	}
}

func TestACanceledRunDoesNotAddAnErrorEntry(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.conv.addNote("the request was canceled")

	m.Update(errorMsg{err: context.Canceled})

	if m.running {
		t.Error("the session still runs after the cancellation")
	}
	for _, entry := range m.conv.entries {
		if entry.kind == entryError {
			t.Errorf("a canceled run added an error entry: %q", entry.text)
		}
	}
	if view := m.View(); strings.Contains(view, "context canceled") {
		t.Errorf("the view shows the bare cancellation error:\n%s", view)
	}
}

// A run that fails closes the modal: the question is moot when the run
// is over.
func TestAFailedRunClosesTheApprovalModal(t *testing.T) {
	m := newTestModel(t)
	m.running = true

	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "shell"},
		respond: make(chan approvalResponse, 1),
	})
	if m.approval == nil {
		t.Fatal("the modal did not open")
	}

	m.Update(errorMsg{err: errors.New("the run failed")})

	if m.approval != nil {
		t.Fatal("the modal stayed open after the failure")
	}
}

// toolCallingProvider asks for a tool once and answers afterwards.
type toolCallingProvider struct {
	called bool
}

// Name implements provider.Provider.
func (p *toolCallingProvider) Name() string { return "stub" }

// Complete implements provider.Provider.
func (p *toolCallingProvider) Complete(context.Context, provider.Request) (*provider.Response, error) {
	if !p.called {
		p.called = true
		return &provider.Response{
			Model: "stub",
			Content: []provider.Content{{
				Type:  provider.BlockToolUse,
				ID:    "call-1",
				Name:  "broken",
				Input: map[string]any{"path": "a.go"},
			}},
		}, nil
	}

	return &provider.Response{
		Model:   "stub",
		Content: []provider.Content{{Type: provider.BlockText, Text: "the tool failed"}},
	}, nil
}

// ContextWindow implements provider.Provider.
func (p *toolCallingProvider) ContextWindow(string) int { return 1000 }

// brokenTool is a tool that always fails.
type brokenTool struct{}

// Name implements tools.Tool.
func (brokenTool) Name() string { return "broken" }

// Description implements tools.Tool.
func (brokenTool) Description() string { return "a tool that always fails" }

// Schema implements tools.Tool.
func (brokenTool) Schema() map[string]any {
	return map[string]any{"type": "object"}
}

// Run implements tools.Tool.
func (brokenTool) Run(context.Context, map[string]any) (string, error) {
	return "", errors.New("the tool crashed")
}

// A tool that fails is reported in the conversation: the model is told
// what happened, and the user sees it too.
func TestAFailingToolIsReported(t *testing.T) {
	m := newModel(context.Background(), Options{
		Loop: agent.New(agent.Options{
			Provider: &toolCallingProvider{},
			Tools:    tools.NewRegistry(brokenTool{}),
		}),
		Model: "stub/model",
	})
	m.loop.SetSink(m.sink)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("use the tool")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	msg := drainEvents(t, m, func(msg tea.Msg) bool {
		_, ok := msg.(toolResultMsg)
		return ok
	})

	if !msg.(toolResultMsg).isError {
		t.Fatal("the failure of the tool is not marked as an error")
	}

	view := m.View()
	if !strings.Contains(view, "broken") {
		t.Errorf("the view does not show the tool:\n%s", view)
	}
	if !strings.Contains(view, "failed:") {
		t.Errorf("the view does not report the failure of the tool:\n%s", view)
	}
	if !strings.Contains(view, "the tool crashed") {
		t.Errorf("the view does not report why the tool failed:\n%s", view)
	}
}

// A message that does not fit on the screen is wrapped, and the view
// stays inside the terminal: a long answer must not push the prompt off
// the screen.
func TestAVeryLongMessageStillFitsTheTerminal(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	long := strings.Repeat("the answer is long ", 400)
	m.Update(textDeltaMsg{text: long})

	if !strings.Contains(conversationLines(m), "the answer is long") {
		t.Error("the conversation does not hold the long message")
	}

	lines := strings.Split(m.View(), "\n")
	if len(lines) != 24 {
		t.Errorf("the view is %d lines tall, the terminal is 24", len(lines))
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w > 80 {
			t.Errorf("line %d is %d columns wide, the terminal is 80", i+1, w)
		}
	}
}
