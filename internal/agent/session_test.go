package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// withUsage returns a response that reports a token accounting.
//
// The measurement is what drives the compaction, so a test that wants a
// compaction has to be able to say how big the context was.
func withUsage(resp *provider.Response, input, output int) *provider.Response {
	resp.Usage = provider.Usage{InputTokens: input, OutputTokens: output}
	return resp
}

// testStore returns a session store over a throwaway directory.
func testStore(t *testing.T) (*session.Store, *session.Writer) {
	t.Helper()

	store := session.NewStore(filepath.Join(t.TempDir(), "sessions"))
	writer, _, err := store.CreateNew(session.SessionInfo{Model: "test/model"})
	if err != nil {
		t.Fatalf("CreateNew: %v", err)
	}

	// The transcript is an open file: it has to be closed before the
	// throwaway directory is removed.
	t.Cleanup(func() {
		writer.Close("test")
	})

	return store, writer
}

// eventTypes returns the types of the events of a transcript, in order.
func eventTypes(t *testing.T, store *session.Store, id string) []session.EventType {
	t.Helper()

	transcript, err := store.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	types := make([]session.EventType, 0, len(transcript.Events))
	for _, ev := range transcript.Events {
		types = append(types, ev.Type)
	}
	return types
}

// TestTheTranscriptHoldsTheEventsInOrder checks the shape of the
// transcript: one event per thing that happened, in the order it
// happened.
func TestTheTranscriptHoldsTheEventsInOrder(t *testing.T) {
	store, writer := testStore(t)

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(toolUseResponse("call-1", "write_file", map[string]any{
			"path":    filepath.Join(t.TempDir(), "out.txt"),
			"content": "hello\n",
		}), 120, 30),
		withUsage(finalResponse("the file is written"), 200, 10),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewWriteFile()),
		Permission: allowAll{},
		Recorder:   writer,
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "write the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := eventTypes(t, store, loopID(t, store))
	want := []session.EventType{
		session.EventSessionStart,
		session.EventUserMessage,
		session.EventAssistantMessage,
		session.EventToolCall,
		session.EventToolResult,
		session.EventAssistantMessage,
		session.EventSessionEnd,
	}

	if len(got) != len(want) {
		t.Fatalf("the transcript holds the events %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d is a %q, want a %q", i, got[i], want[i])
		}
	}
}

func TestTheLoopRecordsTheSession(t *testing.T) {
	store, writer := testStore(t)

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(toolUseResponse("call-1", "write_file", map[string]any{
			"path":    filepath.Join(t.TempDir(), "out.txt"),
			"content": "hello\n",
		}), 120, 30),
		withUsage(finalResponse("the file is written"), 200, 10),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewWriteFile()),
		Permission: allowAll{},
		Recorder:   writer,
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "write the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open(loopID(t, store))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	var types []session.EventType
	for _, ev := range transcript.Events {
		types = append(types, ev.Type)
	}

	want := []session.EventType{
		session.EventSessionStart,
		session.EventUserMessage,
		session.EventAssistantMessage,
		session.EventToolCall,
		session.EventToolResult,
		session.EventAssistantMessage,
		session.EventSessionEnd,
	}

	if len(types) != len(want) {
		t.Fatalf("the transcript holds the events %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Errorf("event %d is a %q, want a %q", i, types[i], want[i])
		}
	}

	// The accounting of the calls is kept, so the session knows what it
	// cost.
	usage := transcript.Usage()
	if usage.InputTokens != 320 {
		t.Errorf("the input tokens = %d, want 320", usage.InputTokens)
	}
	if usage.OutputTokens != 40 {
		t.Errorf("the output tokens = %d, want 40", usage.OutputTokens)
	}
	if got := transcript.ContextTokens(); got != 200 {
		t.Errorf("the context = %d tokens, want 200", got)
	}
}

// loopID returns the identifier of the only session of a store.
func loopID(t *testing.T, store *session.Store) string {
	t.Helper()

	ids, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(ids) != 1 {
		t.Fatalf("the store holds %d sessions, want 1", len(ids))
	}
	return ids[0]
}

// TestAResumedSessionRebuildsTheSameMessages is the test the whole phase
// stands on: the conversation a resumed session starts with is the
// conversation the live session had.
func TestAResumedSessionRebuildsTheSameMessages(t *testing.T) {
	store, writer := testStore(t)

	path := filepath.Join(t.TempDir(), "out.txt")

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(toolUseResponse("call-1", "write_file", map[string]any{
			"path":    path,
			"content": "hello\n",
		}), 120, 30),
		withUsage(finalResponse("the file is written"), 200, 10),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewWriteFile()),
		Permission: allowAll{},
		Recorder:   writer,
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "write the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	live := loop.Messages()

	transcript, err := store.Open(loopID(t, store))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	restored := transcript.Messages()

	if len(restored) != len(live) {
		t.Fatalf("the restored conversation holds %d messages, the live one holds %d",
			len(restored), len(live))
	}

	for i := range live {
		if restored[i].Role != live[i].Role {
			t.Errorf("message %d has the role %q, want %q", i, restored[i].Role, live[i].Role)
		}
		if len(restored[i].Content) != len(live[i].Content) {
			t.Errorf("message %d holds %d blocks, want %d", i, len(restored[i].Content), len(live[i].Content))
			continue
		}
		for j := range live[i].Content {
			got, want := restored[i].Content[j], live[i].Content[j]
			if got.Type != want.Type {
				t.Errorf("block %d of message %d has the type %q, want %q", j, i, got.Type, want.Type)
			}
			if got.Text != want.Text {
				t.Errorf("block %d of message %d = %q, want %q", j, i, got.Text, want.Text)
			}
			if got.ID != want.ID {
				t.Errorf("block %d of message %d has the id %q, want %q", j, i, got.ID, want.ID)
			}
			if got.Name != want.Name {
				t.Errorf("block %d of message %d has the tool %q, want %q", j, i, got.Name, want.Name)
			}
			if got.ToolUseID != want.ToolUseID {
				t.Errorf("block %d of message %d has the tool id %q, want %q", j, i, got.ToolUseID, want.ToolUseID)
			}
			if got.IsError != want.IsError {
				t.Errorf("block %d of message %d has the error flag %v, want %v", j, i, got.IsError, want.IsError)
			}
		}
	}
}

func TestTheCompactionSummarizesTheHeadOfTheConversation(t *testing.T) {
	store, writer := testStore(t)

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(toolUseResponse("call-1", "write_file", map[string]any{
			"path":    filepath.Join(t.TempDir(), "out.txt"),
			"content": "hello\n",
		}), 400, 30),
		withUsage(finalResponse("the first answer"), 600, 10),
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 50),
		withUsage(finalResponse("the second answer"), 200, 10),
	}}

	loop := New(Options{
		Provider:            prov,
		Tools:               tools.NewRegistry(tools.NewWriteFile()),
		Permission:          allowAll{},
		Recorder:            writer,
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
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The compaction is a call of its own: it sits between the two
	// answers of the model.
	if len(prov.requests) != 4 {
		t.Fatalf("the provider was called %d times, want 4", len(prov.requests))
	}

	summaryRequest := prov.requests[2]
	// The summary call is a fork of the parent request shape, tool
	// definitions included, so the provider cache carries the
	// conversation into it. Nothing the summary call names is executed:
	// summarize reads only its text, and a tool-only reply is malformed.
	if len(summaryRequest.Tools) != 1 || summaryRequest.Tools[0].Name != "write_file" {
		t.Errorf("the summary call carries %d tools, want the parent's write_file fork", len(summaryRequest.Tools))
	}
	if summaryRequest.System == "" {
		t.Error("the summary call carries no system prompt")
	}
	for _, want := range []string{"task", "decisions", "paths", "plan"} {
		if !strings.Contains(strings.ToLower(summaryRequest.System), want) {
			t.Errorf("the summary prompt does not ask for the %s", want)
		}
	}

	// The conversation that is summarized is the head of it, and the
	// request carries it.
	conversation := summaryRequest.Messages[0].Text()
	if !strings.Contains(conversation, "the first task") {
		t.Errorf("the summary request does not carry the first task: %q", conversation)
	}
	if strings.Contains(conversation, "the second task") {
		t.Errorf("the summary request carries the task that is not summarized: %q", conversation)
	}

	// The summary is a record, not a turn of the conversation: it enters
	// as a user message and it does not pretend to be an answer.
	messages := loop.Messages()
	if messages[0].Role != provider.RoleUser {
		t.Errorf("the summary is a %q message, want a %q", messages[0].Role, provider.RoleUser)
	}
	if !strings.Contains(messages[0].Text(), "THE SUMMARY") {
		t.Errorf("the summary = %q, want it to carry the summary", messages[0].Text())
	}
	if messages[1].Role != provider.RoleUser {
		t.Errorf("the message after the summary is a %q, want the request that follows it",
			messages[1].Role)
	}

	// The compaction is recorded, so a resumed session has the same
	// context as a live one.
	transcript, err := store.Open(loopID(t, store))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	var compaction *session.CompactionInfo
	for _, ev := range transcript.Events {
		if ev.Type == session.EventCompaction {
			compaction = ev.Compaction
		}
	}
	if compaction == nil {
		t.Fatal("the transcript holds no compaction event")
	}
	if compaction.Replaced != 4 {
		t.Errorf("the compaction replaced %d messages, want 4", compaction.Replaced)
	}
	if compaction.Kept != 1 {
		t.Errorf("the compaction kept %d messages, want 1", compaction.Kept)
	}
	if !strings.Contains(compaction.Summary, "THE SUMMARY") {
		t.Errorf("the compaction summary = %q, want it to carry the summary", compaction.Summary)
	}

	// The spend of the session counts the summarization call.
	usage := transcript.Usage()
	if usage.OutputTokens != 100 {
		t.Errorf("the output tokens = %d, want 100: the summary is a call and it is paid for",
			usage.OutputTokens)
	}

	// A resumed session sees the same conversation.
	restored := transcript.Messages()
	if len(restored) != len(messages) {
		t.Fatalf("the restored conversation holds %d messages, the live one holds %d",
			len(restored), len(messages))
	}
	for i := range messages {
		if restored[i].Role != messages[i].Role {
			t.Errorf("message %d has the role %q, want %q", i, restored[i].Role, messages[i].Role)
		}
		if restored[i].Text() != messages[i].Text() {
			t.Errorf("message %d = %q, want %q", i, restored[i].Text(), messages[i].Text())
		}
	}
}

func TestTheCompactionKeepsTheTailVerbatim(t *testing.T) {
	_, writer := testStore(t)

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the first answer"), 600, 10),
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 50),
		withUsage(finalResponse("the second answer"), 200, 10),
	}}

	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Recorder:            writer,
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            2,
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := loop.Run(context.Background(), "the second task"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	messages := loop.Messages()

	// The summary replaces the head, and the tail keeps the request
	// that is being worked on.
	if !strings.Contains(messages[0].Text(), "THE SUMMARY") {
		t.Errorf("the first message = %q, want the summary", messages[0].Text())
	}

	var tail string
	for _, msg := range messages[1:] {
		tail += msg.Text() + " "
	}
	if !strings.Contains(tail, "the second task") {
		t.Errorf("the tail = %q, want the request that follows the summary", tail)
	}
	if strings.Contains(tail, "the first task") {
		t.Errorf("the tail = %q, want the first request to be summarized away", tail)
	}
}

func TestTheCompactionDoesNotRunOnAShortConversation(t *testing.T) {
	store, writer := testStore(t)

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the answer"), 400, 10),
	}}

	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Recorder:            writer,
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            10,
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// There is nothing to summarize: the conversation is shorter than
	// the tail that is kept.
	if len(prov.requests) != 1 {
		t.Errorf("the provider was called %d times, want 1", len(prov.requests))
	}

	transcript, err := store.Open(loopID(t, store))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, ev := range transcript.Events {
		if ev.Type == session.EventCompaction {
			t.Error("the transcript holds a compaction event although there was nothing to compact")
		}
	}
}

func TestTheLoopCountsTheTokensOfTheSession(t *testing.T) {
	_, writer := testStore(t)

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(toolUseResponse("call-1", "write_file", map[string]any{
			"path":    filepath.Join(t.TempDir(), "out.txt"),
			"content": "hello\n",
		}), 120, 30),
		withUsage(finalResponse("the file is written"), 200, 10),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewWriteFile()),
		Permission: allowAll{},
		Recorder:   writer,
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "write the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	usage := loop.Usage()
	if usage.InputTokens != 320 {
		t.Errorf("the input tokens = %d, want 320", usage.InputTokens)
	}
	if usage.OutputTokens != 40 {
		t.Errorf("the output tokens = %d, want 40", usage.OutputTokens)
	}
	if got := loop.ContextTokens(); got != 200 {
		t.Errorf("the context = %d tokens, want the input size of the last call", got)
	}
}

// TestTheContextIsMeasuredWithTheCachedTokens counts the tokens that came
// from the cache as part of the context: they are in the prompt the model
// read, so a session whose prefix is cached is not an empty one.
func TestTheContextIsMeasuredWithTheCachedTokens(t *testing.T) {
	_, writer := testStore(t)

	resp := finalResponse("the answer")
	resp.Usage = provider.Usage{InputTokens: 55, CacheReadTokens: 6144, OutputTokens: 16}

	prov := &scriptedProvider{responses: []*provider.Response{resp}}

	loop := New(Options{
		Provider:   prov,
		Permission: allowAll{},
		Recorder:   writer,
		Model:      "test-model",
	})

	if _, err := loop.Run(context.Background(), "the task"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := loop.ContextTokens(); got != 6199 {
		t.Errorf("the context = %d tokens, want 6199", got)
	}
	if got := loop.Usage(); got.InputTokens != 55 || got.CacheReadTokens != 6144 || got.TotalInputTokens() != 6199 {
		t.Errorf("the usage = %+v (total input %d), want uncached 55 cache read 6144 total input 6199",
			got, got.TotalInputTokens())
	}
}

func TestRestorePutsTheConversationBack(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("the answer"), 100, 10),
	}}

	loop := New(Options{
		Provider:   prov,
		Permission: allowAll{},
		Model:      "test-model",
	})

	loop.Restore(History{
		Messages: []provider.Message{{
			Role:    provider.RoleUser,
			Content: []provider.Content{{Type: provider.BlockText, Text: "the earlier task"}},
		}},
		Usage:         provider.Usage{InputTokens: 500, OutputTokens: 60},
		ContextTokens: 500,
	})

	if got := loop.Usage(); got.InputTokens != 500 || got.OutputTokens != 60 {
		t.Errorf("the usage = %+v, want the accounting of the previous session", got)
	}
	if got := loop.ContextTokens(); got != 500 {
		t.Errorf("the context = %d tokens, want 500", got)
	}

	if _, err := loop.Run(context.Background(), "the new task"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The restored conversation is still there, and the new request
	// follows it.
	messages := loop.Messages()
	if len(messages) != 3 {
		t.Fatalf("the conversation holds %d messages, want 3", len(messages))
	}
	if !strings.Contains(messages[0].Text(), "the earlier task") {
		t.Errorf("the first message = %q, want the restored one", messages[0].Text())
	}
	if !strings.Contains(messages[1].Text(), "the new task") {
		t.Errorf("the second message = %q, want the new request", messages[1].Text())
	}
}
