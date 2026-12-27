package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// tuiSessionStore returns a store in a throwaway directory.
func tuiSessionStore(t *testing.T) *session.Store {
	t.Helper()
	return session.NewStore(filepath.Join(t.TempDir(), "sessions"))
}

// seedTUISession writes one closed transcript and gives it a fixed time.
func seedTUISession(t *testing.T, store *session.Store, id, prompt string, when time.Time) {
	t.Helper()
	seedTUISessionWith(t, store, id, prompt, "/work/"+id, when)
}

// seedTUISessionWith writes one closed transcript with a chosen working
// directory and a fixed modification time.
func seedTUISessionWith(t *testing.T, store *session.Store, id, prompt, workDir string, when time.Time) {
	t.Helper()

	writer, err := store.Create(id, session.SessionInfo{Model: "stub/model", WorkDir: workDir})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := writer.Record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: []string{prompt}},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.Chtimes(store.Path(id), when, when); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
}

// newSessionsTestModel returns a model wired to a store with two sessions.
func newSessionsTestModel(t *testing.T, store *session.Store) *model {
	t.Helper()
	m := newTestModel(t)
	m.opts.Sessions = store
	m.opts.CurrentSessionID = "20261122-153000-a3f1"
	return m
}

// openSessionsModal opens the picker through the prompt.
func openSessionsModal(t *testing.T, m *model, text string) tea.Cmd {
	t.Helper()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

func TestSessionsCommandOpensThePicker(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "build the orders grid", base.Add(time.Minute))
	if err := store.Rename("20261122-153001-b2c2", "Orders Grid"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetArchived("20261122-153000-a3f1", true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPinned("20261122-153001-b2c2", true); err != nil {
		t.Fatal(err)
	}

	m := newSessionsTestModel(t, store)
	cmd := openSessionsModal(t, m, "/sessions")

	if cmd != nil {
		t.Fatal("opening the picker returned a command")
	}
	if m.sessions == nil {
		t.Fatal("the picker did not open")
	}
	if m.running {
		t.Error("the picker raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt still holds %q after opening the picker", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/sessions" {
		t.Errorf("history = %v, want /sessions kept", m.input.history)
	}
	if len(m.conv.entries) != 0 {
		t.Fatalf("the conversation holds %d entries, want none", len(m.conv.entries))
	}

	box := strings.Join(m.sessionsBox(80), "\n")
	for _, want := range []string{
		"Sessions", "Orders Grid", "debug the flaky test",
		"[pin]", "[archived]", "(current)", "[enter] resume",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the picker does not show %q:\n%s", want, box)
		}
	}
}

func TestSessionsCommandTakesAnInitialQuery(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "build the orders grid", base.Add(time.Minute))

	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions flaky")

	if m.sessions == nil {
		t.Fatal("the picker did not open")
	}
	if m.sessions.query != "flaky" {
		t.Errorf("query = %q, want flaky", m.sessions.query)
	}
	if len(m.sessions.summaries) != 1 || m.sessions.summaries[0].ID != "20261122-153000-a3f1" {
		t.Fatalf("summaries = %+v, want only the matching session", m.sessions.summaries)
	}
	box := strings.Join(m.sessionsBox(80), "\n")
	if !strings.Contains(box, "flaky test") || strings.Contains(box, "orders grid") {
		t.Errorf("the filtered picker does not show only the match:\n%s", box)
	}
}

func TestSessionsCommandNeedsAStore(t *testing.T) {
	m := newTestModel(t)
	openSessionsModal(t, m, "/sessions")

	if m.sessions != nil {
		t.Fatal("the picker opened without a store")
	}
	if len(m.conv.entries) != 1 || m.conv.entries[0].kind != entryNote {
		t.Fatalf("the conversation entries = %#v, want one note", m.conv.entries)
	}
	if !strings.Contains(m.conv.entries[0].text, "no session store") {
		t.Errorf("the note = %q, want it to say the store is missing", m.conv.entries[0].text)
	}
}

func TestSessionsCommandWhileARunIsActiveIsNotOpened(t *testing.T) {
	store := tuiSessionStore(t)
	seedTUISession(t, store, "20261122-153000-a3f1", "the task", time.Now())

	m := newSessionsTestModel(t, store)
	m.running = true
	openSessionsModal(t, m, "/sessions")

	if m.sessions != nil {
		t.Fatal("the picker opened while a run is active")
	}
	if got := m.input.value(); got != "/sessions" {
		t.Errorf("the prompt = %q, want it left untouched", got)
	}
	if len(m.conv.entries) != 1 || !strings.Contains(m.conv.entries[0].text, "not opened") {
		t.Fatalf("the conversation entries = %#v, want a note that the list was not opened", m.conv.entries)
	}
}

func TestSessionsPickerFiltersAndNavigates(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "build the orders grid", base.Add(time.Minute))
	seedTUISession(t, store, "20261122-153002-c3d3", "write the readme", base.Add(2*time.Minute))

	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions")

	if len(m.sessions.summaries) != 3 {
		t.Fatalf("the picker holds %d summaries, want 3", len(m.sessions.summaries))
	}

	// Newest first: the selection starts on the newest session.
	if m.sessions.selected != 0 || m.sessions.summaries[0].ID != "20261122-153002-c3d3" {
		t.Fatalf("selected = %d (%s), want the newest first", m.sessions.selected, m.sessions.summaries[0].ID)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.sessions.selected != 1 {
		t.Errorf("down moved the selection to %d, want 1", m.sessions.selected)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.sessions.selected != 0 {
		t.Errorf("up moved the selection to %d, want 0", m.sessions.selected)
	}

	// Typing filters live, and the selection stays on the same session
	// while it still matches.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("flaky")})
	if m.sessions.query != "flaky" {
		t.Errorf("query = %q, want flaky", m.sessions.query)
	}
	if len(m.sessions.summaries) != 1 || m.sessions.summaries[0].ID != "20261122-153000-a3f1" {
		t.Fatalf("filtered summaries = %+v, want the flaky session", m.sessions.summaries)
	}
	if m.sessions.selected != 0 {
		t.Errorf("selected = %d, want 0 after filtering", m.sessions.selected)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if m.sessions.query != "flak" {
		t.Errorf("query after backspace = %q, want flak", m.sessions.query)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("zzz")})
	box := strings.Join(m.sessionsBox(80), "\n")
	if !strings.Contains(box, "no sessions match") {
		t.Errorf("an empty result does not say so:\n%s", box)
	}
	if len(m.conv.entries) != 0 {
		t.Errorf("the conversation holds %d entries, want none", len(m.conv.entries))
	}
}

func TestSessionsPickerRenames(t *testing.T) {
	store := tuiSessionStore(t)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", time.Now())

	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions")

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	if m.sessions.mode != sessionsRename {
		t.Fatal("ctrl+r did not enter rename mode")
	}
	box := strings.Join(m.sessionsBox(80), "\n")
	if !strings.Contains(box, "rename:") || !strings.Contains(box, "[enter] save") {
		t.Errorf("the rename prompt is not shown:\n%s", box)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("orders")})
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if m.sessions.renameBuf != "order" {
		t.Errorf("renameBuf = %q, want order", m.sessions.renameBuf)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.sessions.mode != sessionsList {
		t.Errorf("mode = %v, want list after confirming", m.sessions.mode)
	}
	summary, err := store.GetSummary("20261122-153000-a3f1")
	if err != nil {
		t.Fatal(err)
	}
	if summary.Name != "order" {
		t.Errorf("Name = %q, want order", summary.Name)
	}
	if !strings.Contains(strings.Join(m.sessionsBox(80), "\n"), "order") {
		t.Error("the picker does not show the new name")
	}

	// Escape cancels without renaming.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("canceled")})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.sessions.mode != sessionsList {
		t.Fatal("escape did not leave rename mode")
	}
	summary, err = store.GetSummary("20261122-153000-a3f1")
	if err != nil {
		t.Fatal(err)
	}
	if summary.Name != "order" {
		t.Errorf("Name = %q after a canceled rename, want order", summary.Name)
	}
}

func TestSessionsPickerArchivesAndPins(t *testing.T) {
	store := tuiSessionStore(t)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", time.Now())

	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions")

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	summary, err := store.GetSummary("20261122-153000-a3f1")
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Archived {
		t.Fatal("ctrl+a did not archive the session")
	}
	if !m.sessions.summaries[0].Archived {
		t.Error("the picker row was not refreshed as archived")
	}
	if !strings.Contains(strings.Join(m.sessionsBox(80), "\n"), "[archived]") {
		t.Error("the picker does not mark the archived session")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	summary, err = store.GetSummary("20261122-153000-a3f1")
	if err != nil {
		t.Fatal(err)
	}
	if summary.Archived {
		t.Error("the second ctrl+a did not unarchive the session")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	summary, err = store.GetSummary("20261122-153000-a3f1")
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Pinned {
		t.Error("ctrl+p did not pin the session")
	}
	box := strings.Join(m.sessionsBox(80), "\n")
	if !strings.Contains(box, "[pin]") {
		t.Errorf("the picker does not mark the pinned session:\n%s", box)
	}
}

// TestSessionsPickerIgnoresTheStrayNulOfAControlKey pins the Windows
// key sequence of a ctrl+letter: a rune key carrying a NUL arrives first
// and must not enter the filter, or the query matches nothing and the
// action that follows has no selected session to act on.
func TestSessionsPickerIgnoresTheStrayNulOfAControlKey(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "tour1 fix the flaky test", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "tour1 build the orders grid", base.Add(time.Minute))

	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions tour1")
	if len(m.sessions.summaries) != 2 {
		t.Fatalf("the picker holds %d summaries, want 2", len(m.sessions.summaries))
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{0}})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})

	if got := m.sessions.query; got != "tour1" {
		t.Errorf("query = %q, want tour1", got)
	}
	if len(m.sessions.summaries) != 2 {
		t.Fatalf("the picker holds %d summaries after ctrl+p, want 2", len(m.sessions.summaries))
	}
	summary, err := store.GetSummary("20261122-153001-b2c2")
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Pinned {
		t.Error("ctrl+p did not pin the session after the NUL rune")
	}
	if !strings.Contains(strings.Join(m.sessionsBox(80), "\n"), "pinned") {
		t.Errorf("the picker does not report the pin:\n%s", strings.Join(m.sessionsBox(80), "\n"))
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{0}})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})

	if got := m.sessions.query; got != "tour1" {
		t.Errorf("query = %q after ctrl+a, want tour1", got)
	}
	if len(m.sessions.summaries) != 2 {
		t.Fatalf("the picker holds %d summaries after ctrl+a, want 2", len(m.sessions.summaries))
	}
	summary, err = store.GetSummary("20261122-153001-b2c2")
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Archived {
		t.Error("ctrl+a did not archive the session after the NUL rune")
	}
}

func TestSessionsPickerDeletesInTwoSteps(t *testing.T) {
	store := tuiSessionStore(t)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", time.Now())
	seedTUISession(t, store, "20261122-153001-b2c2", "build the orders grid", time.Now().Add(time.Minute))

	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions")

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if m.sessions.mode != sessionsConfirmDelete {
		t.Fatal("ctrl+d did not ask for confirmation")
	}
	box := strings.Join(m.sessionsBox(80), "\n")
	if !strings.Contains(box, "delete ") || !strings.Contains(box, "[y]es") {
		t.Errorf("the confirmation is not shown:\n%s", box)
	}

	// n cancels and the transcript stays.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.sessions.mode != sessionsList {
		t.Fatal("n did not cancel the delete")
	}
	if _, err := os.Stat(store.Path("20261122-153001-b2c2")); err != nil {
		t.Fatalf("the canceled delete removed the transcript: %v", err)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.sessions.mode != sessionsList {
		t.Fatal("y did not return to the list")
	}
	if _, err := os.Stat(store.Path("20261122-153001-b2c2")); !os.IsNotExist(err) {
		t.Errorf("the deleted transcript still exists (err = %v)", err)
	}
	if len(m.sessions.summaries) != 1 || m.sessions.summaries[0].ID != "20261122-153000-a3f1" {
		t.Errorf("summaries after delete = %+v, want the remaining session", m.sessions.summaries)
	}
}

func TestSessionsPickerShowsStoreErrors(t *testing.T) {
	store := tuiSessionStore(t)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", time.Now())

	// A lock file makes the session live: every mutation is refused.
	if err := os.WriteFile(store.Path("20261122-153000-a3f1")+".lock", []byte("42\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions")

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	if !m.sessions.statusErr || !strings.Contains(m.sessions.status, "live") {
		t.Fatalf("status = %q (err %v), want the live refusal", m.sessions.status, m.sessions.statusErr)
	}
	if !strings.Contains(strings.Join(m.sessionsBox(80), "\n"), "live") {
		t.Error("the picker does not show the store error")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if !m.sessions.statusErr || !strings.Contains(m.sessions.status, "live") {
		t.Errorf("delete status = %q (err %v), want the live refusal", m.sessions.status, m.sessions.statusErr)
	}
	if _, err := os.Stat(store.Path("20261122-153000-a3f1")); err != nil {
		t.Errorf("the live transcript was removed: %v", err)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.sessions.statusErr || !strings.Contains(m.sessions.status, "live") {
		t.Errorf("rename status = %q (err %v), want the live refusal", m.sessions.status, m.sessions.statusErr)
	}
}

func TestSessionsPickerResumesTheSelectedSession(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "build the orders grid", base.Add(time.Minute))

	m := newSessionsTestModel(t, store)
	opened := ""
	m.opts.OpenSession = func(id string) (*OpenedSession, error) {
		opened = id
		loop := newTestLoop()
		return &OpenedSession{
			Loop:      loop,
			SessionID: id,
			Title:     "Orders",
			WorkDir:   "/work/orders",
		}, nil
	}
	openSessionsModal(t, m, "/sessions")

	// The newest session is not the current one: enter opens it as a tab.
	if m.sessions.summaries[0].ID != "20261122-153001-b2c2" {
		t.Fatalf("the first summary is %s, want the newest", m.sessions.summaries[0].ID)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.sessions != nil {
		t.Fatal("the picker stayed open after opening the session")
	}
	if opened != "20261122-153001-b2c2" {
		t.Fatalf("opened %q, want the selected session", opened)
	}
	if len(m.tabs) != 2 || m.active != 1 {
		t.Fatalf("tabs = %d active = %d, want a second active tab", len(m.tabs), m.active)
	}
	if m.sessionID != "20261122-153001-b2c2" || m.title != "Orders" {
		t.Fatalf("active tab = %q %q, want the opened session", m.title, m.sessionID)
	}
	if cmd == nil {
		t.Fatal("opening a tab produced no command")
	}
	if msg := cmd(); isQuit(msg) {
		t.Fatal("opening a tab quit the interface")
	}
}

func TestSessionsPickerEnterOnTheCurrentSessionJustCloses(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "build the orders grid", base.Add(time.Minute))

	m := newSessionsTestModel(t, store)
	openCalled := false
	m.opts.OpenSession = func(string) (*OpenedSession, error) {
		openCalled = true
		return nil, fmt.Errorf("should not be called")
	}
	openSessionsModal(t, m, "/sessions")

	// The current session is the older one: move down to it.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.sessions.summaries[m.sessions.selected].ID != "20261122-153000-a3f1" {
		t.Fatalf("selected = %s, want the current session", m.sessions.summaries[m.sessions.selected].ID)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.sessions != nil {
		t.Fatal("the picker stayed open")
	}
	if openCalled {
		t.Error("the current session was opened again")
	}
	if len(m.tabs) != 1 || m.active != 0 {
		t.Errorf("tabs = %d active = %d, want the current tab kept", len(m.tabs), m.active)
	}
	if cmd != nil && isQuit(cmd()) {
		t.Error("closing on the current session quit the program")
	}
}

func TestSessionsPickerEscapeClosesWithoutQuitting(t *testing.T) {
	store := tuiSessionStore(t)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", time.Now())

	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions")

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.sessions != nil {
		t.Fatal("escape did not close the picker")
	}
	if cmd != nil && isQuit(cmd()) {
		t.Error("escape quit the program")
	}
}

// TestSessionsPickerRowsStayOnOneLine pins the row layout: a summary with
// an eighty-rune title and a long workdir renders as exactly one line
// within the inner width of the box, so the visible-row and scroll
// accounting (one line per row) holds and no row wraps onto a second line.
func TestSessionsPickerRowsStayOnOneLine(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	longTitle := strings.Repeat("remember the deployment codename ", 4)
	seedTUISessionWith(t, store, "20261122-153000-a3f1", longTitle,
		"/work/benett-harness-test-with-a-very-long-directory-name", base)
	seedTUISessionWith(t, store, "20261122-153001-b2c2", "short prompt", "/work/project", base.Add(time.Minute))
	seedTUISessionWith(t, store, "20261122-153002-c3d3", longTitle,
		"/work/another-long-directory-name", base.Add(2*time.Minute))
	if err := store.SetPinned("20261122-153001-b2c2", true); err != nil {
		t.Fatalf("SetPinned: %v", err)
	}
	if err := store.SetArchived("20261122-153000-a3f1", true); err != nil {
		t.Fatalf("SetArchived: %v", err)
	}
	// The metadata edits touch the transcripts, so the fixed order is
	// restored after them.
	for i, id := range []string{"20261122-153000-a3f1", "20261122-153001-b2c2", "20261122-153002-c3d3"} {
		when := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(store.Path(id), when, when); err != nil {
			t.Fatalf("Chtimes: %v", err)
		}
	}

	for _, width := range []int{30, 40, 60, 80} {
		t.Run(fmt.Sprintf("width %d", width), func(t *testing.T) {
			m := newSessionsTestModel(t, store)
			m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
			openSessionsModal(t, m, "/sessions")
			if m.sessions == nil {
				t.Fatal("the picker did not open")
			}
			if len(m.sessions.summaries) != 3 {
				t.Fatalf("the picker holds %d summaries, want 3", len(m.sessions.summaries))
			}

			inner := width - 6
			for i, summary := range m.sessions.summaries {
				m.sessions.selected = i
				row := m.sessionsRow(i, summary, inner)
				if strings.Contains(row, "\n") {
					t.Errorf("row %d holds a newline: %q", i, row)
				}
				if got := lipgloss.Width(row); got > inner {
					t.Errorf("row %d is %d columns wide, inner width is %d: %q", i, got, inner, row)
				}
			}

			// One line per row in the box: the fixed lines of the list
			// mode are the border (2), title, filter, two blanks and
			// the two footer lines.
			box := m.sessionsBox(width)
			wantLines := len(m.sessions.summaries) + 8
			if len(box) != wantLines {
				t.Errorf("the box is %d lines tall, want %d (one per row):\n%s",
					len(box), wantLines, strings.Join(box, "\n"))
			}
			for i, line := range box {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("box line %d is %d columns wide, want at most %d: %q", i, got, width, line)
				}
			}

			// The markers eat the title, not the other way around, once
			// the row is wide enough to hold them. At 40 columns one
			// marker fits beside the head, at 60 both markers of the
			// current row fit.
			if width >= 40 {
				joined := strings.Join(box, "\n")
				for _, want := range []string{"[pin]", "[archived]"} {
					if !strings.Contains(joined, want) {
						t.Errorf("the picker does not show the marker %q at width %d:\n%s", want, width, joined)
					}
				}
			}
			if width >= 60 && !strings.Contains(strings.Join(box, "\n"), "(current)") {
				t.Errorf("the picker does not show the current marker at width %d:\n%s", width, strings.Join(box, "\n"))
			}
		})
	}
}

// TestSessionsPickerFooterShowsPositionWhenTheListScrolls checks the
// selected/total affordance: it appears only when the filtered list is longer
// than the visible rows and follows the selection.
func TestSessionsPickerFooterShowsPositionWhenTheListScrolls(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 20; i++ {
		id := "20261122-1530" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "-a3f1"
		seedTUISession(t, store, id, "a prompt", base.Add(time.Duration(i)*time.Minute))
	}

	m := newSessionsTestModel(t, store)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	openSessionsModal(t, m, "/sessions")

	// Twenty sessions do not fit in a 12-row area: the footer says 1/20.
	scrolling := strings.Join(m.sessionsBoxFor(100, 12), "\n")
	if !strings.Contains(scrolling, " · 1/20") {
		t.Errorf("the footer does not show the position 1/20:\n%s", scrolling)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if box := strings.Join(m.sessionsBoxFor(100, 12), "\n"); !strings.Contains(box, " · 2/20") {
		t.Errorf("the footer does not follow the selection:\n%s", box)
	}

	// When everything fits there is no position suffix.
	all := strings.Join(m.sessionsBoxFor(100, 40), "\n")
	if strings.Contains(all, "/20") {
		t.Errorf("the footer shows a position although every row fits:\n%s", all)
	}
}

// TestSessionsProjectColumnWidensWithTheTerminal checks that the project
// column grows when the row is rendered wider, while the title column stays
// flexible and the row keeps the exact available width.
func TestSessionsProjectColumnWidensWithTheTerminal(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	const project = "benett-harness-test-project"
	seedTUISessionWith(t, store, "20261122-153000-a3f1", "short prompt", "/work/"+project, base)

	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions")
	summary := m.sessions.summaries[0]

	// At 120 columns the inner width is 114: the project column is wider
	// than its base 18 columns, so a 28-column name fits whole.
	wide := m.sessionsRow(0, summary, 114)
	if !strings.Contains(stripControlSequences(wide), project) {
		t.Errorf("the project column is still cut at 120 columns:\n%s", stripControlSequences(wide))
	}
	for _, width := range []int{20, 30, 40, 60, 80, 100, 120} {
		inner := width - 6
		row := m.sessionsRow(0, summary, inner)
		if got := lipgloss.Width(row); got != inner {
			t.Errorf("row width at %d columns = %d, want the exact inner width %d", width, got, inner)
		}
	}
}

func TestSessionsHintAndHelp(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/ses")})
	hint := m.skillHint(80)
	if len(hint) != 1 || !strings.Contains(hint[0], "/sessions") {
		t.Fatalf("hint = %v, want /sessions suggested", hint)
	}

	m = newTestModel(t)
	box := strings.Join(m.helpBox(80), "\n")
	if !strings.Contains(box, "/sessions") {
		t.Errorf("the help does not mention /sessions:\n%s", box)
	}
}

// TestSessionsUntitledTitleIsPaddedToTheTitleColumn checks that a short
// title is padded to the fixed title column, so the project starts at the
// same column on short- and long-title rows.
func TestSessionsUntitledTitleIsPaddedToTheTitleColumn(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISessionWith(t, store, "20261122-153000-a3f1", "", "/work/project", base)
	seedTUISessionWith(t, store, "20261122-153001-b2c2", "a long title that fills the title column", "/work/project", base.Add(time.Minute))

	m := newSessionsTestModel(t, store)
	m.opts.CurrentSessionID = "session-elsewhere"
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	openSessionsModal(t, m, "/sessions")
	if m.sessions == nil {
		t.Fatal("the picker did not open")
	}

	box := plainLines(m.sessionsBox(120))
	untitledAt, projectUntitled := -1, -1
	longAt, projectLong := -1, -1
	for _, line := range box {
		if i := strings.Index(line, "(untitled)"); i >= 0 {
			untitledAt = i
			if j := strings.Index(line, "project"); j >= 0 {
				projectUntitled = j
			}
		}
		if i := strings.Index(line, "a long title"); i >= 0 {
			longAt = i
			if j := strings.Index(line, "project"); j >= 0 {
				projectLong = j
			}
		}
	}
	if untitledAt < 0 {
		t.Fatalf("the picker does not show the untitled session:\n%s", strings.Join(box, "\n"))
	}
	if projectUntitled < 0 || projectLong < 0 {
		t.Fatalf("the picker does not show the project column:\n%s", strings.Join(box, "\n"))
	}
	if projectUntitled != projectLong {
		t.Errorf("the project column starts at %d on the untitled row and %d on the long-title row:\n%s",
			projectUntitled, projectLong, strings.Join(box, "\n"))
	}
	if untitledAt != longAt {
		t.Errorf("the title column starts at %d on the untitled row and %d on the long-title row:\n%s",
			untitledAt, longAt, strings.Join(box, "\n"))
	}
	if projectUntitled <= untitledAt+len("(untitled)") {
		t.Errorf("the short title is not padded to the column: title at %d, project at %d", untitledAt, projectUntitled)
	}
}

func TestSessionsPickerFitsTheTerminal(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 20; i++ {
		id := "20261122-1530" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "-a3f1"
		seedTUISession(t, store, id, "a prompt that is long enough to need a cut when the modal is narrow", base.Add(time.Duration(i)*time.Minute))
	}

	for _, width := range []int{24, 40, 60, 80, 120} {
		for _, height := range []int{10, 24, 40} {
			m := newSessionsTestModel(t, store)
			m.Update(tea.WindowSizeMsg{Width: width, Height: height})
			openSessionsModal(t, m, "/sessions")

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
