package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// compactionSink records the compaction of a session.
//
// The compaction is not model output: it is something the session did, and a
// sink that does not care about it is not broken. A sink that does care
// implements Compacted.
type compactionSink struct {
	replaced []int
	kept     []int
}

var _ provider.EventSink = (*compactionSink)(nil)

// TextDelta implements provider.EventSink.
func (s *compactionSink) TextDelta(string) {}

// ToolCallStarted implements provider.EventSink.
func (s *compactionSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *compactionSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *compactionSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *compactionSink) ToolResult(string, string, string, bool) {}

// TokenUsage implements provider.EventSink.
func (s *compactionSink) TokenUsage(provider.Usage) {}

// Compacted implements CompactionSink.
func (s *compactionSink) Compacted(replaced, kept int) {
	s.replaced = append(s.replaced, replaced)
	s.kept = append(s.kept, kept)
}

// failingProvider replays scripted responses and fails on one call.
//
// The compaction is a call of its own, and a test that wants the run to fail
// has to fail exactly that call.
type failingProvider struct {
	responses []*provider.Response
	failAt    int
	index     int
	requests  []provider.Request
}

// Name implements provider.Provider.
func (p *failingProvider) Name() string { return "failing" }

// Complete implements provider.Provider.
func (p *failingProvider) Complete(_ context.Context, req provider.Request) (*provider.Response, error) {
	p.requests = append(p.requests, req)
	if p.index == p.failAt {
		p.index++
		return nil, errors.New("the model is unreachable")
	}
	if p.index >= len(p.responses) {
		return nil, errors.New("failing provider: no scripted response left")
	}
	resp := p.responses[p.index]
	p.index++
	return resp, nil
}

// ContextWindow implements provider.Provider.
func (p *failingProvider) ContextWindow(string) int { return 1000 }

// headedSummary wraps a scripted summary text with every required
// heading, so a fixture summary passes compaction's heading validation.
// The marker text stays searchable for the assertions that look for it.
func headedSummary(text string) string {
	return text + "\n\n## Task\nx\n## Decisions\nx\n## Files\nx\n## Plan\nx\n## Open questions\nx\n## Verification\nx\n## Failed attempts\nx\n## User messages\nx\n## Errors\nx\n## Where work stopped\nx"
}

// summaryCalls returns the calls that asked for a summary.
//
// The summary is a call of its own, and it carries the compaction prompt, so
// it is told apart from the calls of the conversation.
func summaryCalls(requests []provider.Request) []provider.Request {
	var calls []provider.Request
	for _, req := range requests {
		if strings.Contains(req.System, "compacting") {
			calls = append(calls, req)
		}
	}
	return calls
}

// TestTheCompactionStartsAtTheThreshold checks when the head of the
// conversation is summarized.
//
// The threshold is the point where the context does not fit anymore, so a
// context below it is left alone and a context at it is compacted.
func TestTheCompactionStartsAtTheThreshold(t *testing.T) {
	cases := []struct {
		name string
		// tokens is the size of the context the provider reports.
		tokens int
		// wantSummary says whether the conversation has to be compacted.
		wantSummary bool
	}{
		// Below by a margin, not by one token: the trigger now adds the
		// estimated growth since the measurement (the answer and the
		// next prompt) to the measured 499, which correctly crosses.
		{name: "below the threshold", tokens: 400, wantSummary: false},
		{name: "at the threshold", tokens: 500, wantSummary: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			responses := []*provider.Response{
				withUsage(finalResponse("the first answer"), tc.tokens, 10),
			}
			if tc.wantSummary {
				responses = append(responses, withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20))
			}
			responses = append(responses, withUsage(finalResponse("the second answer"), 200, 10))

			prov := &scriptedProvider{responses: responses}

			loop := New(Options{
				Provider:            prov,
				Permission:          allowAll{},
				Model:               "test-model",
				ContextWindow:       1000,
				CompactionThreshold: 0.5,
				KeepTail:            1,
			})

			if _, err := loop.Run(context.Background(), "the first task"); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if _, err := loop.Run(context.Background(), "the second task"); err != nil {
				t.Fatalf("Run: %v", err)
			}

			got := len(summaryCalls(prov.requests))
			if got != 0 && !tc.wantSummary {
				t.Fatalf("the conversation was compacted %d times, want none", got)
			}
			if tc.wantSummary && got != 1 {
				t.Fatalf("the conversation was compacted %d times, want 1", got)
			}

			if !tc.wantSummary {
				return
			}

			// The summary replaces the head of the conversation, and the
			// request that is being worked on survives it.
			messages := loop.Messages()
			if !strings.Contains(messages[0].Text(), "THE SUMMARY") {
				t.Errorf("the first message = %q, want the summary", messages[0].Text())
			}
			if !strings.Contains(messages[1].Text(), "the second task") {
				t.Errorf("the second message = %q, want the request that follows the summary",
					messages[1].Text())
			}
		})
	}
}

// TestTheCompactionKeepsTheTailOutOfAToolResult checks where the boundary of
// the tail falls.
//
// A tail that starts with the result of a tool is a request the API
// rejects: the call that produced the result is in the head, and a result
// without its call is not a conversation.
func TestTheCompactionKeepsTheTailOutOfAToolResult(t *testing.T) {
	cases := []struct {
		name     string
		messages []provider.Message
		want     int
	}{
		{
			name: "the boundary falls inside a run of tool results",
			messages: []provider.Message{
				{Role: provider.RoleUser},
				{Role: provider.RoleAssistant},
				{Role: provider.RoleTool},
				{Role: provider.RoleTool},
				{Role: provider.RoleUser},
			},
			want: 1,
		},
		{
			name: "the boundary falls on the result of a tool",
			messages: []provider.Message{
				{Role: provider.RoleUser},
				{Role: provider.RoleAssistant},
				{Role: provider.RoleTool},
				{Role: provider.RoleUser},
			},
			want: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loop := New(Options{Provider: &fakeProvider{}, KeepTail: 2})
			loop.messages = tc.messages

			split := loop.splitPoint()
			if split != tc.want {
				t.Errorf("the boundary is at %d, want %d", split, tc.want)
			}
			if split < len(tc.messages) && tc.messages[split].Role == provider.RoleTool {
				t.Errorf("the tail starts with the result of a tool")
			}
		})
	}
}

// TestTheCompactionDoesNotRunTwiceInARow checks the guard of the compaction.
//
// A session that was just compacted starts over with a small context, and a
// compaction before the context grew would replace the summary with a
// summary of the summary.
func TestTheCompactionDoesNotRunTwiceInARow(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the first answer"), 600, 10),
		withUsage(finalResponse(headedSummary("THE FIRST SUMMARY")), 100, 20),
		withUsage(finalResponse("the second answer"), 650, 10),
		withUsage(finalResponse("the third answer"), 800, 10),
		withUsage(finalResponse(headedSummary("THE SECOND SUMMARY")), 100, 20),
		withUsage(finalResponse("the fourth answer"), 200, 10),
	}}

	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
	})

	// The context grew from 600 to 650 tokens, and a session that was
	// compacted needs a hundred tokens of growth before it compacts again.
	for i := 0; i < 3; i++ {
		if _, err := loop.Run(context.Background(), "the task"); err != nil {
			t.Fatalf("Run: %v", err)
		}
	}
	if got := len(summaryCalls(prov.requests)); got != 1 {
		t.Fatalf("the conversation was compacted %d times, want 1", got)
	}

	// The context grew past the guard, so the head is summarized again.
	if _, err := loop.Run(context.Background(), "the task"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(summaryCalls(prov.requests)); got != 2 {
		t.Fatalf("the conversation was compacted %d times, want 2", got)
	}
}

// TestTheCompactionFailsWhenTheSummaryFails checks that a run that cannot be
// compacted fails instead of asking a model that does not fit.
func TestTheCompactionFailsWhenTheSummaryFails(t *testing.T) {
	prov := &failingProvider{
		responses: []*provider.Response{
			withUsage(finalResponse("the first answer"), 600, 10),
			withUsage(finalResponse("the second answer"), 200, 10),
		},
		// The second call is the summary.
		failAt: 1,
	}

	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	_, err := loop.Run(context.Background(), "the second task")
	if err == nil {
		t.Fatal("the run returned no error although the summary failed")
	}
	if !strings.Contains(err.Error(), "summarize the conversation") {
		t.Fatalf("the error %q does not report the failed summary", err)
	}
}

// TestTheCompactionFailsWhenTheModelReturnsNoSummary checks that an empty
// summary is refused.
//
// A summary that says nothing would replace the head of the conversation with
// nothing, and the model would start the work over.
func TestTheCompactionFailsWhenTheModelReturnsNoSummary(t *testing.T) {
	// Both the summary and its one nudge retry come back empty: the
	// nudge consumes the second scripted response, so it is empty too.
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the first answer"), 600, 10),
		{
			Content:    []provider.Content{{Type: provider.BlockText, Text: "   "}},
			StopReason: "end_turn",
		},
		{
			Content:    []provider.Content{{Type: provider.BlockText, Text: "   "}},
			StopReason: "end_turn",
		},
	}}

	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	_, err := loop.Run(context.Background(), "the second task")
	if err == nil {
		t.Fatal("the run returned no error although the summary was empty")
	}
	if !strings.Contains(err.Error(), "no summary") {
		t.Fatalf("the error %q does not report the empty summary", err)
	}
}

// TestTheCompactionSkipsAConversationShorterThanTheTail checks the
// conversation that is too short to be compacted.
//
// There is nothing to summarize when the whole conversation is the tail, and
// a summary of the tail would be the tail.
func TestTheCompactionSkipsAConversationShorterThanTheTail(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the first answer"), 600, 10),
		withUsage(finalResponse("the second answer"), 200, 10),
	}}

	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            10,
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := loop.Run(context.Background(), "the second task"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := len(summaryCalls(prov.requests)); got != 0 {
		t.Fatalf("the conversation was compacted %d times, want none", got)
	}

	messages := loop.Messages()
	if len(messages) != 4 {
		t.Fatalf("the conversation holds %d messages, want 4", len(messages))
	}
	if !strings.Contains(messages[0].Text(), "the first task") {
		t.Errorf("the first message = %q, want the first request", messages[0].Text())
	}
}

// TestTheCompactionThatCannotBeRecordedFailsTheRun checks that a compaction
// the transcript cannot hold stops the run.
//
// A compaction that is not written down is a compaction that did not happen,
// and the next turn would compact a conversation that is already compacted.
func TestTheCompactionThatCannotBeRecordedFailsTheRun(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the first answer"), 600, 10),
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		withUsage(finalResponse("the second answer"), 200, 10),
	}}

	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Recorder:            &compactionFailingRecorder{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	_, err := loop.Run(context.Background(), "the second task")
	if err == nil {
		t.Fatal("the run returned no error although the compaction was not recorded")
	}
	if !strings.Contains(err.Error(), "the transcript is full") {
		t.Fatalf("the error %q does not carry the failure of the recorder", err)
	}
}

// compactionFailingRecorder refuses the compaction and writes everything else.
//
// The events of a compaction are what the transcript needs most: without
// them a resumed session cannot tell that the conversation was compacted.
type compactionFailingRecorder struct{}

var _ Recorder = (*compactionFailingRecorder)(nil)

// Record implements Recorder.
func (r *compactionFailingRecorder) Record(event session.Event) error {
	if event.Type == session.EventCompaction {
		return errors.New("the transcript is full")
	}
	return nil
}

// TestTheCompactionIsReportedToTheSink checks that the session tells its
// sink that the conversation was compacted.
func TestTheCompactionIsReportedToTheSink(t *testing.T) {
	sink := &compactionSink{}

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the first answer"), 600, 10),
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		withUsage(finalResponse("the second answer"), 200, 10),
	}}

	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Sink:                sink,
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := loop.Run(context.Background(), "the second task"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(sink.replaced) != 1 {
		t.Fatalf("the sink was told about %d compactions, want 1", len(sink.replaced))
	}
	if sink.replaced[0] != 2 {
		t.Errorf("the sink was told that %d messages were replaced, want 2", sink.replaced[0])
	}
	if sink.kept[0] != 1 {
		t.Errorf("the sink was told that %d messages were kept, want 1", sink.kept[0])
	}
}
