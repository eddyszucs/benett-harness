package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// sideErrorProvider fails every call with the error it holds.
type sideErrorProvider struct {
	err   error
	calls int
}

var _ provider.Provider = (*sideErrorProvider)(nil)

// Name implements provider.Provider.
func (p *sideErrorProvider) Name() string { return "side-error" }

// Complete implements provider.Provider.
func (p *sideErrorProvider) Complete(context.Context, provider.Request) (*provider.Response, error) {
	p.calls++
	return nil, p.err
}

// ContextWindow implements provider.Provider.
func (p *sideErrorProvider) ContextWindow(string) int { return 1000 }

// sideStreamProvider can stream, and records whether the streaming path was
// used for a side question.
type sideStreamProvider struct {
	response      *provider.Response
	completeCalls int
	streamCalls   int
}

var _ provider.Streamer = (*sideStreamProvider)(nil)

// Name implements provider.Provider.
func (p *sideStreamProvider) Name() string { return "side-stream" }

// Complete implements provider.Provider.
func (p *sideStreamProvider) Complete(context.Context, provider.Request) (*provider.Response, error) {
	p.completeCalls++
	return p.response, nil
}

// Stream implements provider.Streamer.
func (p *sideStreamProvider) Stream(context.Context, provider.Request, provider.EventSink) (*provider.Response, error) {
	p.streamCalls++
	return nil, errors.New("a side question must not stream")
}

// ContextWindow implements provider.Provider.
func (p *sideStreamProvider) ContextWindow(string) int { return 1000 }

// The side question reads the conversation and the measurement of the
// context, answers from them, and changes neither: the messages and the
// transcript are untouched while the spend of the session grows.
func TestASideQuestionReadsTheContextWithoutChangingIt(t *testing.T) {
	asideResp := withUsage(textResponse("the config is in config.json"), 100, 20)
	asideResp.Usage.CacheReadTokens = 10
	asideResp.Usage.CacheCreationTokens = 5
	prov := &fakeProvider{responses: []*provider.Response{asideResp}}
	sink := &behaviorEventSink{}
	recorder := &recordingRecorder{}

	loop := New(Options{
		Provider:     prov,
		SystemPrompt: "system rules",
		SystemBlocks: []provider.SystemBlock{{Text: "static rules"}},
		Model:        "session-model",
		Sink:         sink,
		Recorder:     recorder,
	})

	history := []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "fix the config loader"}}},
		{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockText, Text: "looking at it"}}},
	}
	loop.Restore(History{
		Messages:      history,
		Usage:         provider.Usage{InputTokens: 11, OutputTokens: 7},
		ContextTokens: 900,
	})

	answer, err := loop.SideQuestion(context.Background(), "  which file was that?  ")
	if err != nil {
		t.Fatalf("SideQuestion: %v", err)
	}
	if answer != "the config is in config.json" {
		t.Errorf("answer = %q, want the text of the response", answer)
	}

	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want once", len(prov.requests))
	}
	req := prov.requests[0]
	if req.Model != "session-model" {
		t.Errorf("model = %q, want the model of the session", req.Model)
	}
	if len(req.Tools) != 0 {
		t.Errorf("the request offers %d tools, want none on an aside", len(req.Tools))
	}
	if len(req.Messages) != len(history)+1 {
		t.Fatalf("the request carries %d messages, want the history plus the question", len(req.Messages))
	}
	for i := range history {
		if got := req.Messages[i].Text(); got != history[i].Text() {
			t.Errorf("message %d = %q, want %q", i, got, history[i].Text())
		}
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != provider.RoleUser {
		t.Errorf("the last message role = %q, want user", last.Role)
	}
	if got := last.Text(); got != "which file was that?" {
		t.Errorf("the last message = %q, want the trimmed question", got)
	}
	if len(req.SystemBlocks) != 2 {
		t.Fatalf("the request carries %d system blocks, want the static blocks and the aside", len(req.SystemBlocks))
	}
	if req.SystemBlocks[0].Text != "static rules" {
		t.Errorf("the first system block = %q, want the static rules", req.SystemBlocks[0].Text)
	}
	aside := req.SystemBlocks[1].Text
	if !strings.Contains(strings.ToLower(aside), "side question") {
		t.Errorf("the aside block = %q, want it to say this is a side question", aside)
	}
	if !strings.Contains(aside, "No tools are available") {
		t.Errorf("the aside block = %q, want it to say no tools are available", aside)
	}

	got := loop.Messages()
	if len(got) != len(history) {
		t.Fatalf("the conversation holds %d messages, want %d", len(got), len(history))
	}
	for i := range history {
		if got[i].Text() != history[i].Text() {
			t.Errorf("message %d = %q, want it unchanged as %q", i, got[i].Text(), history[i].Text())
		}
	}
	if len(recorder.events) != 0 {
		t.Errorf("the side question recorded %d events, want none", len(recorder.events))
	}
	if len(sink.text) != 0 || len(sink.usage) != 0 {
		t.Errorf("the side question reached the sink %d times with text and %d with usage, want none", len(sink.text), len(sink.usage))
	}

	if u := loop.Usage(); u.InputTokens != 111 || u.OutputTokens != 27 ||
		u.CacheReadTokens != 10 || u.CacheCreationTokens != 5 || u.TotalInputTokens() != 126 {
		t.Errorf("usage = %+v (total input %d), want input 111 cache read 10 creation 5 output 27", u, u.TotalInputTokens())
	}
	if ct := loop.ContextTokens(); ct != 900 {
		t.Errorf("context tokens = %d, want the measurement unchanged at 900", ct)
	}
}

// The aside is one direct call, never the streaming path.
func TestASideQuestionUsesADirectCallNotStreaming(t *testing.T) {
	prov := &sideStreamProvider{response: textResponse("short answer")}
	loop := New(Options{Provider: prov, Sink: &behaviorEventSink{}})

	answer, err := loop.SideQuestion(context.Background(), "quick?")
	if err != nil {
		t.Fatalf("SideQuestion: %v", err)
	}
	if answer != "short answer" {
		t.Errorf("answer = %q, want %q", answer, "short answer")
	}
	if prov.completeCalls != 1 {
		t.Errorf("Complete was called %d times, want once", prov.completeCalls)
	}
	if prov.streamCalls != 0 {
		t.Errorf("Stream was called %d times, want none for a side question", prov.streamCalls)
	}
}

// A provider failure reaches the caller and mutates nothing.
func TestASideQuestionPropagatesTheProviderError(t *testing.T) {
	wantErr := errors.New("the provider is down")
	prov := &sideErrorProvider{err: wantErr}
	recorder := &recordingRecorder{}

	loop := New(Options{Provider: prov, Recorder: recorder})
	loop.Restore(History{
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "the task"}}},
		},
		Usage:         provider.Usage{InputTokens: 5, OutputTokens: 3},
		ContextTokens: 400,
	})

	answer, err := loop.SideQuestion(context.Background(), "what about this?")
	if err == nil {
		t.Fatal("SideQuestion returned no error from a failing provider")
	}
	if !errors.Is(err, wantErr) {
		t.Errorf("error = %v, want it to carry %v", err, wantErr)
	}
	if answer != "" {
		t.Errorf("answer = %q, want none on a failure", answer)
	}
	if prov.calls != 1 {
		t.Errorf("Complete was called %d times, want once", prov.calls)
	}
	if len(loop.Messages()) != 1 {
		t.Errorf("the conversation holds %d messages, want 1", len(loop.Messages()))
	}
	if len(recorder.events) != 0 {
		t.Errorf("the failed side question recorded %d events, want none", len(recorder.events))
	}
	if u := loop.Usage(); u.InputTokens != 5 || u.OutputTokens != 3 {
		t.Errorf("usage = %+v, want it unchanged", u)
	}
	if ct := loop.ContextTokens(); ct != 400 {
		t.Errorf("context tokens = %d, want it unchanged at 400", ct)
	}
}

// An empty question is a usage error and never reaches the provider.
func TestASideQuestionRejectsAnEmptyQuestion(t *testing.T) {
	cases := []struct {
		name     string
		question string
	}{
		{name: "empty", question: ""},
		{name: "spaces", question: "   "},
		{name: "whitespace", question: "\n\t "},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prov := &fakeProvider{}
			recorder := &recordingRecorder{}
			loop := New(Options{Provider: prov, Recorder: recorder})

			answer, err := loop.SideQuestion(context.Background(), tc.question)
			if err == nil {
				t.Fatal("an empty side question returned no error")
			}
			if !strings.Contains(err.Error(), "/btw <question>") {
				t.Errorf("error = %q, want it to mention the usage", err)
			}
			if answer != "" {
				t.Errorf("answer = %q, want none", answer)
			}
			if len(prov.requests) != 0 {
				t.Errorf("the provider was called %d times, want none", len(prov.requests))
			}
			if len(loop.Messages()) != 0 {
				t.Errorf("the conversation holds %d messages, want none", len(loop.Messages()))
			}
			if len(recorder.events) != 0 {
				t.Errorf("the empty question recorded %d events, want none", len(recorder.events))
			}
		})
	}
}

// A side question copies the conversation, so it is refused while a turn is
// running on the loop.
func TestSideQuestionRefusesWhileTheLoopIsBusy(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("answer")}}
	loop := New(Options{Provider: prov})

	loop.running.Store(true)
	defer loop.running.Store(false)

	answer, err := loop.SideQuestion(context.Background(), "what changed?")
	if !errors.Is(err, errLoopBusy) {
		t.Fatalf("SideQuestion error = %v, want errLoopBusy", err)
	}
	if answer != "" {
		t.Errorf("answer = %q, want none while busy", answer)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the provider was called %d times, want none while busy", len(prov.requests))
	}
}

// A response with no text is an error: the aside never invents an answer.
func TestASideQuestionWithoutTextIsAnError(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "shell"),
	}}
	recorder := &recordingRecorder{}
	loop := New(Options{Provider: prov, Recorder: recorder})

	answer, err := loop.SideQuestion(context.Background(), "what is the file?")
	if err == nil {
		t.Fatal("a response without text returned no error")
	}
	if answer != "" {
		t.Errorf("answer = %q, want none without text", answer)
	}
	if len(loop.Messages()) != 0 {
		t.Errorf("the conversation holds %d messages, want none", len(loop.Messages()))
	}
	if len(recorder.events) != 0 {
		t.Errorf("the side question recorded %d events, want none", len(recorder.events))
	}
}

// Run answers a /btw prompt from the context without turning it into a turn
// of the conversation.
func TestRunAnswersABtwQuestionWithoutATurn(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("yes, it is deprecated"),
	}}
	recorder := &recordingRecorder{}
	loop := New(Options{Provider: prov, Recorder: recorder, Model: "session-model"})

	resp, err := loop.Run(context.Background(), "/btw is that endpoint deprecated?")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "yes, it is deprecated" {
		t.Errorf("answer = %q, want the side answer", resp.Text())
	}
	if len(loop.Messages()) != 0 {
		t.Errorf("the conversation holds %d messages, want none", len(loop.Messages()))
	}
	if len(recorder.events) != 0 {
		t.Errorf("the /btw run recorded %d events, want none", len(recorder.events))
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want once", len(prov.requests))
	}
	req := prov.requests[0]
	if len(req.Tools) != 0 {
		t.Errorf("the request offers %d tools, want none on an aside", len(req.Tools))
	}
	if got := req.Messages[len(req.Messages)-1].Text(); got != "is that endpoint deprecated?" {
		t.Errorf("the question = %q, want the words after /btw", got)
	}

	// An empty /btw is a usage error and makes no model call.
	if _, err := loop.Run(context.Background(), "/btw"); err == nil {
		t.Fatal("an empty /btw returned no error")
	} else if !strings.Contains(err.Error(), "/btw <question>") {
		t.Errorf("error = %q, want it to mention the usage", err)
	}
	if len(prov.requests) != 1 {
		t.Errorf("the provider was called %d times after an empty /btw, want no call", len(prov.requests))
	}
	if len(loop.Messages()) != 0 {
		t.Errorf("the conversation holds %d messages after an empty /btw, want none", len(loop.Messages()))
	}
}

// A side question on a loop configured with the SystemPrompt string alone
// still carries that prompt as the first block, because the aside adds its
// own block and SystemText reads the blocks instead of the string.
func TestASideQuestionKeepsTheBaseSystemPrompt(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("because the loader reads it"),
	}}
	loop := New(Options{
		Provider:     prov,
		SystemPrompt: "base system rules",
		Model:        "session-model",
	})

	answer, err := loop.SideQuestion(context.Background(), "why?")
	if err != nil {
		t.Fatalf("SideQuestion: %v", err)
	}
	if answer != "because the loader reads it" {
		t.Errorf("answer = %q, want the side answer", answer)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want once", len(prov.requests))
	}
	req := prov.requests[0]
	if len(req.SystemBlocks) == 0 {
		t.Fatal("the aside request carries no system blocks")
	}
	if req.SystemBlocks[0].Text != "base system rules" {
		t.Errorf("the first block = %q, want the base system prompt", req.SystemBlocks[0].Text)
	}
	text := req.SystemText()
	if !strings.Contains(text, "base system rules") || !strings.Contains(strings.ToLower(text), "side question") {
		t.Errorf("the aside system text does not carry the base prompt and the aside block:\n%s", text)
	}
}

// A user skill named btw is shadowed by the builtin command.
func TestTheBuiltinBtwShadowsASkillNamedBtw(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("from the side"),
	}}
	recorder := &recordingRecorder{}
	loop := New(Options{
		Provider: prov,
		Recorder: recorder,
		Skills: skillRegistry(t, "btw",
			"---\nname: btw\ndescription: A skill that happens to be called btw\n---\n\nThis body must not be injected.\n"),
	})

	resp, err := loop.Run(context.Background(), "/btw what now?")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "from the side" {
		t.Errorf("answer = %q, want the side answer", resp.Text())
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want once", len(prov.requests))
	}
	if strings.Contains(prov.requests[0].SystemText(), "This body must not be injected.") {
		t.Error("the body of the shadowed skill reached the request")
	}
	if len(recorder.events) != 0 {
		t.Errorf("the side question recorded %d events, want none", len(recorder.events))
	}
}
