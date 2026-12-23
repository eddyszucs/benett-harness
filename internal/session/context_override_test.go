package session

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestModelSwitchContextWindowJSON checks that the additive context_window
// field round-trips and that an event written before the field existed reads
// as 0 (no override).
func TestModelSwitchContextWindowJSON(t *testing.T) {
	t.Run("round-trips", func(t *testing.T) {
		ev := Event{
			Type: EventModelSwitch,
			Seq:  4,
			ModelSwitch: &ModelSwitchInfo{
				Model:         "anthropic/claude-sonnet-4-5",
				Effort:        "high",
				ContextWindow: 32_000,
			},
		}
		data, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if !strings.Contains(string(data), `"context_window":32000`) {
			t.Errorf("marshaled event = %s, want the context_window field", data)
		}

		var decoded Event
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if decoded.ModelSwitch == nil {
			t.Fatal("decoded ModelSwitch = nil, want the switch")
		}
		if decoded.ModelSwitch.ContextWindow != 32_000 {
			t.Errorf("ContextWindow = %d, want 32000", decoded.ModelSwitch.ContextWindow)
		}
		if decoded.ModelSwitch.Model != "anthropic/claude-sonnet-4-5" || decoded.ModelSwitch.Effort != "high" {
			t.Errorf("decoded switch = %+v, want model and effort preserved", decoded.ModelSwitch)
		}
	})

	t.Run("omitted when zero", func(t *testing.T) {
		data, err := json.Marshal(&ModelSwitchInfo{Model: "minimax/MiniMax-M3"})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if strings.Contains(string(data), "context_window") {
			t.Errorf("marshaled switch = %s, want no context_window field when zero", data)
		}
	})

	t.Run("event without field reads zero", func(t *testing.T) {
		raw := `{"type":"model_switch","time":"2026-11-22T15:30:00Z","seq":4,"model_switch":{"model":"minimax/MiniMax-M3","effort":"low"}}`
		var ev Event
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if ev.ModelSwitch == nil {
			t.Fatal("decoded ModelSwitch = nil, want the switch")
		}
		if ev.ModelSwitch.ContextWindow != 0 {
			t.Errorf("ContextWindow = %d, want 0 for a transcript written before the field", ev.ModelSwitch.ContextWindow)
		}
	})
}

// TestLastModelSwitchCarriesContextWindow checks that the last model_switch
// event of a transcript reports its context-window override, and that an
// event without one reports 0.
func TestLastModelSwitchCarriesContextWindow(t *testing.T) {
	t.Run("last switch carries the override", func(t *testing.T) {
		tr := &Transcript{Events: []Event{
			{Type: EventSessionStart, Seq: 1},
			{Type: EventModelSwitch, Seq: 2, ModelSwitch: &ModelSwitchInfo{
				Model: "minimax/MiniMax-M3", Effort: "low", ContextWindow: 16_000,
			}},
			{Type: EventModelSwitch, Seq: 3, ModelSwitch: &ModelSwitchInfo{
				Model: "anthropic/claude-sonnet-4-5", Effort: "high", ContextWindow: 32_000,
			}},
		}}
		got := tr.LastModelSwitch()
		if got == nil {
			t.Fatal("LastModelSwitch = nil, want the last switch")
		}
		if got.ContextWindow != 32_000 {
			t.Errorf("ContextWindow = %d, want 32000", got.ContextWindow)
		}
		if got.Model != "anthropic/claude-sonnet-4-5" || got.Effort != "high" {
			t.Errorf("LastModelSwitch = %+v, want the last switch", got)
		}
	})

	t.Run("event without override reads zero", func(t *testing.T) {
		tr := &Transcript{Events: []Event{
			{Type: EventSessionStart, Seq: 1},
			{Type: EventModelSwitch, Seq: 2, ModelSwitch: &ModelSwitchInfo{
				Model: "minimax/MiniMax-M3", Effort: "low",
			}},
		}}
		got := tr.LastModelSwitch()
		if got == nil {
			t.Fatal("LastModelSwitch = nil, want the switch")
		}
		if got.ContextWindow != 0 {
			t.Errorf("ContextWindow = %d, want 0 when the event carries no override", got.ContextWindow)
		}
	})
}
