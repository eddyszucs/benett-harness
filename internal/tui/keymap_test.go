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

func TestTheHelpOpensWithAQuestionMarkInVimNormalMode(t *testing.T) {
	m := newTestModel(t)
	m.input.setVim(true)
	m.input.mode = vimNormal

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	m = updated.(*model)

	if !m.help {
		t.Fatal("the help did not open in vim normal mode with an empty prompt")
	}
	if m.helpScroll != 0 {
		t.Errorf("helpScroll = %d, want 0", m.helpScroll)
	}
}

func TestTheQuestionMarkStaysAVimMotionWithText(t *testing.T) {
	m := newTestModel(t)
	m.input.setVim(true)
	m.input.mode = vimNormal
	m.input.setValueWithCursor("one two", 6)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})

	if m.help {
		t.Fatal("the help opened in vim normal mode while the prompt had text")
	}
	if got := m.input.ta.Value(); got != "one two" {
		t.Errorf("value = %q, want the prompt unchanged", got)
	}
}

func TestTheQuestionMarkIsTypedInVimInsertMode(t *testing.T) {
	m := newTestModel(t)
	m.input.setVim(true)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("what")})

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})

	if m.help {
		t.Fatal("the help opened on a question mark typed in insert mode")
	}
	if got := m.input.ta.Value(); got != "what?" {
		t.Errorf("value = %q, want the question mark typed into the prompt", got)
	}
}

func TestPrintableKeyRunesKeepsTextAndDropsControls(t *testing.T) {
	cases := []struct {
		name string
		in   []rune
		want string
	}{
		{name: "newline and tab stay", in: []rune("a\nb\tc"), want: "a\nb\tc"},
		{name: "CRLF becomes one newline", in: []rune("a\r\nb"), want: "a\nb"},
		{name: "lone CR becomes a newline", in: []rune("a\rb"), want: "a\nb"},
		{name: "CR before CRLF keeps both lines", in: []rune("a\r\r\nb"), want: "a\n\nb"},
		{name: "trailing CR becomes a newline", in: []rune("a\r"), want: "a\n"},
		{name: "tab is kept", in: []rune("a\tb"), want: "a\tb"},
		{name: "NUL mid-paste is dropped without stopping", in: []rune("a\x00b"), want: "ab"},
		{name: "DEL is dropped", in: []rune{'a', 0x7f, 'b'}, want: "ab"},
		{name: "C1 controls are dropped", in: []rune{'a', 0x80, 0x9f, 'b'}, want: "ab"},
		{name: "pure NUL is empty", in: []rune{0}, want: ""},
		{name: "ordinary control is dropped", in: []rune{'a', 0x1b, 'b'}, want: "ab"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(printableKeyRunes(tc.in)); got != tc.want {
				t.Errorf("printableKeyRunes(%q) = %q, want %q", string(tc.in), got, tc.want)
			}
		})
	}
}

func TestTheNewlineHelpMentionsAltEnterOnWindows(t *testing.T) {
	for _, binding := range bindings {
		if len(binding.Keys) > 0 && binding.Keys[0] == "alt+enter" {
			if !strings.Contains(binding.Help, "alt+enter") || !strings.Contains(binding.Help, "newline") {
				t.Errorf("newline help = %q, want alt+enter named as the reliable key", binding.Help)
			}
			return
		}
	}
	t.Fatal("the newline binding is not in the table")
}
