package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestStatusBarShowsCostWhenPriced(t *testing.T) {
	m := newTestModel(t)
	m.contextWindow = 1000000
	m.sessionCostFn = func() (float64, bool) { return 0.0042, true }

	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 45000, OutputTokens: 1200}})

	line := m.statusLine(160)
	if !strings.Contains(line, "$0.0042") {
		t.Errorf("the status bar is %q, want it to show the session cost", line)
	}
	tokensAt := strings.Index(line, "46.2k tok")
	if tokensAt < 0 {
		t.Errorf("the status bar is %q, want the token total", line)
	}
	if tokensAt > strings.Index(line, "$0.0042") {
		t.Errorf("the status bar is %q, want the cost after the tokens", line)
	}
}

func TestStatusBarHidesCostWhenUnpricedOrWithoutTokens(t *testing.T) {
	t.Run("unpriced", func(t *testing.T) {
		m := newTestModel(t)
		m.sessionCostFn = func() (float64, bool) { return 0, false }
		m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 1000, OutputTokens: 10}})
		if line := m.statusLine(160); strings.Contains(line, "$") {
			t.Errorf("the status bar shows a cost although the session is unpriced: %q", line)
		}
	})

	t.Run("no tokens", func(t *testing.T) {
		m := newTestModel(t)
		m.sessionCostFn = func() (float64, bool) { return 1.5, true }
		if line := m.statusLine(160); strings.Contains(line, "$") {
			t.Errorf("the status bar shows a cost without token usage: %q", line)
		}
	})

	t.Run("no cost function", func(t *testing.T) {
		m := newTestModel(t)
		m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 1000, OutputTokens: 10}})
		if line := m.statusLine(160); strings.Contains(line, "$") {
			t.Errorf("the status bar shows a cost without a cost function: %q", line)
		}
	})
}

func TestUsageModalRendersRowsTotalsAndUnpriced(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.contextWindow = 1000000
	m.contextTokens = 45000
	m.sessionUsageFn = func() []ModelUsageView {
		return []ModelUsageView{
			{Model: "anthropic/claude-sonnet-4-5", Input: 1000, Output: 100, CacheRead: 400, CacheCreation: 0, CostUSD: 0.0045, Priced: true},
			{Model: "minimax/MiniMax-M3", Input: 500, Output: 50, Priced: false},
		}
	}

	sendPrompt(t, m, "/usage")
	if m.usageModal == nil {
		t.Fatal("the usage modal did not open")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt holds %q after opening the modal", got)
	}

	box := strings.Join(m.usageBox(120), "\n")
	for _, want := range []string{
		"Usage",
		"anthropic/claude-sonnet-4-5",
		"in 1000",
		"out 100",
		"cache r/w 400/0",
		"hit 40%",
		"$0.0045",
		"minimax/MiniMax-M3",
		"unpriced",
		"total tokens: 1500 in / 150 out",
		"total est cost: $0.0045 (+ unpriced: minimax/MiniMax-M3)",
		"context: 45k/1M (4%)",
		"[esc]",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the usage modal does not show %q:\n%s", want, box)
		}
	}

	view := m.View()
	if !strings.Contains(view, "total tokens:") {
		t.Errorf("the screen does not draw the usage modal:\n%s", view)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.usageModal != nil {
		t.Error("escape did not close the usage modal")
	}
}

func TestUsageModalHitRatioOnlyWithCacheRead(t *testing.T) {
	tests := []struct {
		name      string
		row       ModelUsageView
		wantHit   string
		wantNoHit bool
	}{
		{
			name:    "a cache read shows the hit ratio of the total input",
			row:     ModelUsageView{Model: "m", Input: 1000, Output: 10, CacheRead: 250, CacheCreation: 100, CostUSD: 0.01, Priced: true},
			wantHit: "hit 25%",
		},
		{
			name:      "cache creation alone shows no hit ratio",
			row:       ModelUsageView{Model: "m", Input: 1000, Output: 10, CacheCreation: 100, CostUSD: 0.01, Priced: true},
			wantNoHit: true,
		},
		{
			name:      "a cache read without input shows no hit ratio",
			row:       ModelUsageView{Model: "m", Input: 0, Output: 10, CacheRead: 500, CostUSD: 0.01, Priced: true},
			wantNoHit: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			m.sessionUsageFn = func() []ModelUsageView { return []ModelUsageView{tt.row} }
			sendPrompt(t, m, "/usage")
			if m.usageModal == nil {
				t.Fatal("the usage modal did not open")
			}
			box := strings.Join(m.usageBox(120), "\n")
			if !strings.Contains(box, "cache r/w ") {
				t.Errorf("the row does not keep the cache r/w text:\n%s", box)
			}
			if tt.wantHit != "" && !strings.Contains(box, tt.wantHit) {
				t.Errorf("the row does not show %q:\n%s", tt.wantHit, box)
			}
			if tt.wantNoHit && strings.Contains(box, "hit ") {
				t.Errorf("the row shows a hit ratio when it should not:\n%s", box)
			}
		})
	}
}

// TestStatusBarShowsCacheFromResumedUsage checks that a resumed session
// seeded with the split provider.Usage aggregate shows the whole input as
// tokens and its cache share as the hit ratio.
func TestStatusBarShowsCacheFromResumedUsage(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{
		Loop:          loop,
		Model:         "stub/model",
		ContextWindow: 1000000,
		Usage:         provider.Usage{InputTokens: 100, OutputTokens: 10, CacheReadTokens: 900},
	})

	line := m.statusLine(160)
	if !strings.Contains(line, "1k tok") {
		t.Errorf("the status bar is %q, want the whole input and output (1010 tokens) in the token count", line)
	}
	if !strings.Contains(line, "cache 90%") {
		t.Errorf("the status bar is %q, want cache 90%% from the resumed cache usage", line)
	}
}

func TestStatusBarShowsCacheHitOnlyWithCacheTokens(t *testing.T) {
	t.Run("no cache tokens hides the segment", func(t *testing.T) {
		m := newTestModel(t)
		m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 1000, OutputTokens: 100}})
		if line := m.statusLine(160); strings.Contains(line, "cache ") {
			t.Errorf("the status bar shows a cache segment without cache tokens: %q", line)
		}
	})

	t.Run("cache reads accumulate into the hit ratio", func(t *testing.T) {
		m := newTestModel(t)
		m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 100, OutputTokens: 10, CacheReadTokens: 900}})
		// Total input 1000 (100 uncached + 900 read), so 90% came from the cache.
		if line := m.statusLine(160); !strings.Contains(line, "cache 90%") {
			t.Errorf("the status bar is %q, want cache 90%%", line)
		}
		m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 50, OutputTokens: 5, CacheReadTokens: 950}})
		// Total input 2000, cache read 1850, so 92% came from the cache.
		if line := m.statusLine(160); !strings.Contains(line, "cache 92%") {
			t.Errorf("the status bar is %q, want the accumulated cache 92%%", line)
		}
	})

	t.Run("cache creation only shows zero percent", func(t *testing.T) {
		m := newTestModel(t)
		m.Update(tokenUsageMsg{usage: provider.Usage{OutputTokens: 10, CacheCreationTokens: 200}})
		if line := m.statusLine(160); !strings.Contains(line, "cache 0%") {
			t.Errorf("the status bar is %q, want cache 0%%", line)
		}
	})
}

func TestUsageAliasesOpenTheSameModal(t *testing.T) {
	for _, command := range []string{"/cost", "/stats"} {
		t.Run(command, func(t *testing.T) {
			m := newTestModel(t)
			m.sessionUsageFn = func() []ModelUsageView { return nil }
			sendPrompt(t, m, command)
			if m.usageModal == nil {
				t.Fatalf("%s did not open the usage modal", command)
			}
		})
	}
}

func TestUsageModalIsAllowedWhileRunning(t *testing.T) {
	m := newTestModel(t)
	m.sessionUsageFn = func() []ModelUsageView { return nil }
	m.running = true

	sendPrompt(t, m, "/usage")
	if m.usageModal == nil {
		t.Fatal("the usage modal did not open while a request is running")
	}
	if !m.running {
		t.Error("opening the usage modal changed the running flag")
	}
}
