package session

import (
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// transcriptWith builds a transcript from a list of events.
func transcriptWith(events ...Event) *Transcript {
	return &Transcript{ID: "20261122-153000-a3f1", Events: events}
}

// userEvent builds a user message event.
func userEvent(text string) Event {
	return Event{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{text}}}
}

// assistantEvent builds an assistant turn event.
func assistantEvent(text string) Event {
	return Event{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{text}}}
}

// toolCallEvent builds a tool call event.
func toolCallEvent(id, name string, input map[string]any) Event {
	return Event{Type: EventToolCall, Tool: &ToolInfo{ID: id, Name: name, Input: input}}
}

// toolResultEvent builds a tool result event.
func toolResultEvent(id, name, output string) Event {
	return Event{Type: EventToolResult, Tool: &ToolInfo{ID: id, Name: name, Output: output}}
}

func TestMessagesRebuildTheConversation(t *testing.T) {
	transcript := transcriptWith(
		userEvent("write the file"),
		assistantEvent("I write it."),
		toolCallEvent("call-1", "write_file", map[string]any{"path": "out.txt"}),
		toolResultEvent("call-1", "write_file", "wrote out.txt (5 bytes)"),
		assistantEvent("the file is written"),
	)

	got := transcript.Messages()

	want := []provider.Message{
		{
			Role:    provider.RoleUser,
			Content: []provider.Content{{Type: provider.BlockText, Text: "write the file"}},
		},
		{
			Role: provider.RoleAssistant,
			Content: []provider.Content{
				{Type: provider.BlockText, Text: "I write it."},
				{Type: provider.BlockToolUse, ID: "call-1", Name: "write_file", Input: map[string]any{"path": "out.txt"}},
			},
		},
		{
			Role: provider.RoleTool,
			Content: []provider.Content{{
				Type:      provider.BlockToolResult,
				ToolUseID: "call-1",
				Text:      "wrote out.txt (5 bytes)",
			}},
		},
		{
			Role:    provider.RoleAssistant,
			Content: []provider.Content{{Type: provider.BlockText, Text: "the file is written"}},
		},
	}

	if len(got) != len(want) {
		t.Fatalf("the rebuilt conversation holds %d messages, want %d", len(got), len(want))
	}

	for i := range want {
		if got[i].Role != want[i].Role {
			t.Errorf("message %d has the role %q, want %q", i, got[i].Role, want[i].Role)
		}
		if len(got[i].Content) != len(want[i].Content) {
			t.Errorf("message %d holds %d blocks, want %d", i, len(got[i].Content), len(want[i].Content))
			continue
		}
		for j := range want[i].Content {
			if got[i].Content[j].Type != want[i].Content[j].Type {
				t.Errorf("block %d of message %d has the type %q, want %q",
					j, i, got[i].Content[j].Type, want[i].Content[j].Type)
			}
			if got[i].Content[j].Text != want[i].Content[j].Text {
				t.Errorf("block %d of message %d = %q, want %q",
					j, i, got[i].Content[j].Text, want[i].Content[j].Text)
			}
			if got[i].Content[j].ID != want[i].Content[j].ID {
				t.Errorf("block %d of message %d has the id %q, want %q",
					j, i, got[i].Content[j].ID, want[i].Content[j].ID)
			}
		}
	}
}

func TestMessagesKeepTheOrderOfTheBlocks(t *testing.T) {
	// An assistant turn can produce more than one text block, and the
	// order of the blocks is part of the conversation.
	transcript := transcriptWith(
		userEvent("do it"),
		Event{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"first", "second"}}},
	)

	got := transcript.Messages()

	if len(got) != 2 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 2", len(got))
	}
	if len(got[1].Content) != 2 {
		t.Fatalf("the assistant message holds %d blocks, want 2", len(got[1].Content))
	}
	if got[1].Content[0].Text != "first" || got[1].Content[1].Text != "second" {
		t.Errorf("the blocks = %q, want them in the order they were produced",
			got[1].Content[0].Text+" "+got[1].Content[1].Text)
	}
}

func TestMessagesDropAHalfExchange(t *testing.T) {
	// A session that died in the middle of a tool call leaves a call
	// without its result. The model never saw it, so it must not be
	// sent back.
	transcript := transcriptWith(
		userEvent("write the file"),
		assistantEvent("I write it."),
		toolCallEvent("call-1", "write_file", map[string]any{"path": "out.txt"}),
	)

	got := transcript.Messages()

	if len(got) != 2 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 2", len(got))
	}
	if got[1].Role != provider.RoleAssistant {
		t.Errorf("the second message has the role %q, want %q", got[1].Role, provider.RoleAssistant)
	}
	if len(got[1].Content) != 1 {
		t.Fatalf("the assistant message holds %d blocks, want 1", len(got[1].Content))
	}
	if got[1].Content[0].Type != provider.BlockText {
		t.Errorf("the block has the type %q, want the text of the turn", got[1].Content[0].Type)
	}
}

func TestMessagesDropAResultWithoutItsCall(t *testing.T) {
	transcript := transcriptWith(
		userEvent("write the file"),
		toolResultEvent("call-1", "write_file", "wrote out.txt"),
	)

	got := transcript.Messages()

	if len(got) != 1 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 1", len(got))
	}
	if got[0].Role != provider.RoleUser {
		t.Errorf("the message has the role %q, want %q", got[0].Role, provider.RoleUser)
	}
}

func TestMessagesApplyACompaction(t *testing.T) {
	// The compaction replaced the head of the conversation with the
	// summary, and kept the tail verbatim.
	transcript := transcriptWith(
		userEvent("the first task"),
		assistantEvent("the first answer"),
		userEvent("the second task"),
		assistantEvent("the second answer"),
		Event{Type: EventCompaction, Compaction: &CompactionInfo{
			Summary:  "the summary of the first task",
			Replaced: 2,
			Kept:     2,
		}},
	)

	got := transcript.Messages()

	if len(got) != 3 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 3", len(got))
	}
	if got[0].Role != provider.RoleUser {
		t.Errorf("the first message has the role %q, want %q", got[0].Role, provider.RoleUser)
	}
	if got[0].Content[0].Text != "the summary of the first task" {
		t.Errorf("the first message = %q, want the summary", got[0].Content[0].Text)
	}
	if got[1].Content[0].Text != "the second task" {
		t.Errorf("the second message = %q, want the tail of the conversation", got[1].Content[0].Text)
	}
	if got[2].Content[0].Text != "the second answer" {
		t.Errorf("the third message = %q, want the tail of the conversation", got[2].Content[0].Text)
	}
}

func TestMessagesApplyTwoCompactions(t *testing.T) {
	transcript := transcriptWith(
		userEvent("the first task"),
		userEvent("the second task"),
		Event{Type: EventCompaction, Compaction: &CompactionInfo{
			Summary:  "the first summary",
			Replaced: 1,
			Kept:     1,
		}},
		assistantEvent("the second answer"),
		userEvent("the third task"),
		Event{Type: EventCompaction, Compaction: &CompactionInfo{
			Summary:  "the second summary",
			Replaced: 2,
			Kept:     1,
		}},
	)

	got := transcript.Messages()

	if len(got) != 2 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 2", len(got))
	}
	if got[0].Content[0].Text != "the second summary" {
		t.Errorf("the first message = %q, want the second summary", got[0].Content[0].Text)
	}
	if got[1].Content[0].Text != "the third task" {
		t.Errorf("the second message = %q, want the tail of the conversation", got[1].Content[0].Text)
	}
}

func TestUsageAddsUpTheCalls(t *testing.T) {
	transcript := transcriptWith(
		assistantEvent("one"),
		Event{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"two"},
			Usage:  &Usage{Input: 100, Output: 20},
		}},
		assistantEvent("three"),
	)

	got := transcript.Usage()

	if got.InputTokens != 100 {
		t.Errorf("the input tokens = %d, want 100", got.InputTokens)
	}
	if got.OutputTokens != 20 {
		t.Errorf("the output tokens = %d, want 20", got.OutputTokens)
	}
	if got := transcript.ContextTokens(); got != 100 {
		t.Errorf("the context = %d tokens, want the input size of the last call", got)
	}
}

// TestUsageKeepsTheCacheSplit checks that Transcript.Usage reconstructs the
// uncached share of every call and keeps the cache counters apart, so the
// returned usage follows the runtime provider.Usage convention.
func TestUsageKeepsTheCacheSplit(t *testing.T) {
	transcript := transcriptWith(
		Event{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"one"},
			// Stored total input 110 = 85 uncached + 20 cache read + 5 cache write.
			Usage: &Usage{Input: 110, Output: 11, CacheRead: 20, CacheCreation: 5},
		}},
		Event{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"two"},
			Usage:  &Usage{Input: 50, Output: 5},
		}},
	)

	got := transcript.Usage()
	if got.InputTokens != 135 || got.CacheReadTokens != 20 || got.CacheCreationTokens != 5 ||
		got.OutputTokens != 16 || got.TotalInputTokens() != 160 {
		t.Errorf("usage = %+v (total input %d), want uncached 135 cache read 20 creation 5 output 16 total input 160",
			got, got.TotalInputTokens())
	}
}

func TestContextTokensIsTheLastCall(t *testing.T) {
	transcript := transcriptWith(
		Event{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"one"},
			Usage:  &Usage{Input: 100, Output: 20},
		}},
		Event{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"two"},
			Usage:  &Usage{Input: 400, Output: 30},
		}},
	)

	if got := transcript.ContextTokens(); got != 400 {
		t.Errorf("the context = %d tokens, want 400", got)
	}
}

func TestContextTokensOfASessionThatNeverCalled(t *testing.T) {
	transcript := transcriptWith(userEvent("hello"))

	if got := transcript.ContextTokens(); got != 0 {
		t.Errorf("the context = %d tokens, want 0", got)
	}
}

func TestTodoCallsReturnsTheCallsOfTheTool(t *testing.T) {
	transcript := transcriptWith(
		userEvent("write the todo list"),
		toolCallEvent("call-1", "todo", map[string]any{"todos": []any{"first"}}),
		toolCallEvent("call-2", "write_file", map[string]any{"path": "out.txt"}),
		toolCallEvent("call-3", "todo", map[string]any{"todos": []any{"second"}}),
	)

	calls := transcript.TodoCalls("todo")
	if len(calls) != 2 {
		t.Fatalf("the transcript holds %d calls of the tool, want 2", len(calls))
	}
	if calls[0]["todos"] == nil || calls[1]["todos"] == nil {
		t.Fatalf("the calls are %v, want the arguments of the calls", calls)
	}
}

// TestInvokedSkillsReturnsTheNamesOfTheSkills checks that a resumed
// session knows which skills it lost the body of.
func TestInvokedSkillsReturnsTheNamesOfTheSkills(t *testing.T) {
	transcript := transcriptWith(
		userEvent("/review the parser"),
		Event{Type: EventSkillInvocation, Skill: &SkillInfo{Name: "review"}},
		assistantEvent("the diff is fine"),
		Event{Type: EventSkillInvocation, Skill: &SkillInfo{Name: "audit"}},
		Event{Type: EventSkillInvocation, Skill: &SkillInfo{Name: "review"}},
	)

	names := transcript.InvokedSkills()
	if len(names) != 2 {
		t.Fatalf("the transcript holds the skills %v, want two of them", names)
	}
	if names[0] != "review" || names[1] != "audit" {
		t.Fatalf("the transcript holds the skills %v, want [review audit]", names)
	}
}

// TestInvokedSkillsOfAFreshSession checks that a session that never
// invoked a skill lost nothing.
func TestInvokedSkillsOfAFreshSession(t *testing.T) {
	transcript := transcriptWith(userEvent("hello"), assistantEvent("hi"))

	if names := transcript.InvokedSkills(); len(names) != 0 {
		t.Fatalf("the transcript holds the skills %v, want none", names)
	}
}
