package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// compactConversation builds four short messages so that the tail is one
// message and the head is three.
func compactConversation() []provider.Message {
	return []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "first task"}}},
		{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockText, Text: "first answer"}}},
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "second task"}}},
		{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockText, Text: "second answer"}}},
	}
}

// TestCompactSummarizesTheHeadNow checks the manual compaction: the summary
// replaces the head, the tail is kept verbatim, the transcript records the
// event and the sink is told.
func TestCompactSummarizesTheHeadNow(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
	}}
	sink := &compactionSink{}
	recorder := &recordingRecorder{}
	loop := New(Options{
		Provider: prov,
		Sink:     sink,
		Recorder: recorder,
		Model:    "test-model",
		KeepTail: 1,
	})
	loop.messages = compactConversation()
	tail := loop.messages[3]

	replaced, kept, err := loop.Compact(context.Background())
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if replaced != 3 || kept != 1 {
		t.Fatalf("Compact = (%d, %d), want (3, 1)", replaced, kept)
	}

	messages := loop.Messages()
	if len(messages) != 2 {
		t.Fatalf("the conversation holds %d messages, want 2", len(messages))
	}
	if messages[0].Role != provider.RoleUser || !strings.Contains(messages[0].Text(), "THE SUMMARY") {
		t.Errorf("the head = %q, want the summary", messages[0].Text())
	}
	if messages[1].Role != tail.Role || messages[1].Text() != tail.Text() {
		t.Errorf("the tail = %q, want the original tail %q", messages[1].Text(), tail.Text())
	}

	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want once", len(prov.requests))
	}
	req := prov.requests[0]
	if req.Model != "test-model" {
		t.Errorf("summarize model = %q, want the session model", req.Model)
	}
	if len(req.Tools) != 0 {
		t.Errorf("the summarizer was offered %d tools, want none", len(req.Tools))
	}

	if len(recorder.events) != 1 || recorder.events[0].Type != session.EventCompaction {
		t.Fatalf("events = %+v, want one compaction event", recorder.events)
	}
	info := recorder.events[0].Compaction
	if info == nil {
		t.Fatal("the compaction event carries no compaction info")
	}
	if info.Replaced != 3 || info.Kept != 1 {
		t.Errorf("event = replaced %d kept %d, want 3 and 1", info.Replaced, info.Kept)
	}
	if info.Summary != messages[0].Text() {
		t.Errorf("event summary = %q, want the message that replaced the head", info.Summary)
	}

	if len(sink.replaced) != 1 || sink.replaced[0] != 3 || sink.kept[0] != 1 {
		t.Errorf("sink = replaced %v kept %v, want one (3, 1)", sink.replaced, sink.kept)
	}
}

// TestCompactWithNothingBeyondTheTailDoesNotCallTheModel checks the no-op:
// a conversation that is no longer than the kept tail is reported as
// replaced == 0 and the summarizer is never called.
func TestCompactWithNothingBeyondTheTailDoesNotCallTheModel(t *testing.T) {
	prov := &fakeProvider{}
	loop := New(Options{Provider: prov, KeepTail: 10, Model: "test-model"})
	loop.messages = compactConversation()[:2]

	replaced, kept, err := loop.Compact(context.Background())
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if replaced != 0 {
		t.Errorf("replaced = %d, want 0", replaced)
	}
	if kept != 2 {
		t.Errorf("kept = %d, want the 2 messages", kept)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the provider was called %d times, want none", len(prov.requests))
	}
	if got := len(loop.Messages()); got != 2 {
		t.Errorf("the conversation holds %d messages, want 2", got)
	}
}

// TestCompactIsRefusedInADelegatedLoop checks that a subagent cannot compact
// the conversation.
func TestCompactIsRefusedInADelegatedLoop(t *testing.T) {
	loop := New(Options{Provider: &fakeProvider{}, Delegated: true, KeepTail: 1})
	loop.messages = compactConversation()

	_, _, err := loop.Compact(context.Background())
	if err == nil {
		t.Fatal("Compact succeeded in a delegated loop")
	}
	if !strings.Contains(err.Error(), "subagent") {
		t.Errorf("error = %q, want it to say a subagent cannot compact", err)
	}
}

// compactGateProvider holds its first call open until the test releases it, so a
// test can call Compact while a turn is in flight.
type compactGateProvider struct {
	started chan struct{}
	release chan struct{}
}

// Name implements provider.Provider.
func (p *compactGateProvider) Name() string { return "gated" }

// Complete implements provider.Provider.
func (p *compactGateProvider) Complete(ctx context.Context, _ provider.Request) (*provider.Response, error) {
	close(p.started)
	select {
	case <-p.release:
		return textResponse("done"), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ContextWindow implements provider.Provider.
func (p *compactGateProvider) ContextWindow(string) int { return 1000 }

// TestCompactFailsWhileATurnIsRunning checks the busy guard of the manual
// path: a run in flight owns the conversation.
func TestCompactFailsWhileATurnIsRunning(t *testing.T) {
	prov := &compactGateProvider{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 1})
	loop.messages = compactConversation()

	var wg sync.WaitGroup
	var runErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, runErr = loop.Run(context.Background(), "a task")
	}()
	<-prov.started

	_, _, err := loop.Compact(context.Background())
	if !errors.Is(err, errLoopBusy) {
		t.Errorf("Compact while busy = %v, want errLoopBusy", err)
	}

	close(prov.release)
	wg.Wait()
	if runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
}

// TestCompactSurfacesAPreCompactRefusal checks that a refusal of the user's
// or project's PreCompact hook stops a manual compaction and is reported as
// ErrCompactionSkipped, with the conversation left untouched.
func TestCompactSurfacesAPreCompactRefusal(t *testing.T) {
	prov := &fakeProvider{}
	loop := New(Options{
		Provider: prov,
		Model:    "test-model",
		KeepTail: 1,
		Hooks: hooks.NewExecutor([]hooks.Hook{{
			Event:   hooks.EventPreCompact,
			Command: "echo not now && exit 1",
			Source:  hooks.SourceUser,
		}}, nil),
	})
	loop.messages = compactConversation()

	_, _, err := loop.Compact(context.Background())
	if err == nil {
		t.Fatal("Compact succeeded although the PreCompact hook refused it")
	}
	if !errors.Is(err, ErrCompactionSkipped) {
		t.Errorf("error = %v, want ErrCompactionSkipped", err)
	}
	if !strings.Contains(err.Error(), "PreCompact") || !strings.Contains(err.Error(), "not now") {
		t.Errorf("error = %q, want the hook and its reason", err)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the provider was called %d times, want none", len(prov.requests))
	}
	if got := len(loop.Messages()); got != 4 {
		t.Errorf("the conversation holds %d messages, want the 4 unchanged", got)
	}
}

// TestRunCompactCommand checks the /compact fallback of Run: it summarizes
// and answers with the counts, a short conversation says nothing was done,
// and arguments are a usage error.
func TestRunCompactCommand(t *testing.T) {
	t.Run("summarizes", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		}}
		loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 1})
		loop.messages = compactConversation()

		resp, err := loop.Run(context.Background(), "/compact")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		want := "context compacted: 3 messages summarized, 1 kept"
		if resp.Text() != want {
			t.Errorf("answer = %q, want %q", resp.Text(), want)
		}
		if got := len(loop.Messages()); got != 2 {
			t.Errorf("the conversation holds %d messages, want 2", got)
		}
		if loop.Busy() {
			t.Error("the loop is still busy after /compact returned")
		}
	})

	t.Run("nothing to compact", func(t *testing.T) {
		prov := &fakeProvider{}
		loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 10})
		loop.messages = compactConversation()[:2]

		resp, err := loop.Run(context.Background(), "/compact")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !strings.Contains(resp.Text(), "nothing to compact") {
			t.Errorf("answer = %q, want nothing to compact", resp.Text())
		}
		if len(prov.requests) != 0 {
			t.Errorf("the provider was called %d times, want none", len(prov.requests))
		}
	})

	t.Run("arguments are the focus", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		}}
		loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 1})
		loop.messages = compactConversation()

		resp, err := loop.Run(context.Background(), "/compact keep the deployment plan")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !strings.Contains(resp.Text(), "context compacted") {
			t.Errorf("answer = %q, want the compaction report", resp.Text())
		}
		if len(prov.requests) != 1 {
			t.Fatalf("the provider was called %d times, want once", len(prov.requests))
		}
		last := prov.requests[0].Messages[len(prov.requests[0].Messages)-1]
		if !strings.Contains(last.Text(), "keep the deployment plan") {
			t.Errorf("the summary instruction = %q, want the focus in it", last.Text())
		}
	})
}
