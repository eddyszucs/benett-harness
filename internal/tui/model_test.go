package tui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// stubProvider answers every request with the same reply.
type stubProvider struct {
	reply string
}

// Name implements provider.Provider.
func (p *stubProvider) Name() string { return "stub" }

// Complete implements provider.Provider.
func (p *stubProvider) Complete(context.Context, provider.Request) (*provider.Response, error) {
	return &provider.Response{
		Model:   "stub",
		Content: []provider.Content{{Type: provider.BlockText, Text: p.reply}},
	}, nil
}

// ContextWindow implements provider.Provider.
func (p *stubProvider) ContextWindow(string) int { return 1000 }

// newTestModel returns a model with a stubbed loop.
func newTestModel(t *testing.T) *model {
	t.Helper()

	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	return newModel(context.Background(), Options{
		Loop:    loop,
		Model:   "stub/model",
		WorkDir: "/tmp/project",
		Branch:  "feat/test",
	})
}

// isQuit reports whether a message asks the program to quit.
func isQuit(msg tea.Msg) bool {
	return msg != nil && reflect.TypeOf(msg).String() == "tea.QuitMsg"
}

func TestCtrlCQuits(t *testing.T) {
	m := newTestModel(t)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("ctrl+c produced no command")
	}
	if msg := cmd(); !isQuit(msg) {
		t.Fatalf("ctrl+c produced %T, want a quit message", msg)
	}
}

func TestEnterStartsRequest(t *testing.T) {
	m := newTestModel(t)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("list the files")})
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)

	if !m.running {
		t.Fatal("the request did not start")
	}
	if got := m.input.value(); got != "" {
		t.Fatalf("the prompt still holds %q after sending", got)
	}

	view := m.View()
	if !strings.Contains(view, "list the files") {
		t.Fatalf("the conversation does not show the user message:\n%s", view)
	}
}

func TestTextDeltaAppendsToTheAnswer(t *testing.T) {
	m := newTestModel(t)

	m.Update(textDeltaMsg{text: "Hello"})
	m.Update(textDeltaMsg{text: " world"})

	view := m.View()
	if !strings.Contains(view, "Hello world") {
		t.Fatalf("the conversation does not show the answer:\n%s", view)
	}
}

func TestToolCallRendersItsOutcome(t *testing.T) {
	m := newTestModel(t)

	m.Update(toolCallStartedMsg{id: "call-1", name: "read_file"})
	m.Update(toolCallCompletedMsg{
		id:   "call-1",
		name: "read_file",
		args: map[string]any{"path": "main.go"},
	})
	m.Update(toolResultMsg{id: "call-1", name: "read_file", output: "package main"})

	view := m.View()
	if !strings.Contains(view, "read_file") {
		t.Fatalf("the conversation does not show the tool:\n%s", view)
	}
	if !strings.Contains(view, "main.go") {
		t.Fatalf("the conversation does not show the argument:\n%s", view)
	}
	if !strings.Contains(view, "· benett read_file main.go") {
		t.Fatalf("the conversation does not render the clean tool line:\n%s", view)
	}
}

func TestToolFailureAndDenialAreDistinguished(t *testing.T) {
	cases := []struct {
		name    string
		output  string
		isError bool
		want    string
	}{
		{name: "failed", output: "exit status 1", isError: true, want: "failed"},
		{name: "denied", output: "permission denied: shell", isError: true, want: "denied"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)

			m.Update(toolCallStartedMsg{id: "call-1", name: "shell"})
			m.Update(toolResultMsg{id: "call-1", name: "shell", output: tc.output, isError: tc.isError})

			view := m.View()
			if !strings.Contains(view, tc.want) {
				t.Fatalf("the conversation does not show %q:\n%s", tc.want, view)
			}
		})
	}
}

func TestApprovalModalAnswersTheRun(t *testing.T) {
	cases := []struct {
		key   string
		allow bool
		scope permission.Scope
	}{
		{key: "y", allow: true, scope: permission.ScopeOnce},
		{key: "s", allow: true, scope: permission.ScopeSession},
		{key: "a", allow: true, scope: permission.ScopeAlways},
		{key: "n", allow: false, scope: permission.ScopeOnce},
		{key: "esc", allow: false, scope: permission.ScopeOnce},
	}

	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			m := newTestModel(t)
			m.running = true

			respond := make(chan approvalResponse, 1)
			m.Update(approvalRequestMsg{
				call: permission.ToolCall{
					Name: "shell",
					Args: map[string]any{"command": "git status"},
				},
				respond: respond,
			})

			if m.approval == nil {
				t.Fatal("the model did not open the modal")
			}
			view := m.View()
			if !strings.Contains(view, "shell") {
				t.Fatalf("the modal does not show the tool:\n%s", view)
			}
			if !strings.Contains(view, "git status") {
				t.Fatalf("the modal does not show the arguments:\n%s", view)
			}

			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tc.key)})

			if m.approval != nil {
				t.Fatal("the modal stayed open after the answer")
			}

			select {
			case resp := <-respond:
				if resp.allow != tc.allow {
					t.Fatalf("allow = %v, want %v", resp.allow, tc.allow)
				}
				if resp.scope != tc.scope {
					t.Fatalf("scope = %v, want %v", resp.scope, tc.scope)
				}
			default:
				t.Fatal("the run did not receive an answer")
			}
		})
	}
}

func TestViewFitsEightyColumns(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	view := m.View()
	if view == "" {
		t.Fatal("the view is empty")
	}
	if !strings.Contains(view, "stub/model") {
		t.Fatalf("the view does not show the status bar:\n%s", view)
	}

	for _, line := range strings.Split(view, "\n") {
		if width := len([]rune(line)); width > 80 {
			t.Fatalf("a line is %d columns wide:\n%s", width, line)
		}
	}
}

func TestSinkPushesTheEventsInOrder(t *testing.T) {
	sink := newEventSink()

	sink.TextDelta("hello")
	sink.ToolCallStarted("call-1", "read_file")
	sink.ToolCallDelta("call-1", "{\"path\"")
	sink.ToolCallCompleted("call-1", "read_file", map[string]any{"path": "main.go"})
	sink.ToolResult("call-1", "read_file", "package main", false)
	sink.TokenUsage(provider.Usage{InputTokens: 10, OutputTokens: 20})
	sink.Error(errors.New("the run failed"))

	want := []tea.Msg{
		textDeltaMsg{text: "hello"},
		toolCallStartedMsg{id: "call-1", name: "read_file"},
		toolCallDeltaMsg{id: "call-1", fragment: "{\"path\""},
		toolCallCompletedMsg{id: "call-1", name: "read_file", args: map[string]any{"path": "main.go"}},
		toolResultMsg{id: "call-1", name: "read_file", output: "package main"},
		tokenUsageMsg{usage: provider.Usage{InputTokens: 10, OutputTokens: 20}},
		errorMsg{err: errors.New("the run failed")},
	}

	for i, expected := range want {
		select {
		case got := <-sink.ch:
			if !reflect.DeepEqual(got, expected) {
				t.Fatalf("event %d is %#v, want %#v", i, got, expected)
			}
		default:
			t.Fatalf("event %d never arrived", i)
		}
	}
}

// The event reader hands the next event of the run to the program, so
// the program wakes up for it.
func TestTheEventReaderReturnsTheNextEvent(t *testing.T) {
	m := newTestModel(t)

	m.sink.TextDelta("hello")

	msg := m.waitForEvent(m.tab)()
	event, ok := msg.(tabEventMsg)
	if !ok {
		t.Fatalf("the reader returned %#v, want an event of the tab", msg)
	}
	delta, ok := event.msg.(textDeltaMsg)
	if !ok {
		t.Fatalf("the reader returned %#v, want the delta of the model", event.msg)
	}
	if delta.text != "hello" {
		t.Fatalf("the reader returned %q, want the delta of the model", delta.text)
	}
}

// The reader quits when the session ends, so the program stops even if
// the last event never arrives.
func TestTheEventReaderQuitsWhenTheSessionEnds(t *testing.T) {
	m := newTestModel(t)

	m.stop()

	if msg := m.waitForEvent(m.tab)(); msg == nil {
		t.Fatal("the reader returned nothing when the session ended")
	} else if _, ok := msg.(tabClosedMsg); !ok {
		t.Fatalf("the reader returned %#v, want a closed-tab message", msg)
	}
}

func TestWrapTextKeepsTheWidth(t *testing.T) {
	cases := []struct {
		name  string
		text  string
		width int
		want  []string
	}{
		{
			name:  "short text stays on one line",
			text:  "hello",
			width: 20,
			want:  []string{"hello"},
		},
		{
			name:  "long text is wrapped",
			text:  "one two three four five",
			width: 9,
			want:  []string{"one two", "three", "four five"},
		},
		{
			name:  "indentation is kept",
			text:  "    indented",
			width: 20,
			want:  []string{"    indented"},
		},
		{
			name:  "empty lines are kept",
			text:  "a\n\nb",
			width: 20,
			want:  []string{"a", "", "b"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := wrapText(tc.text, tc.width)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("wrapText(%q, %d) = %#v, want %#v", tc.text, tc.width, got, tc.want)
			}
		})
	}
}

func TestTruncateMiddleKeepsBothEnds(t *testing.T) {
	got := truncateMiddle("averyverylongfilename.go", 15)
	if len([]rune(got)) != 15 {
		t.Fatalf("truncateMiddle returned %d columns: %q", len([]rune(got)), got)
	}
	if !strings.HasPrefix(got, "a") || !strings.HasSuffix(got, ".go") {
		t.Fatalf("truncateMiddle cut the wrong parts: %q", got)
	}
}
