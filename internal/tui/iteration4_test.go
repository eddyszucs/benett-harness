package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// TestStatusBarKeepsTheBranchOverHintsAndTokens pins the drop order of the
// tail of the status bar: the hints degrade and drop first, then the
// tokens, and the branch goes only after them. The context, mode and model
// stay to the end.
func TestStatusBarKeepsTheBranchOverHintsAndTokens(t *testing.T) {
	const (
		medium = "Ctrl+O tools · /help"
	)
	setup := func(t *testing.T) *model {
		t.Helper()
		m := newTestModel(t)
		m.model = "minimax/MiniMax-M3.1-Flash"
		m.workDir = ""
		m.branch = "feat/benett-phase-8"
		m.contextWindow = 1_000_000
		m.contextTokens = 10_000
		m.usage.InputTokens = 91_800
		m.modeFn = func() string { return "acceptEdits" }
		return m
	}

	t.Run("120 columns keeps the branch and the tokens with the medium hint", func(t *testing.T) {
		m := setup(t)
		line := m.statusLine(120)
		plain := stripControlSequences(line)
		for _, want := range []string{"minimax/MiniMax-M3.1-Flash", "1% ctx", "feat/benett-phase-8", "91.8k tok", "acceptEdits"} {
			if !strings.Contains(plain, want) {
				t.Errorf("the status bar %q does not contain %q", plain, want)
			}
		}
		if !strings.HasSuffix(plain, medium) {
			t.Errorf("the status bar %q does not end with the medium hint %q", plain, medium)
		}
		if strings.Contains(plain, "/factory") {
			t.Errorf("the status bar %q keeps the full hint that does not fit", plain)
		}
		if got := lipgloss.Width(line); got > 120 {
			t.Errorf("the status bar is %d columns wide, want at most 120", got)
		}
	})

	t.Run("100 columns keeps the branch", func(t *testing.T) {
		m := setup(t)
		plain := stripControlSequences(m.statusLine(100))
		if !strings.Contains(plain, "feat/benett-phase-8") {
			t.Errorf("the status bar %q dropped the branch at 100 columns", plain)
		}
		if !strings.Contains(plain, "91.8k tok") {
			t.Errorf("the status bar %q dropped the tokens at 100 columns", plain)
		}
		if !strings.HasSuffix(plain, "/help") {
			t.Errorf("the status bar %q did not degrade the hint to /help", plain)
		}
	})

	t.Run("80 columns keeps the branch and drops the tokens first", func(t *testing.T) {
		m := setup(t)
		plain := stripControlSequences(m.statusLine(80))
		if !strings.Contains(plain, "feat/benett-phase-8") {
			t.Errorf("the status bar %q dropped the branch at 80 columns", plain)
		}
		if strings.Contains(plain, " tok") {
			t.Errorf("the status bar %q kept the tokens that should drop before the branch", plain)
		}
		if strings.Contains(plain, "/hel") && !strings.Contains(plain, "/help") {
			t.Errorf("the status bar %q cuts the hint mid-word", plain)
		}
		if got := lipgloss.Width(m.statusLine(80)); got > 80 {
			t.Errorf("the status bar is %d columns wide, want at most 80", got)
		}
	})

	t.Run("60 columns may drop the branch and keeps the core", func(t *testing.T) {
		m := setup(t)
		plain := stripControlSequences(m.statusLine(60))
		for _, want := range []string{"minimax/MiniMax-M3.1-Flash", "1% ctx", "acceptEdits"} {
			if !strings.Contains(plain, want) {
				t.Errorf("the status bar %q lost %q at 60 columns", plain, want)
			}
		}
		if strings.Contains(plain, "feat/benett-phase-8") {
			t.Errorf("the status bar %q kept the branch at 60 columns", plain)
		}
	})
}

// TestStatusSweepWithBranchAndSandbox extends the width sweep to the full
// live segment set, branch and sandbox included: the bar fits the width it
// is given and never cuts a hint mid-word.
func TestStatusSweepWithBranchAndSandbox(t *testing.T) {
	completeHints := []string{
		"Ctrl+O tools · Ctrl+P plan · /factory · /help",
		"Ctrl+O tools · /help",
		"/help",
		"",
	}
	for _, width := range []int{60, 70, 78, 80, 90, 100, 118, 120} {
		t.Run(fmt.Sprintf("width %d", width), func(t *testing.T) {
			m := newTestModel(t)
			m.model = "minimax/MiniMax-M3.1-Flash"
			m.branch = "feat/grid-query"
			m.workDir = ""
			m.contextWindow = 1_000_000
			m.contextTokens = 10_000
			m.usage.InputTokens = 91_800
			m.modeFn = func() string { return "bypass" }
			m.permissionsFn = func() PermissionsInfo {
				return PermissionsInfo{SandboxLevel: "workspace-write", SandboxCapability: "degraded"}
			}

			line := m.statusLine(width)
			plain := stripControlSequences(line)
			if got := lipgloss.Width(line); got > width {
				t.Errorf("the status bar is %d columns wide, want at most %d: %q", got, width, plain)
			}
			if strings.Contains(plain, "/hel") && !strings.Contains(plain, "/help") {
				t.Errorf("the status bar cuts the hint mid-word: %q", plain)
			}
			for _, marker := range []string{"Ctrl+O", "/help"} {
				idx := strings.Index(plain, marker)
				if idx < 0 {
					continue
				}
				rest := plain[idx:]
				ok := false
				for _, variant := range completeHints {
					if variant != "" && rest == variant {
						ok = true
						break
					}
				}
				if !ok {
					t.Errorf("the status bar carries a partial hint: %q", plain)
				}
			}
			if !strings.Contains(plain, "minimax/MiniMax-M3.1-Flash") {
				t.Errorf("the status bar lost the model: %q", plain)
			}
		})
	}
}
