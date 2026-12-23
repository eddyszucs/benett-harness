package tui

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// forkTUISource is the session the fork tests branch.
const forkTUISource = "20261122-153000-a3f1"

// seedForkTUISession writes a closed transcript with one user prompt per
// argument, each followed by an answer, and gives it a fixed time.
func seedForkTUISession(t *testing.T, store *session.Store, id string, prompts ...string) {
	t.Helper()

	writer, err := store.Create(id, session.SessionInfo{Model: "stub/model", WorkDir: "/work/project"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, prompt := range prompts {
		if err := writer.Record(session.Event{
			Type:    session.EventUserMessage,
			Message: &session.MessageInfo{Blocks: []string{prompt}},
		}); err != nil {
			t.Fatalf("Record user message: %v", err)
		}
		if err := writer.Record(session.Event{
			Type:    session.EventAssistantMessage,
			Message: &session.MessageInfo{Blocks: []string{"answer to " + prompt}},
		}); err != nil {
			t.Fatalf("Record assistant message: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	when := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(store.Path(id), when, when); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
}

// openForkModal opens the fork picker through the prompt.
func openForkModal(t *testing.T, m *model, text string) tea.Cmd {
	t.Helper()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

func TestForkCommandOpensThePicker(t *testing.T) {
	store := tuiSessionStore(t)
	seedForkTUISession(t, store, forkTUISource, "first prompt", "second prompt", "third prompt")

	m := newSessionsTestModel(t, store)
	cmd := openForkModal(t, m, "/fork")

	if cmd != nil {
		t.Fatal("opening the fork picker returned a command")
	}
	if m.fork == nil {
		t.Fatal("the fork picker did not open")
	}
	if m.running {
		t.Error("the fork picker raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt still holds %q after opening the fork picker", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/fork" {
		t.Errorf("history = %v, want /fork kept", m.input.history)
	}
	if len(m.conv.entries) != 0 {
		t.Fatalf("the conversation holds %d entries, want none", len(m.conv.entries))
	}

	if len(m.fork.choices) != 4 {
		t.Fatalf("the fork picker holds %d choices, want 3 prompts and the end entry", len(m.fork.choices))
	}
	for i, want := range []string{"first prompt", "second prompt", "third prompt"} {
		if !strings.Contains(m.fork.choices[i].label, want) {
			t.Errorf("choice %d = %q, want it to show %q", i, m.fork.choices[i].label, want)
		}
		if m.fork.choices[i].at != i+1 {
			t.Errorf("choice %d forks at %d, want %d", i, m.fork.choices[i].at, i+1)
		}
	}
	last := m.fork.choices[3]
	if last.at != 0 || !strings.Contains(last.label, "end of session") || !strings.Contains(last.label, "copy everything") {
		t.Errorf("the last choice = %+v, want the end-of-session entry", last)
	}

	box := strings.Join(m.forkBox(80), "\n")
	for _, want := range []string{
		"Fork session", forkTUISource,
		"before prompt 1", "first prompt", "third prompt",
		"end of session", "copy everything",
		"copies everything before the chosen prompt",
		"files on disk are not changed",
		"[enter] fork", "[esc] close",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the fork picker does not show %q:\n%s", want, box)
		}
	}
}

func TestForkPickerDefaultSelection(t *testing.T) {
	tests := []struct {
		name      string
		prompts   []string
		wantAt    int
		wantIndex int
	}{
		{name: "no prompts starts on the end entry", prompts: nil, wantAt: 0, wantIndex: 0},
		{name: "one prompt starts on it", prompts: []string{"only prompt"}, wantAt: 1, wantIndex: 0},
		{name: "three prompts start on the last one", prompts: []string{"one", "two", "three"}, wantAt: 3, wantIndex: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := tuiSessionStore(t)
			seedForkTUISession(t, store, forkTUISource, tt.prompts...)

			m := newSessionsTestModel(t, store)
			openForkModal(t, m, "/fork")
			if m.fork == nil {
				t.Fatal("the fork picker did not open")
			}
			if m.fork.selected != tt.wantIndex {
				t.Errorf("selected = %d, want %d", m.fork.selected, tt.wantIndex)
			}
			choice, ok := m.fork.selectedChoice()
			if !ok {
				t.Fatal("no choice selected")
			}
			if choice.at != tt.wantAt {
				t.Errorf("selected choice forks at %d, want %d", choice.at, tt.wantAt)
			}
		})
	}
}

func TestForkPickerNavigation(t *testing.T) {
	store := tuiSessionStore(t)
	seedForkTUISession(t, store, forkTUISource, "one", "two", "three")

	m := newSessionsTestModel(t, store)
	openForkModal(t, m, "/fork")
	if m.fork.selected != 2 {
		t.Fatalf("selected = %d, want the last prompt (2)", m.fork.selected)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.fork.selected != 3 {
		t.Errorf("down moved the selection to %d, want the end entry (3)", m.fork.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.fork.selected != 3 {
		t.Errorf("down past the end moved the selection to %d, want 3", m.fork.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.fork.selected != 2 {
		t.Errorf("up moved the selection to %d, want 2", m.fork.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if m.fork.selected != 0 {
		t.Errorf("pgup moved the selection to %d, want 0", m.fork.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.fork.selected != 3 {
		t.Errorf("pgdown moved the selection to %d, want the end entry (3)", m.fork.selected)
	}

	box := m.forkBox(80)
	if len(box) < 3 {
		t.Errorf("the fork box is %d lines, want the frame and the choices", len(box))
	}
}

func TestForkPickerEnterForksAndOpensATab(t *testing.T) {
	tests := []struct {
		name           string
		moveDown       int
		wantAt         int
		wantMessages   int
		wantPrompts    int
		wantChoicesLen int
	}{
		{
			name:           "the default selection forks before the last prompt",
			moveDown:       0,
			wantAt:         3,
			wantMessages:   4,
			wantPrompts:    2,
			wantChoicesLen: 4,
		},
		{
			name:           "the end entry copies the whole session",
			moveDown:       1,
			wantAt:         4,
			wantMessages:   6,
			wantPrompts:    3,
			wantChoicesLen: 4,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := tuiSessionStore(t)
			seedForkTUISession(t, store, forkTUISource, "one", "two", "three")

			m := newSessionsTestModel(t, store)
			m.title = "original"
			t.Cleanup(func() {
				m.stop()
				m.waitForAllRuns(2 * time.Second)
			})

			openedID := ""
			m.opts.OpenSession = func(id string) (*OpenedSession, error) {
				openedID = id
				return &OpenedSession{
					Loop:      newTestLoop(),
					SessionID: id,
					Title:     "the fork",
					WorkDir:   "/work/project",
				}, nil
			}

			openForkModal(t, m, "/fork")
			if m.fork == nil {
				t.Fatal("the fork picker did not open")
			}
			for i := 0; i < tt.moveDown; i++ {
				m.Update(tea.KeyMsg{Type: tea.KeyDown})
			}
			_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})

			if m.fork != nil {
				t.Fatal("the fork picker stayed open after the fork opened")
			}
			if openedID == "" || openedID == forkTUISource {
				t.Fatalf("OpenSession got %q, want the new fork id", openedID)
			}
			if !session.ValidID(openedID) {
				t.Errorf("the fork id = %q, want a valid session id", openedID)
			}

			fork, err := store.Open(openedID)
			if err != nil {
				t.Fatalf("Open fork: %v", err)
			}
			info := fork.Events[0].Session
			if info == nil || info.ForkedFrom != forkTUISource {
				t.Fatalf("fork start = %+v, want forked_from %s", info, forkTUISource)
			}
			if info.ForkedAtUserMessage != tt.wantAt {
				t.Errorf("ForkedAtUserMessage = %d, want %d", info.ForkedAtUserMessage, tt.wantAt)
			}
			if got := len(fork.Messages()); got != tt.wantMessages {
				t.Errorf("the fork holds %d messages, want %d", got, tt.wantMessages)
			}
			var prompts int
			for _, ev := range fork.Events {
				if ev.Type == session.EventUserMessage {
					prompts++
				}
			}
			if prompts != tt.wantPrompts {
				t.Errorf("the fork holds %d user messages, want %d", prompts, tt.wantPrompts)
			}

			// The new tab is active and the original tab is intact.
			if len(m.tabs) != 2 || m.active != 1 {
				t.Fatalf("tabs = %d active = %d, want the new fork tab active", len(m.tabs), m.active)
			}
			if m.sessionID != openedID || m.title != "the fork" {
				t.Errorf("active tab = %q %q, want the opened fork", m.sessionID, m.title)
			}
			if got := m.tabSessionID(m.tabs[0]); got != forkTUISource {
				t.Errorf("the original tab's session = %q, want %q", got, forkTUISource)
			}
			if m.tabs[0].title != "original" {
				t.Errorf("the original tab's title = %q, want it untouched", m.tabs[0].title)
			}
			if len(m.tabs[0].conv.entries) != 0 {
				t.Errorf("the original tab's conversation changed: %d entries", len(m.tabs[0].conv.entries))
			}

			if cmd == nil {
				t.Fatal("opening the fork tab produced no command")
			}
			if msg := cmd(); isQuit(msg) {
				t.Fatal("opening the fork tab quit the interface")
			}

			// The fork is already in the library and the source is still there.
			ids, err := store.List()
			if err != nil {
				t.Fatal(err)
			}
			if len(ids) != 2 {
				t.Errorf("transcripts = %v, want the source and the fork", ids)
			}
		})
	}
}

func TestForkPickerEscapeClosesWithoutForking(t *testing.T) {
	store := tuiSessionStore(t)
	seedForkTUISession(t, store, forkTUISource, "first prompt")

	m := newSessionsTestModel(t, store)
	openForkModal(t, m, "/fork")
	if m.fork == nil {
		t.Fatal("the fork picker did not open")
	}

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.fork != nil {
		t.Fatal("escape did not close the fork picker")
	}
	if cmd != nil && isQuit(cmd()) {
		t.Error("escape quit the program")
	}
	ids, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != forkTUISource {
		t.Errorf("transcripts after escape = %v, want only the source", ids)
	}
}

func TestForkCommandGuards(t *testing.T) {
	t.Run("a running request refuses the picker", func(t *testing.T) {
		store := tuiSessionStore(t)
		seedForkTUISession(t, store, forkTUISource, "the task")

		m := newSessionsTestModel(t, store)
		m.running = true
		openForkModal(t, m, "/fork")

		if m.fork != nil {
			t.Fatal("the fork picker opened while a run is active")
		}
		if got := m.input.value(); got != "/fork" {
			t.Errorf("the prompt = %q, want it left untouched", got)
		}
		if len(m.conv.entries) != 1 || !strings.Contains(m.conv.entries[0].text, "not opened") {
			t.Fatalf("the conversation entries = %#v, want a note that the picker was not opened", m.conv.entries)
		}
	})

	t.Run("no store is noted", func(t *testing.T) {
		m := newTestModel(t)
		openForkModal(t, m, "/fork")

		if m.fork != nil {
			t.Fatal("the fork picker opened without a store")
		}
		if len(m.conv.entries) != 1 || m.conv.entries[0].kind != entryNote {
			t.Fatalf("the conversation entries = %#v, want one note", m.conv.entries)
		}
		if !strings.Contains(m.conv.entries[0].text, "no session store") {
			t.Errorf("the note = %q, want it to say the store is missing", m.conv.entries[0].text)
		}
	})

	t.Run("an unreadable session is noted", func(t *testing.T) {
		store := tuiSessionStore(t)
		m := newSessionsTestModel(t, store)
		openForkModal(t, m, "/fork")

		if m.fork != nil {
			t.Fatal("the fork picker opened for a missing session")
		}
		if len(m.conv.entries) != 1 || !strings.Contains(m.conv.entries[0].text, "could not read") {
			t.Fatalf("the conversation entries = %#v, want a read failure note", m.conv.entries)
		}
	})
}

func TestForkPickerErrorsStayInTheModal(t *testing.T) {
	t.Run("a store error keeps the picker open", func(t *testing.T) {
		store := tuiSessionStore(t)
		seedForkTUISession(t, store, forkTUISource, "first prompt", "second prompt")

		m := newSessionsTestModel(t, store)
		opened := false
		m.opts.OpenSession = func(string) (*OpenedSession, error) {
			opened = true
			return nil, fmt.Errorf("should not be called")
		}
		openForkModal(t, m, "/fork")

		// The source disappears between the picker opening and enter.
		if err := os.Remove(store.Path(forkTUISource)); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		if m.fork == nil {
			t.Fatal("the fork picker closed on a store error")
		}
		if opened {
			t.Error("OpenSession was called after the fork failed")
		}
		if !m.fork.statusErr || !strings.Contains(m.fork.status, "fork failed") {
			t.Fatalf("status = %q (err %v), want a fork failure", m.fork.status, m.fork.statusErr)
		}
		if len(m.tabs) != 1 {
			t.Errorf("tabs = %d, want the failed fork not to add a tab", len(m.tabs))
		}
		if box := strings.Join(m.forkBox(80), "\n"); !strings.Contains(box, "fork failed") {
			t.Errorf("the modal does not show the error:\n%s", box)
		}
	})

	t.Run("an opener error keeps the picker open", func(t *testing.T) {
		store := tuiSessionStore(t)
		seedForkTUISession(t, store, forkTUISource, "first prompt")

		m := newSessionsTestModel(t, store)
		m.opts.OpenSession = func(string) (*OpenedSession, error) {
			return nil, errors.New("the provider is missing")
		}
		openForkModal(t, m, "/fork")
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		if m.fork == nil {
			t.Fatal("the fork picker closed on an opener error")
		}
		if !m.fork.statusErr || !strings.Contains(m.fork.status, "provider is missing") {
			t.Fatalf("status = %q (err %v), want the opener error", m.fork.status, m.fork.statusErr)
		}
		if len(m.tabs) != 1 {
			t.Errorf("tabs = %d, want no tab on a failed open", len(m.tabs))
		}
	})

	t.Run("no opener refuses before forking", func(t *testing.T) {
		store := tuiSessionStore(t)
		seedForkTUISession(t, store, forkTUISource, "first prompt")

		m := newSessionsTestModel(t, store)
		openForkModal(t, m, "/fork")
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		if m.fork == nil {
			t.Fatal("the fork picker closed without an opener")
		}
		if !m.fork.statusErr || !strings.Contains(m.fork.status, "cannot open the fork here") {
			t.Fatalf("status = %q (err %v), want the cannot-open refusal", m.fork.status, m.fork.statusErr)
		}
		ids, err := store.List()
		if err != nil {
			t.Fatal(err)
		}
		if len(ids) != 1 {
			t.Errorf("transcripts = %v, want no fork when it cannot be opened", ids)
		}
	})
}

func TestForkHintHelpAndShadow(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/fo")})
	hint := m.skillHint(80)
	if len(hint) != 1 || !strings.Contains(hint[0], "/fork") {
		t.Fatalf("hint = %v, want /fork suggested", hint)
	}

	// A skill named fork is shadowed by the builtin: the hint suggests
	// /fork once.
	m = newTestModel(t)
	m.skills = []skills.Skill{{Name: "fork", Description: "a skill the builtin shadows"}}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/fork")})
	hint = m.skillHint(80)
	if len(hint) != 1 {
		t.Fatalf("hint = %v, want one line", hint)
	}
	if got := strings.Count(hint[0], "/fork"); got != 1 {
		t.Errorf("hint = %q, want /fork once, got %d", hint[0], got)
	}

	m = newTestModel(t)
	box := strings.Join(m.helpBox(160), "\n")
	if !strings.Contains(box, "/fork") {
		t.Errorf("the help does not mention /fork:\n%s", box)
	}
	if !strings.Contains(box, "files on disk are not rolled back") {
		t.Errorf("the help does not say files are not rolled back:\n%s", box)
	}
}

func TestForkPickerFitsTheTerminal(t *testing.T) {
	store := tuiSessionStore(t)
	seedForkTUISession(t, store, forkTUISource,
		"a prompt that is long enough to need a cut when the modal is narrow",
		"second prompt", "third prompt")

	for _, width := range []int{24, 40, 60, 80, 120} {
		for _, height := range []int{10, 24, 40} {
			m := newSessionsTestModel(t, store)
			m.Update(tea.WindowSizeMsg{Width: width, Height: height})
			openForkModal(t, m, "/fork")
			if m.fork == nil {
				t.Fatalf("width %d height %d: the fork picker did not open", width, height)
			}

			for i, line := range m.forkBox(width) {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("width %d height %d: box line %d is %d columns wide: %q", width, height, i, got, line)
				}
			}
			view := m.View()
			lines := strings.Split(view, "\n")
			if len(lines) > height {
				t.Errorf("width %d height %d: the view is %d lines tall:\n%s", width, height, len(lines), view)
			}
			for i, line := range lines {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("width %d height %d: line %d is %d columns wide: %q", width, height, i, got, line)
				}
			}
		}
	}
}
