package app

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
)

func TestResumedSessionSeedsUsageByModel(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
	  "model": "minimax/MiniMax-M3.1-Flash",
	  "providers": {
	    "minimax": {
	      "models": {
	        "MiniMax-M3.1-Flash": {"price_input_per_mtok": 1, "price_output_per_mtok": 5},
	        "MiniMax-M3": {"price_input_per_mtok": 2, "price_output_per_mtok": 10}
	      }
	    }
	  }
	}`)

	store := session.NewStore(filepath.Join(home, config.DirName, "sessions"))
	id := "20261221-120000-e001"
	writer, err := store.Create(id, session.SessionInfo{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	events := []session.Event{
		// A model-less historical call falls back to the session model.
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{
			Blocks: []string{"one"},
			Usage:  &session.Usage{Input: 100, Output: 10, CacheRead: 20},
		}},
		{Type: session.EventModelSwitch, ModelSwitch: &session.ModelSwitchInfo{Model: "minimax/MiniMax-M3"}},
		// A model-less call after the switch falls back to the switched model.
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{
			Blocks: []string{"two"},
			Usage:  &session.Usage{Input: 50, Output: 5},
		}},
		// A recorded model wins over the fallback.
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{
			Blocks: []string{"three"},
			Usage:  &session.Usage{Input: 10, Output: 1, Model: "minimax/MiniMax-M3.1-Flash"},
		}},
	}
	for _, ev := range events {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	resume := id
	sess, err := Build(Options{Version: "test", WorkDir: work, Resume: &resume})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	byModel := sess.Loop.UsageByModel()
	flash := byModel["minimax/MiniMax-M3.1-Flash"]
	if flash.TotalInputTokens() != 110 || flash.OutputTokens != 11 || flash.CacheReadTokens != 20 {
		t.Errorf("flash = %+v (total input %d), want total input 110 output 11 cache read 20",
			flash, flash.TotalInputTokens())
	}
	m3 := byModel["minimax/MiniMax-M3"]
	if m3.TotalInputTokens() != 50 || m3.OutputTokens != 5 {
		t.Errorf("m3 = %+v (total input %d), want total input 50 output 5", m3, m3.TotalInputTokens())
	}

	// The aggregate follows the provider.Usage convention: uncached input
	// and the cache counters kept apart (the transcript stored totals).
	total := sess.Loop.Usage()
	if total.InputTokens != 140 || total.CacheReadTokens != 20 || total.OutputTokens != 16 || total.TotalInputTokens() != 160 {
		t.Errorf("Loop.Usage = %+v (total input %d), want uncached 140 cache read 20 output 16 total input 160",
			total, total.TotalInputTokens())
	}

	wantCost := (110*1+11*5)/1_000_000.0 + (50*2+5*10)/1_000_000.0
	cost, priced := sess.Cost()
	if !priced {
		t.Fatal("Cost is unpriced although both models declare prices")
	}
	if math.Abs(cost-wantCost) > 1e-12 {
		t.Errorf("Cost = %v, want %v", cost, wantCost)
	}

	rows := sess.SessionUsage()
	if len(rows) != 2 {
		t.Fatalf("SessionUsage = %+v, want 2 rows", rows)
	}
	if rows[0].Model != "minimax/MiniMax-M3" || rows[1].Model != "minimax/MiniMax-M3.1-Flash" {
		t.Errorf("rows are not sorted by model: %+v", rows)
	}
}
