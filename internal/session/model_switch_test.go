package session

import (
	"strings"
	"testing"
)

func TestLastModelSwitch(t *testing.T) {
	base := []Event{
		{Type: EventSessionStart, Seq: 1},
		{Type: EventUserMessage, Seq: 2, Message: &MessageInfo{Blocks: []string{"hi"}}},
		{Type: EventAssistantMessage, Seq: 3, Message: &MessageInfo{Blocks: []string{"hello"}}},
	}

	t.Run("no switch", func(t *testing.T) {
		tr := &Transcript{Events: base}
		if got := tr.LastModelSwitch(); got != nil {
			t.Errorf("LastModelSwitch = %+v, want nil", got)
		}
	})

	t.Run("last switch wins", func(t *testing.T) {
		events := append(append([]Event(nil), base...),
			Event{Type: EventModelSwitch, Seq: 4, ModelSwitch: &ModelSwitchInfo{Model: "minimax/MiniMax-M3", Effort: "low"}},
			Event{Type: EventModelSwitch, Seq: 5, ModelSwitch: &ModelSwitchInfo{Model: "anthropic/claude-sonnet-4-5", Effort: "high"}},
		)
		tr := &Transcript{Events: events}
		got := tr.LastModelSwitch()
		if got == nil {
			t.Fatal("LastModelSwitch = nil, want the last switch")
		}
		if got.Model != "anthropic/claude-sonnet-4-5" || got.Effort != "high" {
			t.Errorf("LastModelSwitch = %+v, want the last switch", got)
		}
	})

	t.Run("survives the live fold", func(t *testing.T) {
		events := append(append([]Event(nil), base...),
			Event{Type: EventModelSwitch, Seq: 4, ModelSwitch: &ModelSwitchInfo{Model: "minimax/MiniMax-M3"}},
			Event{Type: EventRewind, Seq: 5, Rewind: &RewindInfo{TargetSeq: 2, Scope: ScopeConversation}},
		)
		tr := &Transcript{Events: events}
		got := tr.LastModelSwitch()
		if got == nil || got.Model != "minimax/MiniMax-M3" {
			t.Errorf("LastModelSwitch after rewind = %+v, want the switch kept", got)
		}
	})
}

func TestModelSwitchDoesNotChangeTheConversation(t *testing.T) {
	events := []Event{
		{Type: EventUserMessage, Seq: 1, Message: &MessageInfo{Blocks: []string{"hi"}}},
		{Type: EventAssistantMessage, Seq: 2, Message: &MessageInfo{Blocks: []string{"hello"}}},
		{Type: EventModelSwitch, Seq: 3, ModelSwitch: &ModelSwitchInfo{Model: "anthropic/claude-sonnet-4-5", Effort: "medium"}},
		{Type: EventUserMessage, Seq: 4, Message: &MessageInfo{Blocks: []string{"next"}}},
	}
	withSwitch := (&Transcript{Events: events}).Messages()
	without := (&Transcript{Events: []Event{events[0], events[1], events[3]}}).Messages()
	if len(withSwitch) != len(without) {
		t.Fatalf("messages with a switch = %d, without = %d", len(withSwitch), len(without))
	}
	for i := range withSwitch {
		if withSwitch[i].Text() != without[i].Text() {
			t.Errorf("message %d = %q, want %q", i, withSwitch[i].Text(), without[i].Text())
		}
	}
}

func TestModelSwitchIsExportedAndRedacted(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	writer, err := store.Create("20261122-153000-a3f1", SessionInfo{Model: "minimax/MiniMax-M3.1-Flash"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := writer.Record(Event{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hi"}}}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Record(Event{
		Type:        EventModelSwitch,
		ModelSwitch: &ModelSwitchInfo{Model: "anthropic/claude-sonnet-4-5", Effort: "high"},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	exported, err := store.Export("20261122-153000-a3f1", ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	found := false
	for _, ev := range exported.Events {
		if ev.Type == EventModelSwitch && ev.ModelSwitch != nil {
			found = true
			if ev.ModelSwitch.Model != "anthropic/claude-sonnet-4-5" || ev.ModelSwitch.Effort != "high" {
				t.Errorf("exported switch = %+v", ev.ModelSwitch)
			}
		}
	}
	if !found {
		t.Error("the export did not keep the model_switch event")
	}
	if md := exported.Markdown(); !strings.Contains(md, "Model switch") {
		t.Errorf("the markdown export does not mention the switch:\n%s", md)
	}

	// A key-shaped value is redacted like every other text of a transcript.
	key := "sk-proj-" + strings.Repeat("A", 24)
	ev := Event{Type: EventModelSwitch, ModelSwitch: &ModelSwitchInfo{Model: key}}
	redactEvent(&ev)
	if strings.Contains(ev.ModelSwitch.Model, key) {
		t.Errorf("the switch was not redacted: %q", ev.ModelSwitch.Model)
	}
}
