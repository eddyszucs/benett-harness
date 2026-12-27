package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// sendPrompt types a prompt into the model and sends it.
func sendPrompt(t *testing.T, m *model, text string) tea.Cmd {
	t.Helper()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

// rewindEventsTwoTurns builds the live events of a conversation with two
// user prompts.
func rewindEventsTwoTurns() []session.Event {
	return []session.Event{
		{Type: session.EventSessionStart, Seq: 1},
		{Type: session.EventUserMessage, Seq: 2, Message: &session.MessageInfo{Blocks: []string{"first prompt"}}},
		{Type: session.EventAssistantMessage, Seq: 3, Message: &session.MessageInfo{Blocks: []string{"first answer"}}},
		{Type: session.EventUserMessage, Seq: 4, Message: &session.MessageInfo{Blocks: []string{"second prompt"}}},
		{Type: session.EventAssistantMessage, Seq: 5, Message: &session.MessageInfo{Blocks: []string{"second answer"}}},
	}
}

func TestUndoPrefillsTheInputAndRestoresTheConversation(t *testing.T) {
	m := newTestModel(t)
	events := rewindEventsTwoTurns()[:3] // turn 1 stays live
	called := false
	m.undoFn = func() (RewindResult, error) {
		called = true
		return RewindResult{
			Prompt:        "the undone prompt",
			Scope:         session.ScopeBoth,
			Events:        events,
			Usage:         provider.Usage{InputTokens: 42},
			ContextTokens: 42,
		}, nil
	}
	m.conv.addUser("stale entry")

	sendPrompt(t, m, "/undo")

	if !called {
		t.Fatal("the undo function was not called")
	}
	if m.running {
		t.Error("the undo raised the running flag")
	}
	if got := m.input.value(); got != "the undone prompt" {
		t.Errorf("input = %q, want the undone prompt prefilled", got)
	}
	if got, want := m.input.cursorOffset(), len([]rune("the undone prompt")); got != want {
		t.Errorf("cursor offset = %d, want %d at the end of the restored prompt", got, want)
	}
	view := m.View()
	for _, want := range []string{
		"first prompt", "first answer", "undid last turn", "files restored",
		"shell edits are not restored)",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("the view does not contain %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "stale entry") {
		t.Errorf("the conversation was not replaced:\n%s", view)
	}
	if m.usage.InputTokens != 42 {
		t.Errorf("usage = %+v, want the refreshed accounting", m.usage)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/undo" {
		t.Errorf("history = %v, want /undo kept", m.input.history)
	}
}

func TestUndoConversationOnlyAndErrors(t *testing.T) {
	t.Run("conversation only wording", func(t *testing.T) {
		m := newTestModel(t)
		m.undoFn = func() (RewindResult, error) {
			return RewindResult{Prompt: "p", Scope: session.ScopeConversation, Events: rewindEventsTwoTurns()[:3]}, nil
		}
		sendPrompt(t, m, "/undo")
		view := m.View()
		if !strings.Contains(view, "conversation only; files left as they are") {
			t.Errorf("the note does not say the files were left alone:\n%s", view)
		}
		if strings.Contains(view, "files restored") {
			t.Errorf("a conversation-only undo claims the files were restored:\n%s", view)
		}
	})

	t.Run("a failure is a conversation note", func(t *testing.T) {
		m := newTestModel(t)
		m.undoFn = func() (RewindResult, error) {
			return RewindResult{}, errors.New("the disk is full")
		}
		sendPrompt(t, m, "/undo")
		view := m.View()
		if !strings.Contains(view, "undo failed: the disk is full") {
			t.Errorf("the failure is not in the conversation:\n%s", view)
		}
		if got := m.input.value(); got != "" {
			t.Errorf("the prompt holds %q after a failed undo", got)
		}
	})

	t.Run("no undo function says it is not available", func(t *testing.T) {
		m := newTestModel(t)
		sendPrompt(t, m, "/undo")
		if view := m.View(); !strings.Contains(view, "undo is not available in this session") {
			t.Errorf("the view does not say undo is unavailable:\n%s", view)
		}
	})
}

func TestRedoRestoresTheRolledBackTurn(t *testing.T) {
	m := newTestModel(t)
	called := false
	m.redoFn = func() (RewindResult, error) {
		called = true
		return RewindResult{Scope: session.ScopeBoth, Events: rewindEventsTwoTurns()}, nil
	}

	sendPrompt(t, m, "/redo")

	if !called {
		t.Fatal("the redo function was not called")
	}
	view := m.View()
	for _, want := range []string{
		"second prompt", "second answer", "redid last turn", "files restored",
		"shell edits are not restored)",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("the view does not contain %q:\n%s", want, view)
		}
	}
	if got := m.input.value(); got != "" {
		t.Errorf("input = %q, want empty after redo", got)
	}

	m2 := newTestModel(t)
	m2.redoFn = func() (RewindResult, error) { return RewindResult{}, errors.New("nothing to redo") }
	sendPrompt(t, m2, "/redo")
	if view := m2.View(); !strings.Contains(view, "redo failed: nothing to redo") {
		t.Errorf("the failure is not in the conversation:\n%s", view)
	}
}

func TestRewindCommandsRefuseARunningRequest(t *testing.T) {
	store := tuiSessionStore(t)
	seedForkTUISession(t, store, forkTUISource, "first prompt")

	for _, command := range []string{"/undo", "/redo", "/rewind"} {
		t.Run(command, func(t *testing.T) {
			m := newSessionsTestModel(t, store)
			m.running = true
			called := false
			m.undoFn = func() (RewindResult, error) { called = true; return RewindResult{}, nil }
			m.redoFn = func() (RewindResult, error) { called = true; return RewindResult{}, nil }
			m.rewindToFn = func(int, string) (RewindResult, error) { called = true; return RewindResult{}, nil }

			sendPrompt(t, m, command)

			if called {
				t.Errorf("%s ran while a request was running", command)
			}
			if m.rewind != nil {
				t.Errorf("%s opened the picker while a request was running", command)
			}
			if view := m.View(); !strings.Contains(view, "a request is running") {
				t.Errorf("the guard note is missing:\n%s", view)
			}
		})
	}
}

// A turn of a scheduled loop does not raise the running flag, but it still
// owns the conversation: /undo and /redo must refuse it as they refuse a
// request of the interface.
func TestRewindCommandsRefuseABusyLoop(t *testing.T) {
	for _, command := range []string{"/undo", "/redo"} {
		t.Run(command, func(t *testing.T) {
			m := newTestModel(t)
			m.loop = busyTestLoop(t)
			if m.running || !m.loopBusy() {
				t.Fatalf("running = %v busy = %v, want an idle model over a busy loop", m.running, m.loopBusy())
			}
			called := false
			m.undoFn = func() (RewindResult, error) { called = true; return RewindResult{}, nil }
			m.redoFn = func() (RewindResult, error) { called = true; return RewindResult{}, nil }

			sendPrompt(t, m, command)

			if called {
				t.Errorf("%s ran while the loop had a turn in flight", command)
			}
			if view := m.View(); !strings.Contains(view, "a request is running") {
				t.Errorf("the guard note is missing:\n%s", view)
			}
		})
	}
}

func TestRewindPickerOpensAndShowsTheShellCaveat(t *testing.T) {
	store := tuiSessionStore(t)
	seedForkTUISession(t, store, forkTUISource, "first prompt", "second prompt", "third prompt")
	m := newSessionsTestModel(t, store)

	sendPrompt(t, m, "/rewind")

	if m.rewind == nil {
		t.Fatal("the rewind picker did not open")
	}
	if m.running {
		t.Error("the rewind picker raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt holds %q after opening the picker", got)
	}
	if len(m.rewind.choices) != 3 {
		t.Fatalf("choices = %d, want 3", len(m.rewind.choices))
	}
	if m.rewind.selected != 2 {
		t.Errorf("selected = %d, want the last prompt (2)", m.rewind.selected)
	}
	for i, want := range []string{"first prompt", "second prompt", "third prompt"} {
		if !strings.Contains(m.rewind.choices[i].label, want) {
			t.Errorf("choice %d = %q, want %q", i, m.rewind.choices[i].label, want)
		}
		if m.rewind.choices[i].index != i+1 {
			t.Errorf("choice %d index = %d, want %d", i, m.rewind.choices[i].index, i+1)
		}
	}

	box := strings.Join(m.rewindBox(100), "\n")
	for _, want := range []string{
		"Rewind", forkTUISource,
		"before prompt 1", "first prompt", "third prompt",
		"shell edits are not restored", "only files benett's edit tools changed",
		"[enter] both", "[c] code only", "[v] conversation only", "[esc] close",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the rewind picker does not show %q:\n%s", want, box)
		}
	}
}

func TestRewindPickerNavigation(t *testing.T) {
	store := tuiSessionStore(t)
	seedForkTUISession(t, store, forkTUISource, "one", "two", "three")
	m := newSessionsTestModel(t, store)
	sendPrompt(t, m, "/rewind")

	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.rewind.selected != 1 {
		t.Errorf("up moved the selection to %d, want 1", m.rewind.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.rewind.selected != 2 {
		t.Errorf("down moved the selection to %d, want 2", m.rewind.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.rewind.selected != 0 {
		t.Errorf("up past the start moved the selection to %d, want 0", m.rewind.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.rewind.selected != 2 {
		t.Errorf("pgdown moved the selection to %d, want 2", m.rewind.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if m.rewind.selected != 0 {
		t.Errorf("pgup moved the selection to %d, want 0", m.rewind.selected)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.rewind != nil {
		t.Error("escape did not close the rewind picker")
	}
}

func TestRewindPickerScopes(t *testing.T) {
	tests := []struct {
		name         string
		key          tea.KeyMsg
		wantScope    string
		wantNote     string
		wantOverride bool
	}{
		{name: "enter rewinds both", key: tea.KeyMsg{Type: tea.KeyEnter}, wantScope: session.ScopeBoth, wantNote: "rewound to before prompt 3 — files restored"},
		{name: "c rewinds the code only", key: tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")}, wantScope: session.ScopeCode, wantNote: "rewound to before prompt 3 — files restored"},
		{name: "v rewinds the conversation only", key: tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")}, wantScope: session.ScopeConversation, wantNote: "rewound to before prompt 3 — conversation only"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := tuiSessionStore(t)
			seedForkTUISession(t, store, forkTUISource, "first prompt", "second prompt", "third prompt")
			m := newSessionsTestModel(t, store)

			var gotIndex int
			var gotScope string
			called := false
			m.rewindToFn = func(userIndex int, scope string) (RewindResult, error) {
				called = true
				gotIndex = userIndex
				gotScope = scope
				events := rewindEventsTwoTurns()[:3]
				if scope == session.ScopeCode {
					// A code-only rewind leaves the conversation alone:
					// the returned events are the unchanged live list.
					events = rewindEventsTwoTurns()
				}
				return RewindResult{Prompt: "p", Scope: scope, Events: events}, nil
			}
			m.conv.addNote("marker entry")

			sendPrompt(t, m, "/rewind")
			m.Update(tt.key)

			if !called {
				t.Fatal("the rewind function was not called")
			}
			if gotIndex != 3 || gotScope != tt.wantScope {
				t.Errorf("rewind called with (%d, %q), want (3, %q)", gotIndex, gotScope, tt.wantScope)
			}
			if m.rewind != nil {
				t.Error("the picker stayed open after the rewind")
			}
			view := m.View()
			if !strings.Contains(view, tt.wantNote) {
				t.Errorf("the view does not contain the note %q:\n%s", tt.wantNote, view)
			}
			if tt.wantScope == session.ScopeCode {
				if !strings.Contains(view, "marker entry") {
					t.Errorf("a code-only rewind replaced the conversation:\n%s", view)
				}
				if strings.Contains(view, "second prompt") {
					t.Errorf("a code-only rewind redrew the conversation:\n%s", view)
				}
			} else if strings.Contains(view, "marker entry") {
				t.Errorf("a conversation rewind did not replace the conversation:\n%s", view)
			}
		})
	}
}

func TestRewindPickerFailureStaysInTheModal(t *testing.T) {
	store := tuiSessionStore(t)
	seedForkTUISession(t, store, forkTUISource, "first prompt")
	m := newSessionsTestModel(t, store)
	m.rewindToFn = func(int, string) (RewindResult, error) {
		return RewindResult{}, fmt.Errorf("the blob is missing")
	}

	sendPrompt(t, m, "/rewind")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.rewind == nil {
		t.Fatal("the picker closed on a failure")
	}
	if !strings.Contains(m.rewind.status, "rewind failed: the blob is missing") {
		t.Errorf("status = %q, want the failure", m.rewind.status)
	}
	if !m.rewind.statusErr {
		t.Error("the status is not marked as an error")
	}
}

func TestRewindSkillHintAndHelp(t *testing.T) {
	m := newTestModel(t)
	m.skills = []skills.Skill{
		{Name: "undo", Description: "a user skill that is shadowed"},
		{Name: "review", Description: "review a diff"},
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/und")})
	hint := strings.Join(m.skillHint(80), "\n")
	if !strings.Contains(hint, "/undo") {
		t.Errorf("the hint does not offer /undo: %q", hint)
	}
	if strings.Count(hint, "/undo") != 1 {
		t.Errorf("the hint lists /undo more than once (the skill is not shadowed): %q", hint)
	}
	if strings.Contains(hint, "review") {
		t.Errorf("the hint offers a skill that does not match: %q", hint)
	}

	help := strings.Join(m.helpBox(120), "\n")
	for _, want := range []string{"/undo", "/redo", "/rewind", "roll back to before an earlier prompt"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not contain %q:\n%s", want, help)
		}
	}
}
