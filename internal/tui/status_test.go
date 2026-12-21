package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// The status bar shows a measurement of the context, not the window of the
// configuration: the number comes from the provider.
func TestStatusBarShowsTheMeasuredContext(t *testing.T) {
	m := newTestModel(t)
	m.opts.ContextWindow = 1000000

	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 45000, OutputTokens: 1200}})

	line := m.statusLine(120)

	if !strings.Contains(line, "ctx 45k/1M") {
		t.Errorf("the status bar is %q, want the measured context", line)
	}
}

func TestStatusBarShowsTheSpendOfTheSession(t *testing.T) {
	m := newTestModel(t)
	m.opts.ContextWindow = 1000000

	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 45000, OutputTokens: 1200}})
	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 46000, OutputTokens: 800}})

	line := m.statusLine(120)

	// The spend of the session is the sum of the calls, not the last
	// one.
	if !strings.Contains(line, "tokens 91k/2k") {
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

	if !strings.Contains(line, "tokens 501k/20k") {
		t.Errorf("the status bar is %q, want the spend of the session and of the resumed part", line)
	}
}

func TestStatusBarShowsTheSessionID(t *testing.T) {
	m := newTestModel(t)
	m.opts.SessionID = "20261122-153000-a3f1"

	line := m.statusLine(120)

	if !strings.Contains(line, "20261122-153000-a3f1") {
		t.Errorf("the status bar is %q, want the id of the session", line)
	}
}

func TestTheStatusBarDropsTheLeastImportantPartsFirst(t *testing.T) {
	m := newTestModel(t)
	m.opts.ContextWindow = 1000000
	m.opts.SessionID = "20261122-153000-a3f1"
	m.opts.Branch = "feat/benett-phase-3"
	m.opts.Model = "minimax/MiniMax-M3.1-Flash"

	m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 45000, OutputTokens: 1200}})

	// A narrow terminal keeps the hint and the measurement, and drops
	// the branch and the id.
	line := m.statusLine(60)

	if !strings.Contains(line, "? help") {
		t.Errorf("the status bar is %q, want the hint to survive", line)
	}
	if strings.Contains(line, "feat/benett-phase-3") {
		t.Errorf("the status bar is %q, want the branch to be dropped before the measurement", line)
	}
}

func TestStatusBarShowsTheActiveProfileOnlyWhenSet(t *testing.T) {
	m := newTestModel(t)

	if line := m.statusLine(120); strings.Contains(line, "profile ") {
		t.Errorf("the status bar shows a profile when none is selected: %q", line)
	}

	m.opts.Profile = "careful-review"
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
