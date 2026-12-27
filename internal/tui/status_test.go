package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// The status bar shows a measurement of the context, not the window of the
// configuration: the number comes from the provider.
func TestStatusBarShowsTheMeasuredContext(t *testing.T) {
	m := newTestModel(t)
	m.contextWindow = 1000000

	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 45000, OutputTokens: 1200}})

	line := m.statusLine(120)

	if !strings.Contains(line, "4% ctx") {
		t.Errorf("the status bar is %q, want the measured context", line)
	}
	if !strings.Contains(line, "46.2k tok") {
		t.Errorf("the status bar is %q, want the token total", line)
	}
}

func TestStatusBarShowsTheSpendOfTheSession(t *testing.T) {
	m := newTestModel(t)
	m.contextWindow = 1000000

	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 45000, OutputTokens: 1200}})
	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 46000, OutputTokens: 800}})

	line := m.statusLine(120)

	// The spend of the session is the sum of the calls, not the last
	// one.
	if !strings.Contains(line, "93k tok") {
		t.Errorf("the status bar is %q, want the spend of the session", line)
	}
}

func TestStatusBarStartsFromTheSpendOfAResumedSession(t *testing.T) {
	// A resumed session starts with what the previous part of it cost.
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{
		Loop:          loop,
		Model:         "stub/model",
		ContextWindow: 1000000,
		Usage:         provider.Usage{InputTokens: 500000, OutputTokens: 20000},
	})

	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 1000, OutputTokens: 100}})

	line := m.statusLine(120)

	if !strings.Contains(line, "521.1k tok") {
		t.Errorf("the status bar is %q, want the spend of the session and of the resumed part", line)
	}
}

// TestStatusBarKeepsAGapBeforeTheHint pins the minimum gap between the
// left segments and the right-aligned hint: the hint never sits one space
// from a segment. When the line would collide, the left segments are
// dropped per their ranks instead of the gap collapsing.
func TestStatusBarKeepsAGapBeforeTheHint(t *testing.T) {
	hints := []string{
		"Ctrl+O tools · Ctrl+P plan · /factory · /help",
		"Ctrl+O tools · /help",
		"/help",
	}
	for width := 60; width <= 140; width++ {
		t.Run(fmt.Sprintf("width %d", width), func(t *testing.T) {
			m := newTestModel(t)
			m.model = "minimax/MiniMax-M3.1-Flash"
			m.branch = "feat/grid-query"
			m.workDir = ""
			m.contextWindow = 1_000_000
			m.contextTokens = 918_000
			m.usage.InputTokens = 91_800
			m.usage.CacheReadTokens = 80_000
			m.sessionCostFn = func() (float64, bool) { return 0.0042, true }
			m.modeFn = func() string { return "bypass" }

			line := m.statusLine(width)
			if got := lipgloss.Width(line); got > width {
				t.Fatalf("the status bar is %d columns wide, want at most %d", got, width)
			}
			plain := stripControlSequences(line)
			hint := ""
			for _, candidate := range hints {
				if strings.HasSuffix(plain, candidate) {
					hint = candidate
					break
				}
			}
			if hint == "" {
				return
			}
			start := len(plain) - len(hint)
			gap := 0
			for i := start - 1; i >= 0 && plain[i] == ' '; i-- {
				gap++
			}
			if gap < 2 {
				t.Errorf("the status bar %q has %d spaces before the hint, want at least 2", plain, gap)
			}
		})
	}
}

func TestStatusBarShowsTheSessionID(t *testing.T) {
	m := newTestModel(t)
	m.sessionID = "20261122-153000-a3f1"

	line := m.statusLine(120)

	if !strings.Contains(line, "20261122-153000-a3f1") {
		t.Errorf("the status bar is %q, want the id of the session", line)
	}
}

func TestTheStatusBarDropsTheLeastImportantPartsFirst(t *testing.T) {
	m := newTestModel(t)
	m.contextWindow = 1000000
	m.sessionID = "20261122-153000-a3f1"
	m.branch = "feat/benett-phase-3"
	m.model = "minimax/MiniMax-M3.1-Flash"

	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 45000, OutputTokens: 1200}})

	// A narrow terminal keeps the branch and drops the tokens and the
	// hint: the hint degrades away and the tokens go before the branch.
	line := m.statusLine(60)

	if !strings.Contains(line, "feat/benett-phase-3") {
		t.Errorf("the status bar is %q, want the branch to survive at 60 columns", line)
	}
	if strings.Contains(line, "/help") {
		t.Errorf("the status bar is %q, want the hint to drop before the branch", line)
	}
	if strings.Contains(line, " tok") {
		t.Errorf("the status bar is %q, want the tokens to drop before the branch", line)
	}
}

func TestStatusBarShowsPercentTokensAndRightAlignedHint(t *testing.T) {
	m := newTestModel(t)
	m.contextWindow = 1000000
	m.contextTokens = 420000
	m.usage.InputTokens = 12000
	m.usage.OutputTokens = 400

	line := m.statusLine(120)
	for _, want := range []string{"42% ctx", "12.4k tok", "/help"} {
		if !strings.Contains(line, want) {
			t.Errorf("the status bar is %q, want %q", line, want)
		}
	}
	if !strings.HasSuffix(line, "/help") {
		t.Errorf("the status bar is %q, want the hint right-aligned", line)
	}
	if got := lipgloss.Width(line); got != 120 {
		t.Errorf("the status bar is %d columns wide, want the full 120", got)
	}
}

func TestStatusBarShowsUnmeasuredContextAsQuestionMark(t *testing.T) {
	m := newTestModel(t)
	m.contextWindow = 1000000
	m.contextUnmeasured = true

	if line := m.statusLine(120); !strings.Contains(line, "?% ctx") {
		t.Errorf("the status bar is %q, want ?%% ctx", line)
	}
}

func TestStatusBarShowsTheActiveProfileOnlyWhenSet(t *testing.T) {
	m := newTestModel(t)

	if line := m.statusLine(120); strings.Contains(line, "profile ") {
		t.Errorf("the status bar shows a profile when none is selected: %q", line)
	}

	m.profile = "careful-review"
	if line := m.statusLine(120); !strings.Contains(line, "profile careful-review") {
		t.Errorf("the status bar = %q, want it to show the active profile", line)
	}
}

func TestTheCompactionIsShownAsANote(t *testing.T) {
	m := newTestModel(t)

	m.Update(compactedMsg{replaced: 14, kept: 6})

	view := m.View()
	if !strings.Contains(view, "compacted") {
		t.Errorf("the view does not say that the context was compacted:\n%s", view)
	}
}
