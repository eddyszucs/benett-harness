package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
)

// vimTestModel returns a model with vim mode switched on.
func vimTestModel(t *testing.T) *model {
	t.Helper()
	m := newTestModel(t)
	m.input.setVim(true)
	return m
}

// vimType sends a run of printable text in insert mode.
func vimType(m *model, text string) {
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

// vimPress sends one printable key.
func vimPress(m *model, r rune) {
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
}

// vimEscape leaves insert mode for normal mode.
func vimEscape(m *model) {
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
}

// vimSetup types text in insert mode and escapes to normal mode with the
// cursor at the given rune offset.
func vimSetup(t *testing.T, text string, cursor int) *model {
	t.Helper()
	m := vimTestModel(t)
	vimType(m, text)
	vimEscape(m)
	if m.input.mode != vimNormal {
		t.Fatalf("mode = %v, want normal", m.input.mode)
	}
	m.input.setValueWithCursor(text, cursor)
	return m
}

func TestVimOffIsOrdinaryEditing(t *testing.T) {
	m := newTestModel(t)
	vimType(m, "jj")
	if got := m.input.ta.Value(); got != "jj" {
		t.Fatalf("value = %q, want the two runes typed", got)
	}
	vimEscape(m)
	if m.input.mode != vimInsert {
		t.Fatalf("mode = %v, want insert when vim is off", m.input.mode)
	}
	if strings.Contains(m.input.view(), "[n]") {
		t.Errorf("the ordinary prompt renders a vim badge:\n%s", m.input.view())
	}
}

func TestVimOptionStartsTheSessionInVim(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{Loop: loop, Model: "stub/model", VimMode: true})
	if !m.input.vim {
		t.Fatal("Options.VimMode did not enable vim mode")
	}
}

func TestVimJJLeavesInsertForNormal(t *testing.T) {
	m := vimTestModel(t)
	vimType(m, "abc")
	vimPress(m, 'j')
	if got := m.input.ta.Value(); got != "abcj" {
		t.Fatalf("after one j value = %q, want abcj", got)
	}
	if m.input.mode != vimInsert {
		t.Fatal("one j left insert mode")
	}
	vimPress(m, 'j')
	if got := m.input.ta.Value(); got != "abc" {
		t.Fatalf("after jj value = %q, want abc", got)
	}
	if m.input.mode != vimNormal {
		t.Fatalf("after jj mode = %v, want normal", m.input.mode)
	}
	if off := m.input.cursorOffset(); off != 2 {
		t.Fatalf("cursor = %d, want on the last character (2)", off)
	}
	// A letter in normal mode is a motion, not text.
	vimPress(m, 'h')
	if got := m.input.ta.Value(); got != "abc" {
		t.Fatalf("a normal-mode key changed the text: %q", got)
	}
	if off := m.input.cursorOffset(); off != 1 {
		t.Fatalf("cursor after h = %d, want 1", off)
	}
}

func TestVimEscEntersNormalAndKeepsText(t *testing.T) {
	m := vimTestModel(t)
	vimType(m, "hello world")
	vimEscape(m)
	if m.input.mode != vimNormal {
		t.Fatalf("mode = %v, want normal", m.input.mode)
	}
	if got := m.input.ta.Value(); got != "hello world" {
		t.Fatalf("value = %q, want unchanged", got)
	}
}

func TestVimMotions(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		cursor int
		keys   string
		want   int
	}{
		{name: "l moves right", text: "abc", cursor: 0, keys: "l", want: 1},
		{name: "h moves left", text: "abc", cursor: 2, keys: "h", want: 1},
		{name: "l stops at the line end", text: "abc", cursor: 2, keys: "l", want: 2},
		{name: "h stops at the line start", text: "abc", cursor: 0, keys: "h", want: 0},
		{name: "0 goes to line start", text: "abc", cursor: 2, keys: "0", want: 0},
		{name: "$ goes to line end", text: "abc", cursor: 0, keys: "$", want: 2},
		{name: "w goes to next word", text: "one two three", cursor: 0, keys: "w", want: 4},
		{name: "b goes to previous word", text: "one two", cursor: 4, keys: "b", want: 0},
		{name: "e goes to word end", text: "one two", cursor: 0, keys: "e", want: 2},
		{name: "gg goes to first line start", text: "first\nsecond", cursor: 9, keys: "gg", want: 0},
		{name: "G goes to last line end", text: "first\nsecond", cursor: 0, keys: "G", want: 11},
		{name: "j moves down a line", text: "first\nsecond", cursor: 2, keys: "j", want: 8},
		{name: "k moves up a line", text: "first\nsecond", cursor: 8, keys: "k", want: 2},
		{name: "j clamps to a short line", text: "first\nab", cursor: 4, keys: "j", want: 7},
		{name: "0 then $ stays on the line", text: "first\nsecond", cursor: 0, keys: "0$", want: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := vimSetup(t, tc.text, tc.cursor)
			for _, r := range tc.keys {
				vimPress(m, r)
			}
			if got := m.input.cursorOffset(); got != tc.want {
				t.Fatalf("cursor = %d, want %d (value %q)", got, tc.want, m.input.ta.Value())
			}
		})
	}
}

func TestVimNormalEdits(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		cursor   int
		keys     string
		insert   string // typed after the command, for commands entering insert mode
		want     string
		register string
		wantMode vimMode
	}{
		{name: "x deletes the character", text: "abc", cursor: 1, keys: "x", want: "ac", register: "b", wantMode: vimNormal},
		{name: "dd deletes the line", text: "one\ntwo\nthree", cursor: 0, keys: "dd", want: "two\nthree", register: "one", wantMode: vimNormal},
		{name: "dd on the last line", text: "one\ntwo", cursor: 4, keys: "dd", want: "one", register: "two", wantMode: vimNormal},
		{name: "cc clears the line and inserts", text: "abc", cursor: 1, keys: "cc", insert: "x", want: "x", register: "abc", wantMode: vimInsert},
		{name: "dw deletes a word", text: "one two three", cursor: 0, keys: "dw", want: "two three", register: "one ", wantMode: vimNormal},
		{name: "de deletes to word end", text: "one two", cursor: 0, keys: "de", want: " two", register: "one", wantMode: vimNormal},
		{name: "db deletes the previous word", text: "one two", cursor: 4, keys: "db", want: "two", register: "one ", wantMode: vimNormal},
		{name: "yy yanks the line", text: "abc", cursor: 1, keys: "yy", want: "abc", register: "abc", wantMode: vimNormal},
		{name: "yw yanks a word", text: "one two", cursor: 0, keys: "yw", want: "one two", register: "one ", wantMode: vimNormal},
		{name: "i inserts before the cursor", text: "abc", cursor: 1, keys: "i", insert: "X", want: "aXbc", wantMode: vimInsert},
		{name: "a appends after the cursor", text: "abc", cursor: 1, keys: "a", insert: "X", want: "abXc", wantMode: vimInsert},
		{name: "A appends at the line end", text: "abc\ndef", cursor: 1, keys: "A", insert: "X", want: "abcX\ndef", wantMode: vimInsert},
		{name: "I inserts at the line start", text: "abc", cursor: 2, keys: "I", insert: "X", want: "Xabc", wantMode: vimInsert},
		{name: "o opens a line below", text: "abc", cursor: 0, keys: "o", insert: "x", want: "abc\nx", wantMode: vimInsert},
		{name: "O opens a line above", text: "abc\ndef", cursor: 4, keys: "O", insert: "x", want: "abc\nx\ndef", wantMode: vimInsert},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := vimSetup(t, tc.text, tc.cursor)
			for _, r := range tc.keys {
				vimPress(m, r)
			}
			if tc.insert != "" {
				vimType(m, tc.insert)
			}
			if got := m.input.ta.Value(); got != tc.want {
				t.Fatalf("value = %q, want %q", got, tc.want)
			}
			if m.input.register != tc.register {
				t.Errorf("register = %q, want %q", m.input.register, tc.register)
			}
			if m.input.mode != tc.wantMode {
				t.Errorf("mode = %v, want %v", m.input.mode, tc.wantMode)
			}
		})
	}
}

func TestVimPasteInsertsRegisterAfterCursor(t *testing.T) {
	m := vimSetup(t, "abc", 0)
	vimPress(m, 'y')
	vimPress(m, 'y')
	vimPress(m, 'p')
	if got := m.input.ta.Value(); got != "aabcbc" {
		t.Fatalf("value = %q, want aabcbc", got)
	}
	if off := m.input.cursorOffset(); off != 3 {
		t.Fatalf("cursor = %d, want 3 (last pasted character)", off)
	}
}

func TestVimVisualModeDeletesAndYanks(t *testing.T) {
	t.Run("v then d deletes the selection", func(t *testing.T) {
		m := vimSetup(t, "abcdef", 0)
		vimPress(m, 'v')
		if m.input.mode != vimVisual {
			t.Fatalf("mode = %v, want visual", m.input.mode)
		}
		vimPress(m, 'l')
		vimPress(m, 'l')
		vimPress(m, 'd')
		if got := m.input.ta.Value(); got != "def" {
			t.Fatalf("value = %q, want def", got)
		}
		if m.input.register != "abc" {
			t.Errorf("register = %q, want abc", m.input.register)
		}
		if m.input.mode != vimNormal {
			t.Fatalf("mode = %v, want normal", m.input.mode)
		}
	})

	t.Run("v then y yanks the selection", func(t *testing.T) {
		m := vimSetup(t, "abcdef", 0)
		vimPress(m, 'v')
		vimPress(m, 'l')
		vimPress(m, 'l')
		vimPress(m, 'y')
		if got := m.input.ta.Value(); got != "abcdef" {
			t.Fatalf("value = %q, want unchanged", got)
		}
		if m.input.register != "abc" {
			t.Errorf("register = %q, want abc", m.input.register)
		}
		if m.input.mode != vimNormal {
			t.Fatalf("mode = %v, want normal", m.input.mode)
		}
	})

	t.Run("esc leaves visual mode", func(t *testing.T) {
		m := vimSetup(t, "abc", 0)
		vimPress(m, 'v')
		vimEscape(m)
		if m.input.mode != vimNormal {
			t.Fatalf("mode = %v, want normal", m.input.mode)
		}
		if got := m.input.ta.Value(); got != "abc" {
			t.Fatalf("value = %q, want unchanged", got)
		}
	})
}

func TestVimPendingOperatorCancel(t *testing.T) {
	m := vimSetup(t, "abc", 0)
	vimPress(m, 'd')
	if m.input.pendingOp != 'd' {
		t.Fatal("d did not set a pending operator")
	}
	vimEscape(m)
	if m.input.pendingOp != 0 {
		t.Fatal("esc did not cancel the pending operator")
	}
	if got := m.input.ta.Value(); got != "abc" {
		t.Fatalf("value = %q, want unchanged", got)
	}

	// An invalid key cancels the operator without editing.
	vimPress(m, 'y')
	vimPress(m, 'h')
	if m.input.pendingOp != 0 {
		t.Fatal("an invalid key did not cancel the pending operator")
	}
	if got := m.input.ta.Value(); got != "abc" {
		t.Fatalf("value = %q, want unchanged after an invalid operator key", got)
	}
	if off := m.input.cursorOffset(); off != 0 {
		t.Fatalf("cursor = %d, want 0 (the invalid key is a no-op)", off)
	}
}

func TestVimModeBadge(t *testing.T) {
	m := vimTestModel(t)
	if strings.Contains(m.input.view(), "[n]") || strings.Contains(m.input.view(), "[v]") {
		t.Fatalf("insert mode renders a badge:\n%s", m.input.view())
	}
	vimType(m, "abc")
	vimEscape(m)
	if !strings.Contains(m.input.view(), "[n]") {
		t.Errorf("normal mode does not render the [n] badge:\n%s", m.input.view())
	}
	vimPress(m, 'v')
	if !strings.Contains(m.input.view(), "[v]") {
		t.Errorf("visual mode does not render the [v] badge:\n%s", m.input.view())
	}
	vimEscape(m)
	if strings.Contains(m.input.view(), "[v]") {
		t.Errorf("the visual badge survived leaving visual mode:\n%s", m.input.view())
	}
}

func TestVimEnterStillSendsInNormal(t *testing.T) {
	m := vimTestModel(t)
	vimType(m, "list the files")
	vimEscape(m)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.running {
		t.Fatal("enter in normal mode did not send the prompt")
	}
	if got := m.input.ta.Value(); got != "" {
		t.Fatalf("prompt still holds %q after send", got)
	}
}

func TestVimJKFallsThroughToHistoryAtEdges(t *testing.T) {
	m := vimTestModel(t)
	m.input.pushHistory("previous prompt")
	m.input.setValueWithCursor("line", 0)
	m.input.mode = vimNormal
	vimPress(m, 'k')
	if got := m.input.value(); got != "previous prompt" {
		t.Fatalf("k on the first line did not recall the previous prompt: %q", got)
	}
	// The cursor is at the start of the recalled single-line prompt.
	vimPress(m, 'j')
	if got := m.input.value(); got != "" {
		t.Fatalf("j on the last line did not walk to the next prompt: %q", got)
	}
}

func TestVimSuppressesCompletionAndHintsInNormal(t *testing.T) {
	m := vimTestModel(t)
	m.filesFn = func() []string { return []string{"file.txt"} }
	vimType(m, "/thi")
	vimEscape(m)
	if m.input.mode != vimNormal {
		t.Fatalf("mode = %v, want normal", m.input.mode)
	}
	m.input.completion = &completionState{tokenStart: 0, items: []string{"thing"}}
	if m.completionActive() {
		t.Fatal("completion is active in normal mode")
	}
	if hint := m.skillHint(80); len(hint) != 0 {
		t.Errorf("slash hint is shown in normal mode: %v", hint)
	}
	m.input.completion = &completionState{tokenStart: 0, items: []string{"thing"}}
	m.refreshCompletion()
	if m.input.completion != nil {
		t.Error("refreshCompletion kept a candidate list in normal mode")
	}
}

func TestVimCommandTogglesForTheSession(t *testing.T) {
	m := newTestModel(t)
	sendPrompt(t, m, "/vim")
	if !m.input.vim {
		t.Fatal("/vim did not switch vim mode on")
	}
	sendPrompt(t, m, "/vim")
	if m.input.vim {
		t.Fatal("/vim did not switch vim mode off")
	}
}
