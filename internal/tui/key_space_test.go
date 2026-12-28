package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// spaceKey is the key message Bubble Tea sends for a typed space: the
// ANSI parser reports KeySpace, not a rune key.
func spaceKey() tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
}

// TestModalSingleLineFieldsAcceptTheSpaceKey checks that a typed space,
// which the ANSI parser reports as KeySpace, reaches the single-line fields
// of the modals. It drives the sessions filter, the export path and the
// agent steer line with the space key interleaved between runes.
func TestModalSingleLineFieldsAcceptTheSpaceKey(t *testing.T) {
	t.Run("sessions filter", func(t *testing.T) {
		store := tuiSessionStore(t)
		seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC))
		m := newSessionsTestModel(t, store)
		openSessionsModal(t, m, "/sessions")
		if m.sessions == nil {
			t.Fatal("the picker did not open")
		}

		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
		m.Update(spaceKey())
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})

		if got := m.sessions.query; got != "a b" {
			t.Errorf("query = %q, want %q", got, "a b")
		}
		if box := strings.Join(m.sessionsBox(80), "\n"); !strings.Contains(box, "a b") {
			t.Errorf("the picker does not show the query with its space:\n%s", box)
		}
	})

	t.Run("export path", func(t *testing.T) {
		store := tuiSessionStore(t)
		seedExportTUISession(t, store, exportTUISource)
		m := newSessionsTestModel(t, store)
		openExportModal(t, m, "/export")
		if m.export == nil {
			t.Fatal("the export dialog did not open")
		}
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
		if !m.export.editingPath {
			t.Fatal("f did not open the path field")
		}

		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
		m.Update(spaceKey())
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})

		if got := m.export.pathBuf; got != "a b" {
			t.Errorf("path buffer = %q, want %q", got, "a b")
		}
	})

	t.Run("agent steer", func(t *testing.T) {
		m := openAgentsModal(t, []AgentView{
			{ID: "agent-1", Agent: "tests", Brief: "run the suite", State: "working"},
		})
		var steeredMessage string
		m.steerAgentFn = func(_, message string) error {
			steeredMessage = message
			return nil
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if !m.agents.peek {
			t.Fatal("enter did not open the peek view")
		}

		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
		m.Update(spaceKey())
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})

		if got := m.agents.input; got != "a b" {
			t.Errorf("steer input = %q, want %q", got, "a b")
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if steeredMessage != "a b" {
			t.Errorf("steer message = %q, want %q", steeredMessage, "a b")
		}
	})
}
