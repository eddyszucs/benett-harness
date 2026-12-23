package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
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
