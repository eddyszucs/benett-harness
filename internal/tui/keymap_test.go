package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestEveryKeyOfTheTableIsFound(t *testing.T) {
	cases := []struct {
		key    string
		action Action
	}{
		{key: "enter", action: ActionSend},
		{key: "up", action: ActionHistoryPrevious},
		{key: "down", action: ActionHistoryNext},
		{key: "ctrl+o", action: ActionToggleOutput},
		{key: "ctrl+t", action: ActionToggleThinking},
		{key: "ctrl+l", action: ActionClear},
		{key: "?", action: ActionHelp},
		{key: "pgup", action: ActionScrollUp},
		{key: "pgdown", action: ActionScrollDown},
		{key: "ctrl+c", action: ActionQuit},
		{key: "ctrl+d", action: ActionQuitEmpty},
	}

	km, _ := newKeymap("")
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			got, ok := km.actionOf(tc.key)
			if !ok {
				t.Fatalf("the key %q is not in the table", tc.key)
			}
			if got != tc.action {
				t.Fatalf("the key %q does %q, want %q", tc.key, got, tc.action)
			}
		})
	}
}

func TestTheKeysOfThePromptAreNotBound(t *testing.T) {
	// A key that is not in the table belongs to the prompt: a letter of
	// a request must reach it.
	km, _ := newKeymap("")
	for _, key := range []string{"a", "1", "/", "ctrl+m", "alt+enter"} {
		if _, ok := km.actionOf(key); ok {
			t.Fatalf("the key %q is bound, want it to belong to the prompt", key)
		}
	}
}

func TestEveryBindingIsDocumented(t *testing.T) {
	for _, binding := range bindings {
		if binding.Help == "" {
			t.Fatalf("the binding of %v is not documented", binding.Keys)
		}
		if len(binding.Keys) == 0 {
			t.Fatal("a binding has no key")
		}
	}
}

func TestTheHelpOverlayComesFromTheTable(t *testing.T) {
	m := newTestModel(t)

	help := strings.Join(m.helpBox(200), "\n")

	for _, binding := range bindings {
		// The tab-switching binding's alt+1 .. alt+9 list is abbreviated
		// in the help key column to fit it; every other binding keeps the
		// joined form.
		expected := strings.Join(binding.Keys, " / ")
		if binding.Action == ActionSelectTab && len(binding.Keys) == 9 {
			expected = "alt+1 … alt+9"
		}
		if !strings.Contains(help, expected) {
			t.Fatalf("the help does not name the binding of %v", binding.Keys)
		}
		if !strings.Contains(help, binding.Help) {
			t.Fatalf("the help does not document %q", binding.Help)
		}
	}
}

func TestTheHelpOpensWithAQuestionMark(t *testing.T) {
	m := newTestModel(t)

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	m = updated.(*model)

	if !m.help {
		t.Fatal("the help did not open")
	}
}

func TestTheHelpDoesNotOpenWhileThePromptHasText(t *testing.T) {
	m := newTestModel(t)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("what?")})
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	m = updated.(*model)

	if m.help {
		t.Fatal("the help opened while the prompt had text")
	}
}
