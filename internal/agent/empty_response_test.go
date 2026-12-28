package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// emptyResponseShapes returns one response for every shape the loop treats
// as an empty answer.
func emptyResponseShapes() map[string]*provider.Response {
	return map[string]*provider.Response{
		"whitespace-only text": finalResponse(" \n\t "),
		"empty text block": {
			Content:    []provider.Content{{Type: provider.BlockText, Text: ""}},
			StopReason: "end_turn",
		},
		"thinking-only opaque": {
			Content:    []provider.Content{{Type: provider.BlockOpaque, ReasoningContent: "thinking"}},
			StopReason: "end_turn",
		},
		"server-tool-only": {
			Content: []provider.Content{
				{Type: provider.BlockServerToolUse, ID: "srv-1", Name: "web_search", Input: map[string]any{"query": "x"}},
				{Type: provider.BlockServerToolResult, ToolUseID: "srv-1"},
			},
			StopReason: "end_turn",
		},
		"no content": {StopReason: "end_turn"},
	}
}

func TestNonFinalEmptyResponseRetriesOnce(t *testing.T) {
	for name, empty := range emptyResponseShapes() {
		t.Run(name, func(t *testing.T) {
			prov := &fakeProvider{responses: []*provider.Response{empty, textResponse("the answer")}}
			sink := &recordingSink{}
			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(&fakeTool{name: "fake_tool"}),
				Permission: allowAll{},
				Sink:       sink,
				Model:      "test-model",
			})

			resp, err := loop.Run(context.Background(), "answer me")
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if resp.Text() != "the answer" {
				t.Errorf("text = %q, want the answer", resp.Text())
			}
			if len(prov.requests) != 2 {
				t.Fatalf("provider was called %d times, want 2", len(prov.requests))
			}

			msgs := prov.requests[1].Messages
			last := msgs[len(msgs)-1]
			if last.Role != provider.RoleUser {
				t.Fatalf("last message role = %q, want user", last.Role)
			}
			if !strings.Contains(last.Text(), "Your previous response was empty. Please answer now.") {
				t.Errorf("nudge = %q, want the empty-response prompt", last.Text())
			}
			if !strings.Contains(last.Text(), "Tools are available") {
				t.Errorf("nudge = %q, want the tool hint", last.Text())
			}

			history := loop.Messages()
			if len(history) != 3 {
				t.Fatalf("history has %d messages, want user, nudge, assistant: %+v", len(history), history)
			}
			for _, msg := range history {
				if msg.Role == provider.RoleAssistant && !hasUsableText(msg.Content) {
					t.Errorf("the history holds an empty assistant message: %+v", msg)
				}
			}

			if len(sink.notices) != 1 {
				t.Fatalf("notices = %v, want one retry notice", sink.notices)
			}
			if !strings.Contains(sink.notices[0], "empty response; retrying once") {
				t.Errorf("notice = %q, want the retry notice", sink.notices[0])
			}
		})
	}
}

func TestEmptyResponseRetryNudgeOmitsToolHintWithoutTools(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{{StopReason: "end_turn"}, textResponse("the answer")}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
		Sink:       &recordingSink{},
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "answer me"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	msgs := prov.requests[1].Messages
	last := msgs[len(msgs)-1]
	if !strings.Contains(last.Text(), "Your previous response was empty. Please answer now.") {
		t.Errorf("nudge = %q, want the empty-response prompt", last.Text())
	}
	if strings.Contains(last.Text(), "Tools are available") {
		t.Errorf("nudge = %q, want no tool hint without tools", last.Text())
	}
}

func TestSecondConsecutiveEmptyResponseFails(t *testing.T) {
	for name, makeEmpty := range map[string]func() *provider.Response{
		"whitespace-only text": func() *provider.Response { return finalResponse(" \n\t ") },
		"empty text block": func() *provider.Response {
			return &provider.Response{
				Content:    []provider.Content{{Type: provider.BlockText, Text: ""}},
				StopReason: "end_turn",
			}
		},
		"thinking-only opaque": func() *provider.Response {
			return &provider.Response{
				Content:    []provider.Content{{Type: provider.BlockOpaque, ReasoningContent: "thinking"}},
				StopReason: "end_turn",
			}
		},
		"server-tool-only": func() *provider.Response {
			return &provider.Response{
				Content: []provider.Content{
					{Type: provider.BlockServerToolUse, ID: "srv-1", Name: "web_search", Input: map[string]any{"query": "x"}},
					{Type: provider.BlockServerToolResult, ToolUseID: "srv-1"},
				},
				StopReason: "end_turn",
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			prov := &fakeProvider{responses: []*provider.Response{makeEmpty(), makeEmpty()}}
			sink := &recordingSink{}
			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(&fakeTool{name: "fake_tool"}),
				Permission: allowAll{},
				Sink:       sink,
				Model:      "test-model",
			})

			_, err := loop.Run(context.Background(), "answer me")
			if err == nil {
				t.Fatal("Run returned no error for two empty responses")
			}
			if err.Error() != "the provider returned an empty response" {
				t.Errorf("error = %q, want the empty-response error", err)
			}
			if len(prov.requests) != 2 {
				t.Errorf("provider was called %d times, want 2", len(prov.requests))
			}
			if msgs := loop.Messages(); len(msgs) != 2 {
				t.Errorf("history has %d messages, want only the prompt and the nudge", len(msgs))
			}
			if len(sink.notices) != 1 {
				t.Errorf("notices = %v, want one retry notice", sink.notices)
			}
		})
	}
}

func TestToolCallOnlyResponseDoesNotRetry(t *testing.T) {
	tool := &fakeTool{name: "fake_tool"}
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "fake_tool"),
		textResponse("done"),
	}}
	sink := &recordingSink{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: allowAll{},
		Sink:       sink,
		Model:      "test-model",
	})

	resp, err := loop.Run(context.Background(), "do it")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "done" {
		t.Errorf("text = %q, want done", resp.Text())
	}
	if !tool.ran {
		t.Error("the tool did not run")
	}
	if len(prov.requests) != 2 {
		t.Errorf("provider was called %d times, want 2", len(prov.requests))
	}
	if len(sink.notices) != 0 {
		t.Errorf("notices = %v, want none", sink.notices)
	}
}

func TestPauseTurnEmptyStillContinues(t *testing.T) {
	cases := map[string]*provider.Response{
		"empty content": {StopReason: "pause_turn"},
		"server-tool-only content": {
			Content: []provider.Content{
				{Type: provider.BlockServerToolUse, ID: "srv-1", Name: "web_search", Input: map[string]any{"query": "x"}},
				{Type: provider.BlockServerToolResult, ToolUseID: "srv-1"},
			},
			StopReason: "pause_turn",
		},
	}
	for name, paused := range cases {
		t.Run(name, func(t *testing.T) {
			prov := &fakeProvider{responses: []*provider.Response{paused, textResponse("after pause")}}
			sink := &recordingSink{}
			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(),
				Permission: allowAll{},
				Sink:       sink,
				Model:      "test-model",
			})

			resp, err := loop.Run(context.Background(), "answer me")
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if resp.Text() != "after pause" {
				t.Errorf("text = %q, want after pause", resp.Text())
			}
			if len(prov.requests) != 2 {
				t.Errorf("provider was called %d times, want 2", len(prov.requests))
			}
			if len(sink.notices) != 0 {
				t.Errorf("notices = %v, want none for a pause_turn", sink.notices)
			}
			for _, msg := range prov.requests[1].Messages {
				if strings.Contains(msg.Text(), "Your previous response was empty") {
					t.Errorf("the paused turn got the empty-response nudge: %q", msg.Text())
				}
			}
		})
	}
}

// TestDelegatedEmptyRetryDoesNotAdvanceTurns checks that the empty-response
// retry of a delegated child does not count as a user turn or start a
// checkpoint turn, mirroring every other user-message injection.
func TestDelegatedEmptyRetryDoesNotAdvanceTurns(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{{StopReason: "end_turn"}, textResponse("the answer")}}
	checkpointer := &verifyCheckpointer{}
	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   allowAll{},
		Sink:         &recordingSink{},
		Delegated:    true,
		Checkpointer: checkpointer,
		Model:        "test-model",
	})

	resp, err := loop.Run(context.Background(), "answer me")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "the answer" {
		t.Errorf("text = %q, want the answer", resp.Text())
	}
	if len(prov.requests) != 2 {
		t.Errorf("provider was called %d times, want 2", len(prov.requests))
	}
	if loop.UserTurns() != 0 {
		t.Errorf("user turns = %d, want 0 for a delegated retry", loop.UserTurns())
	}
	if len(checkpointer.turns) != 0 {
		t.Errorf("checkpoint turns = %v, want none for a delegated retry", checkpointer.turns)
	}
}

func TestFinalTurnEmptyResponseNeverRetries(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{{StopReason: "end_turn"}}}
	sink := &recordingSink{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
		Sink:       sink,
		MaxTurns:   1,
		Model:      "test-model",
	})

	_, err := loop.Run(context.Background(), "wrap up")
	if err == nil || !strings.Contains(err.Error(), "gave up after 1 turns") {
		t.Fatalf("error = %v, want the gave-up error", err)
	}
	if len(prov.requests) != 1 {
		t.Errorf("provider was called %d times, want 1", len(prov.requests))
	}
	if len(sink.notices) != 0 {
		t.Errorf("notices = %v, want none on the final turn", sink.notices)
	}
}

func TestEmptyResponseRetryRecordsTheNudge(t *testing.T) {
	store, writer := testStore(t)
	prov := &fakeProvider{responses: []*provider.Response{{StopReason: "end_turn"}, textResponse("done")}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: allowAll{},
		Recorder:   writer,
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "answer me"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := eventTypes(t, store, loopID(t, store))
	want := []session.EventType{
		session.EventSessionStart,
		session.EventUserMessage,
		session.EventUserMessage,
		session.EventAssistantMessage,
		session.EventSessionEnd,
	}
	if len(got) != len(want) {
		t.Fatalf("transcript events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d = %q, want %q", i, got[i], want[i])
		}
	}
}
