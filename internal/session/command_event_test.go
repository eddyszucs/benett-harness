package session

import (
	"strings"
	"testing"
)

func TestCommandInvocationIsAConversationEvent(t *testing.T) {
	events := []Event{
		{Type: EventUserMessage, Seq: 1, Message: &MessageInfo{Blocks: []string{"/ship"}}},
		{Type: EventCommandInvocation, Seq: 2, Command: &CommandInfo{Name: "ship"}},
	}

	kept := LiveEvents(events)
	if len(kept) != 2 || kept[1].Type != EventCommandInvocation {
		t.Fatalf("LiveEvents dropped the command invocation: %+v", kept)
	}

	// A rewind that hides the turn hides the command invocation with it.
	events = append(events, Event{Type: EventRewind, Seq: 3, Rewind: &RewindInfo{TargetSeq: 0, Scope: ScopeConversation}})
	for _, ev := range LiveEvents(events) {
		if ev.Type == EventCommandInvocation {
			t.Fatal("the command invocation survived a rewind that hid its turn")
		}
	}
}

func TestExportRendersACommandInvocation(t *testing.T) {
	exported := &Export{
		Format:  ExportFormat,
		Version: exportVersion,
		Source:  ExportSource{ID: "session-1"},
		Events: []Event{
			{Type: EventCommandInvocation, Seq: 1, Command: &CommandInfo{Name: "ship"}},
		},
	}

	if md := exported.Markdown(); !strings.Contains(md, "Command invoked: ship") {
		t.Errorf("the export does not render the command invocation:\n%s", md)
	}
}
