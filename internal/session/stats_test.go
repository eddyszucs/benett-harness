package session

import (
	"path/filepath"
	"testing"
	"time"
)

// seedStatsSession writes a transcript with crafted event times and usage.
func seedStatsSession(t *testing.T, store *Store, id string, info SessionInfo, events []Event) {
	t.Helper()
	writer, err := store.Create(id, info)
	if err != nil {
		t.Fatalf("Create %s: %v", id, err)
	}
	for _, ev := range events {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record %s: %v", id, err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close %s: %v", id, err)
	}
}

func TestUsageTotals(t *testing.T) {
	store := NewStore(t.TempDir())
	dirA := filepath.Join(t.TempDir(), "project-a")
	dirB := filepath.Join(t.TempDir(), "project-b")
	dirC := t.TempDir()

	day20 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	day21 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.Local)

	assistant := func(at time.Time, u *Usage) Event {
		return Event{Type: EventAssistantMessage, Time: at, Message: &MessageInfo{Blocks: []string{"hi"}, Usage: u}}
	}

	seedStatsSession(t, store, "20261220-120000-a001",
		SessionInfo{Model: "fake/model-a", WorkDir: dirA},
		[]Event{
			// No model on the usage: falls back to the session model.
			assistant(day20, &Usage{Input: 100, Output: 10, CacheRead: 20, CacheCreation: 5}),
			{Type: EventCompaction, Time: day20, Compaction: &CompactionInfo{
				Summary: "s", Replaced: 1, Kept: 1,
				Usage: &Usage{Input: 50, Output: 5, Model: "fake/model-b"},
			}},
			assistant(day21, &Usage{Input: 40, Output: 4, Model: "fake/model-a"}),
			// Hidden by the rewind below.
			{Type: EventUserMessage, Time: day21, Message: &MessageInfo{Blocks: []string{"again"}}},
			assistant(day21, &Usage{Input: 999, Output: 99, Model: "fake/model-a"}),
			{Type: EventRewind, Time: day21, Rewind: &RewindInfo{TargetSeq: 5, Scope: ScopeBoth}},
			// A conversation event after the rewind makes the redo stale;
			// this call stays live.
			assistant(day21, &Usage{Input: 70, Output: 7, Model: "fake/model-a"}),
		})

	seedStatsSession(t, store, "20261221-120000-b002",
		SessionInfo{Model: "fake/model-a", WorkDir: dirB},
		[]Event{
			assistant(day21, &Usage{Input: 10, Output: 1}),
		})

	seedStatsSession(t, store, "20261221-120000-c003",
		SessionInfo{WorkDir: dirC},
		[]Event{
			assistant(day21, &Usage{Input: 7, Output: 2}),
		})

	t.Run("all time", func(t *testing.T) {
		models, days, total, err := store.UsageTotals(time.Time{}, "")
		if err != nil {
			t.Fatalf("UsageTotals: %v", err)
		}
		if len(models) != 3 {
			t.Fatalf("models = %+v, want 3", models)
		}
		a := models[0]
		if a.Model != "fake/model-a" || a.Input != 220 || a.Output != 22 || a.CacheRead != 20 || a.CacheCreation != 5 {
			t.Errorf("model-a = %+v, want input 220 output 22 cache 20/5", a)
		}
		b := models[1]
		if b.Model != "fake/model-b" || b.Input != 50 || b.Output != 5 {
			t.Errorf("model-b = %+v, want input 50 output 5", b)
		}
		unknown := models[2]
		if unknown.Model != "unknown" || unknown.Input != 7 || unknown.Output != 2 {
			t.Errorf("unknown = %+v, want input 7 output 2", unknown)
		}

		if len(days) != 2 {
			t.Fatalf("days = %+v, want 2", days)
		}
		if days[0].Day != "2026-12-20" || days[0].Input != 150 || days[0].Output != 15 {
			t.Errorf("day 20 = %+v, want 150/15", days[0])
		}
		if days[1].Day != "2026-12-21" || days[1].Input != 127 || days[1].Output != 14 {
			t.Errorf("day 21 = %+v, want 127/14", days[1])
		}
		if total.Input != 277 || total.Output != 29 || total.CacheRead != 20 || total.CacheCreation != 5 {
			t.Errorf("total = %+v, want input 277 output 29 cache 20/5", total)
		}
	})

	t.Run("since filter", func(t *testing.T) {
		models, _, total, err := store.UsageTotals(day21, "")
		if err != nil {
			t.Fatalf("UsageTotals: %v", err)
		}
		if len(models) != 2 {
			t.Fatalf("models = %+v, want model-a and unknown", models)
		}
		if models[0].Model != "fake/model-a" || models[0].Input != 120 || models[0].Output != 12 {
			t.Errorf("model-a = %+v, want input 120 output 12", models[0])
		}
		if total.Input != 127 || total.Output != 14 {
			t.Errorf("total = %+v, want 127/14", total)
		}
	})

	t.Run("project filter", func(t *testing.T) {
		models, _, total, err := store.UsageTotals(time.Time{}, dirA)
		if err != nil {
			t.Fatalf("UsageTotals: %v", err)
		}
		if len(models) != 2 {
			t.Fatalf("models = %+v, want model-a and model-b", models)
		}
		if models[0].Input != 210 || models[0].Output != 21 {
			t.Errorf("model-a = %+v, want input 210 output 21", models[0])
		}
		if total.Input != 260 || total.Output != 26 {
			t.Errorf("total = %+v, want 260/26", total)
		}
	})
}

func TestTranscriptUsageByModelFallsBackToTheModelInEffect(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	id := "20261221-120000-d004"
	writer, err := store.Create(id, SessionInfo{Model: "fake/model-a"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	events := []Event{
		{Type: EventAssistantMessage, Message: &MessageInfo{Usage: &Usage{Input: 100, Output: 10, CacheRead: 20}}},
		{Type: EventModelSwitch, ModelSwitch: &ModelSwitchInfo{Model: "fake/model-b"}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Usage: &Usage{Input: 50, Output: 5}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Usage: &Usage{Input: 10, Output: 1, Model: "fake/model-a"}}},
	}
	for _, ev := range events {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	byModel := transcript.UsageByModel()
	a := byModel["fake/model-a"]
	if a.TotalInputTokens() != 110 || a.OutputTokens != 11 || a.CacheReadTokens != 20 {
		t.Errorf("fake/model-a = %+v (total input %d), want total input 110 output 11 cache read 20",
			a, a.TotalInputTokens())
	}
	b := byModel["fake/model-b"]
	if b.TotalInputTokens() != 50 || b.OutputTokens != 5 {
		t.Errorf("fake/model-b = %+v (total input %d), want total input 50 output 5", b, b.TotalInputTokens())
	}
}
