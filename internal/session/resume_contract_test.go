package session

import (
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestAResumedSessionDropsAToolCallWithoutItsResult checks the rule of the
// resume on a transcript that came from the disk.
//
// A session that died in the middle of a tool call leaves a call without
// its result. The model never saw it, and a conversation that carries it is
// a request the API rejects.
func TestAResumedSessionDropsAToolCallWithoutItsResult(t *testing.T) {
	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"write the file"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"I write it."}}},
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:    "call-1",
			Name:  "write_file",
			Input: map[string]any{"path": "out.txt"},
		}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	messages := transcript.Messages()
	if len(messages) != 2 {
		t.Fatalf("the resumed conversation holds %d messages, want 2", len(messages))
	}
	if messages[1].Role != provider.RoleAssistant {
		t.Errorf("the second message has the role %q, want %q", messages[1].Role, provider.RoleAssistant)
	}
	for _, block := range messages[1].Content {
		if block.Type == provider.BlockToolUse {
			t.Errorf("the tool call survived the resume: %+v", block)
		}
	}
}

// TestMessagesKeepTheToolCallThatHasItsResult checks that a complete
// exchange survives the resume.
//
// The rule drops the half exchanges, not the whole exchange.
func TestMessagesKeepTheToolCallThatHasItsResult(t *testing.T) {
	transcript := transcriptWith(
		userEvent("write the file"),
		toolCallEvent("call-1", "write_file", map[string]any{"path": "out.txt"}),
		toolResultEvent("call-1", "write_file", "wrote out.txt"),
	)

	messages := transcript.Messages()
	if len(messages) != 3 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 3", len(messages))
	}
	if messages[1].Content[0].Type != provider.BlockToolUse {
		t.Errorf("the block = %+v, want the tool call", messages[1].Content[0])
	}
	if messages[2].Content[0].Type != provider.BlockToolResult {
		t.Errorf("the block = %+v, want the tool result", messages[2].Content[0])
	}
}

// TestMessagesApplyACompactionThatKeepsNothing checks the compaction that
// keeps no message at all.
//
// The summary replaces the whole conversation, so the summary is the only
// message that is left.
func TestMessagesApplyACompactionThatKeepsNothing(t *testing.T) {
	transcript := transcriptWith(
		userEvent("the first task"),
		assistantEvent("the first answer"),
		Event{Type: EventCompaction, Compaction: &CompactionInfo{
			Summary:  "the summary of everything",
			Replaced: 2,
			Kept:     0,
		}},
	)

	messages := transcript.Messages()
	if len(messages) != 1 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 1", len(messages))
	}
	if messages[0].Content[0].Text != "the summary of everything" {
		t.Errorf("the message = %q, want the summary", messages[0].Content[0].Text)
	}
}

// TestMessagesApplyACompactionThatKeepsMoreThanItHas checks that a
// compaction that claims to keep more messages than the conversation holds
// keeps the whole conversation.
//
// The number of the kept messages is written by the session that compacted,
// and a number that is too large is a number that is wrong. The
// conversation is not lost over it.
func TestMessagesApplyACompactionThatKeepsMoreThanItHas(t *testing.T) {
	transcript := transcriptWith(
		userEvent("the first task"),
		assistantEvent("the first answer"),
		Event{Type: EventCompaction, Compaction: &CompactionInfo{
			Summary:  "the summary",
			Replaced: 2,
			Kept:     9,
		}},
	)

	messages := transcript.Messages()
	if len(messages) != 3 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 3", len(messages))
	}
	if messages[0].Content[0].Text != "the summary" {
		t.Errorf("the first message = %q, want the summary", messages[0].Content[0].Text)
	}
	if messages[2].Content[0].Text != "the first answer" {
		t.Errorf("the last message = %q, want the answer that was kept", messages[2].Content[0].Text)
	}
}

// TestMessagesApplyACompactionWithANegativeCount checks that a compaction
// that claims to keep a negative number of messages keeps none of them.
//
// A negative number is a number that is wrong, and the messages of the
// conversation are not lost over it.
func TestMessagesApplyACompactionWithANegativeCount(t *testing.T) {
	transcript := transcriptWith(
		userEvent("the first task"),
		Event{Type: EventCompaction, Compaction: &CompactionInfo{
			Summary:  "the summary",
			Replaced: 1,
			Kept:     -1,
		}},
	)

	messages := transcript.Messages()
	if len(messages) != 1 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 1", len(messages))
	}
	if messages[0].Content[0].Text != "the summary" {
		t.Errorf("the message = %q, want the summary", messages[0].Content[0].Text)
	}
}

// TestMessagesSkipTheEventsWithoutAPayload checks that an event that
// carries nothing is skipped.
//
// A transcript that was written by a version of the harness that knew
// another kind of event must still be readable.
func TestMessagesSkipTheEventsWithoutAPayload(t *testing.T) {
	transcript := transcriptWith(
		Event{Type: EventUserMessage},
		Event{Type: EventAssistantMessage},
		Event{Type: EventToolCall},
		Event{Type: EventToolResult},
		Event{Type: EventCompaction},
		userEvent("hello"),
	)

	messages := transcript.Messages()
	if len(messages) != 1 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 1", len(messages))
	}
	if messages[0].Content[0].Text != "hello" {
		t.Errorf("the message = %q, want the text of the user", messages[0].Content[0].Text)
	}
}

// TestMessagesSkipTheEmptyBlocks checks that a block without a text is not
// sent to the model.
//
// A block with no text is a block the model would read as an empty turn.
func TestMessagesSkipTheEmptyBlocks(t *testing.T) {
	transcript := transcriptWith(
		Event{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"", "hello", ""}}},
	)

	messages := transcript.Messages()
	if len(messages) != 1 {
		t.Fatalf("the rebuilt conversation holds %d messages, want 1", len(messages))
	}
	if len(messages[0].Content) != 1 {
		t.Fatalf("the message holds %d blocks, want 1", len(messages[0].Content))
	}
	if messages[0].Content[0].Text != "hello" {
		t.Errorf("the block = %q, want the text of the user", messages[0].Content[0].Text)
	}
}

// TestUsageAddsUpTheCallOfACompaction checks that the call of a
// compaction is paid for.
//
// The summary is a call of its own, and the session that was resumed has to
// know what it cost so far.
func TestUsageAddsUpTheCallOfACompaction(t *testing.T) {
	transcript := transcriptWith(
		Event{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"one"},
			Usage:  &Usage{Input: 100, Output: 20},
		}},
		Event{Type: EventCompaction, Compaction: &CompactionInfo{
			Summary: "the summary",
			Usage:   &Usage{Input: 50, Output: 5},
		}},
	)

	usage := transcript.Usage()
	if usage.InputTokens != 150 {
		t.Errorf("the input tokens = %d, want 150", usage.InputTokens)
	}
	if usage.OutputTokens != 25 {
		t.Errorf("the output tokens = %d, want 25", usage.OutputTokens)
	}
}

// TestTheLastSequenceOfAnEmptyTranscript checks that a transcript without
// events has no sequence.
//
// A session that continues an empty transcript numbers its first event 1.
func TestTheLastSequenceOfAnEmptyTranscript(t *testing.T) {
	transcript := transcriptWith()

	if got := transcript.LastSeq(); got != 0 {
		t.Errorf("LastSeq = %d, want 0", got)
	}
}

// TestTheLastSequenceOfATranscript checks that the sequence of the last
// event is the number the session continues from.
func TestTheLastSequenceOfATranscript(t *testing.T) {
	transcript := transcriptWith(
		Event{Type: EventUserMessage, Seq: 1},
		Event{Type: EventAssistantMessage, Seq: 2},
	)

	if got := transcript.LastSeq(); got != 2 {
		t.Errorf("LastSeq = %d, want 2", got)
	}
}
