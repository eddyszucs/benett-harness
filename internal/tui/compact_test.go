package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestCompactCommandSuccessReportsThroughTheSink(t *testing.T) {
	m := newTestModel(t)
	called := false
	m.compactFn = func(context.Context, string) (int, int, error) {
		called = true
		return 2, 3, nil
	}

	cmd := sendPrompt(t, m, "/compact")
	if got := m.input.value(); got != "" {
		t.Errorf("input = %q, want cleared after sending", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/compact" {
		t.Errorf("history = %v, want /compact kept", m.input.history)
	}
	if cmd == nil {
		t.Fatal("sending /compact produced no command")
	}
	if view := m.View(); !strings.Contains(view, "compacting…") {
		t.Errorf("the conversation does not say that the compaction started:\n%s", view)
	}
	msg, ok := cmd().(compactResultMsg)
	if !ok {
		t.Fatalf("the command returned %T, want compactResultMsg", msg)
	}
	if !called {
		t.Fatal("the compact function was not called")
	}
	m.Update(msg)

	view := m.View()
	if strings.Contains(view, "compaction failed") || strings.Contains(view, "nothing to compact") {
		t.Errorf("a successful compaction left an error note:\n%s", view)
	}

	// The loop reports the success through the sink as compactedMsg.
	m.Update(tabEventMsg{tab: m.tab, msg: compactedMsg{replaced: 2, kept: 3}})
	if view := m.View(); !strings.Contains(view, "context compacted: 2 messages summarized, 3 kept") {
		t.Errorf("the compaction note is missing:\n%s", view)
	}
}

func TestCompactCommandNotesNothingToCompactAndErrors(t *testing.T) {
	t.Run("nothing to compact", func(t *testing.T) {
		m := newTestModel(t)
		m.compactFn = func(context.Context, string) (int, int, error) {
			return 0, 4, nil
		}
		cmd := sendPrompt(t, m, "/compact")
		m.Update(cmd())
		if view := m.View(); !strings.Contains(view, "nothing to compact yet") {
			t.Errorf("the conversation does not say nothing was compacted:\n%s", view)
		}
	})

	t.Run("failure", func(t *testing.T) {
		m := newTestModel(t)
		m.compactFn = func(context.Context, string) (int, int, error) {
			return 0, 0, errors.New("the model is down")
		}
		cmd := sendPrompt(t, m, "/compact")
		m.Update(cmd())
		if view := m.View(); !strings.Contains(view, "compaction failed: the model is down") {
			t.Errorf("the failure is not in the conversation:\n%s", view)
		}
	})

	t.Run("unavailable", func(t *testing.T) {
		m := newTestModel(t)
		sendPrompt(t, m, "/compact")
		if view := m.View(); !strings.Contains(view, "compaction is not available in this session") {
			t.Errorf("the view does not say compaction is unavailable:\n%s", view)
		}
	})

	t.Run("arguments are the focus", func(t *testing.T) {
		m := newTestModel(t)
		var gotFocus string
		m.compactFn = func(_ context.Context, focus string) (int, int, error) {
			gotFocus = focus
			return 2, 3, nil
		}
		cmd := sendPrompt(t, m, "/compact keep the plan")
		if cmd == nil {
			t.Fatal("sending /compact with a focus produced no command")
		}
		m.Update(cmd())
		if gotFocus != "keep the plan" {
			t.Errorf("focus = %q, want the words after /compact", gotFocus)
		}
		if view := m.View(); !strings.Contains(view, "compacting…") {
			t.Errorf("the view does not say the compaction started:\n%s", view)
		}
	})
}

func TestCompactRefusesWhileARequestIsRunning(t *testing.T) {
	m := newTestModel(t)
	called := false
	m.compactFn = func(context.Context, string) (int, int, error) {
		called = true
		return 0, 0, nil
	}
	m.running = true

	sendPrompt(t, m, "/compact")

	if called {
		t.Fatal("compaction ran while a request was in flight")
	}
	if view := m.View(); !strings.Contains(view, "finish the current request first") {
		t.Errorf("the running guard note is missing:\n%s", view)
	}
}

func TestThePromptAndHelpListCompact(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/comp")})

	hint := strings.Join(m.skillHint(120), "\n")
	if !strings.Contains(hint, "/compact") {
		t.Errorf("skillHint = %q, want /compact suggested", hint)
	}

	help := strings.Join(m.helpBox(160), "\n")
	for _, want := range []string{"/compact", "summarize the conversation now"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not mention %q:\n%s", want, help)
		}
	}
}
