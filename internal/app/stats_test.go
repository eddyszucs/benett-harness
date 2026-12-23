package app

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/session"
)

func TestRunStatsTextAndJSON(t *testing.T) {
	home, work := appTestEnv(t)
	other := t.TempDir()

	store := session.NewStore(filepath.Join(home, ".benett", "sessions"))
	now := time.Now()
	write := func(id string, info session.SessionInfo, events []session.Event) {
		t.Helper()
		writer, err := store.Create(id, info)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		for _, ev := range events {
			if err := writer.Record(ev); err != nil {
				t.Fatalf("Record: %v", err)
			}
		}
		if err := writer.Close("completed"); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}

	write("20261220-120000-a001",
		session.SessionInfo{Model: "anthropic/claude-sonnet-4-5", WorkDir: work},
		[]session.Event{
			{Type: session.EventAssistantMessage, Time: now.Add(-48 * time.Hour), Message: &session.MessageInfo{
				Usage: &session.Usage{Input: 100, Output: 10, Model: "anthropic/claude-sonnet-4-5"},
			}},
			// Snapshot: gemini/gemma-4-26b-a4b-it carries no price fields.
			{Type: session.EventAssistantMessage, Time: now.Add(-48 * time.Hour), Message: &session.MessageInfo{
				Usage: &session.Usage{Input: 50, Output: 5, Model: "gemini/gemma-4-26b-a4b-it"},
			}},
			// Older than thirty days.
			{Type: session.EventAssistantMessage, Time: now.Add(-40 * 24 * time.Hour), Message: &session.MessageInfo{
				Usage: &session.Usage{Input: 1000, Output: 100, Model: "anthropic/claude-sonnet-4-5"},
			}},
		})
	write("20261220-120000-b002",
		session.SessionInfo{Model: "anthropic/claude-sonnet-4-5", WorkDir: other},
		[]session.Event{
			{Type: session.EventAssistantMessage, Time: now.Add(-48 * time.Hour), Message: &session.MessageInfo{
				Usage: &session.Usage{Input: 1000, Output: 100, Model: "anthropic/claude-sonnet-4-5"},
			}},
		})

	t.Run("text", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunStats(&out, work, 30, false, false); err != nil {
			t.Fatalf("RunStats: %v", err)
		}
		text := out.String()
		for _, want := range []string{
			"benett stats — last 30 days",
			"MODEL", "IN", "OUT", "EST",
			"anthropic/claude-sonnet-4-5",
			"gemini/gemma-4-26b-a4b-it",
			"unpriced",
			"(+ unpriced: gemini/gemma-4-26b-a4b-it)",
			"total: 1150 in · 115 out",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("stats text does not contain %q:\n%s", want, text)
			}
		}
	})

	t.Run("all time", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunStats(&out, work, 0, false, false); err != nil {
			t.Fatalf("RunStats: %v", err)
		}
		text := out.String()
		if !strings.Contains(text, "benett stats — all time") {
			t.Errorf("stats header is not all time:\n%s", text)
		}
		if !strings.Contains(text, "total: 2150 in · 215 out") {
			t.Errorf("all-time total is wrong:\n%s", text)
		}
	})

	t.Run("project filter shows only the basename", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunStats(&out, work, 30, false, true); err != nil {
			t.Fatalf("RunStats: %v", err)
		}
		text := out.String()
		if !strings.Contains(text, "project: "+filepath.Base(work)) {
			t.Errorf("stats header does not name the project basename:\n%s", text)
		}
		if strings.Contains(text, work) {
			t.Errorf("stats text leaks the full working directory:\n%s", text)
		}
		if !strings.Contains(text, "total: 150 in · 15 out") {
			t.Errorf("project total included another project's session:\n%s", text)
		}
	})

	t.Run("json", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunStats(&out, work, 30, true, false); err != nil {
			t.Fatalf("RunStats: %v", err)
		}
		var report struct {
			Days   int `json:"days"`
			Models []struct {
				Model               string   `json:"model"`
				InputTokens         int      `json:"input_tokens"`
				OutputTokens        int      `json:"output_tokens"`
				CacheReadTokens     int      `json:"cache_read_tokens"`
				CacheCreationTokens int      `json:"cache_creation_tokens"`
				CostUSD             *float64 `json:"cost_usd"`
			} `json:"models"`
			Total struct {
				InputTokens  int      `json:"input_tokens"`
				OutputTokens int      `json:"output_tokens"`
				CostUSD      *float64 `json:"cost_usd"`
			} `json:"total"`
			UnpricedModels []string `json:"unpriced_models"`
		}
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatalf("stats JSON does not parse: %v\n%s", err, out.String())
		}
		if report.Days != 30 {
			t.Errorf("days = %d, want 30", report.Days)
		}
		if len(report.Models) != 2 {
			t.Fatalf("models = %+v, want 2", report.Models)
		}
		if report.Models[0].Model != "anthropic/claude-sonnet-4-5" || report.Models[0].CostUSD == nil {
			t.Errorf("the priced model row is wrong: %+v", report.Models[0])
		}
		if report.Models[1].Model != "gemini/gemma-4-26b-a4b-it" || report.Models[1].CostUSD != nil {
			t.Errorf("the unpriced model row must have a null cost: %+v", report.Models[1])
		}
		if len(report.UnpricedModels) != 1 || report.UnpricedModels[0] != "gemini/gemma-4-26b-a4b-it" {
			t.Errorf("unpriced_models = %v, want gemini/gemma-4-26b-a4b-it", report.UnpricedModels)
		}
		if report.Total.CostUSD != nil {
			t.Errorf("the total cost is not null although a model is unpriced: %v", *report.Total.CostUSD)
		}
		if report.Total.InputTokens != 1150 || report.Total.OutputTokens != 115 {
			t.Errorf("total = %+v, want 1150/115", report.Total)
		}
	})
}
