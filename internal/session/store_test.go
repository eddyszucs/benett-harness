package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testStore returns a store over a throwaway directory.
func testStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(filepath.Join(t.TempDir(), "sessions"))
}

// writeEvents writes a list of events to a new session and returns the
// writer.
func writeEvents(t *testing.T, store *Store, id string, events []Event) *Writer {
	t.Helper()

	writer, err := store.Create(id, SessionInfo{Model: "test/model", WorkDir: "/tmp"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	for _, ev := range events {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	return writer
}

func TestStoreRoundTrip(t *testing.T) {
	events := []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"write the file"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"I write it."},
			Usage:  &Usage{Input: 120, Output: 30},
		}},
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:    "call-1",
			Name:  "write_file",
			Input: map[string]any{"path": "out.txt", "content": "hello"},
		}},
		{Type: EventToolResult, Tool: &ToolInfo{
			ID:     "call-1",
			Name:   "write_file",
			Output: "wrote out.txt (5 bytes)",
		}},
	}

	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", events)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// The session_start event opens the transcript and the
	// session_end event closes it, so the transcript holds two more
	// events than the list above.
	if len(transcript.Events) != len(events)+2 {
		t.Fatalf("the transcript holds %d events, want %d", len(transcript.Events), len(events)+2)
	}

	for i, want := range events {
		got := transcript.Events[i+1]
		if got.Type != want.Type {
			t.Errorf("event %d has the type %q, want %q", i, got.Type, want.Type)
		}
		if got.Seq != i+2 {
			t.Errorf("event %d has the sequence %d, want %d", i, got.Seq, i+2)
		}
		if got.Time.IsZero() {
			t.Errorf("event %d has no time", i)
		}
	}

	tool := transcript.Events[3].Tool
	if tool == nil {
		t.Fatal("the tool call event carries no tool")
	}
	if tool.ID != "call-1" || tool.Name != "write_file" {
		t.Errorf("the tool call = %+v, want the call the model made", tool)
	}
	if tool.Input["path"] != "out.txt" {
		t.Errorf("the input of the tool call = %v, want the path it was called with", tool.Input)
	}
}

func TestStoreWritesOneJSONObjectPerLine(t *testing.T) {
	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	data, err := os.ReadFile(store.Path("20261122-153000-a3f1"))
	if err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("the transcript holds %d lines, want 3", len(lines))
	}
	for i, line := range lines {
		if !strings.HasPrefix(line, "{") || !strings.HasSuffix(line, "}") {
			t.Errorf("line %d is %q, want one JSON object", i, line)
		}
	}
}

func TestOpenReadsATranscriptCutShortByACrash(t *testing.T) {
	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// A session that dies in the middle of a line leaves the line
	// unfinished: the events before it are intact.
	file, err := os.OpenFile(store.Path("20261122-153000-a3f1"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"type":"user_message","message":{"blo`); err != nil {
		t.Fatal(err)
	}
	file.Close()

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if !transcript.Truncated {
		t.Error("the transcript is not marked as truncated")
	}
	if transcript.Dropped == 0 {
		t.Error("the transcript does not say how much was lost")
	}

	// The events that were written completely are still there.
	var users int
	for _, ev := range transcript.Events {
		if ev.Type == EventUserMessage {
			users++
		}
	}
	if users != 1 {
		t.Errorf("the transcript holds %d user messages, want 1", users)
	}
}

func TestOpenRejectsACorruptTranscript(t *testing.T) {
	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// A hole in the middle of a transcript is corruption, not a crash:
	// the events after it cannot be trusted.
	file, err := os.OpenFile(store.Path("20261122-153000-a3f1"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("this is not json\n"); err != nil {
		t.Fatal(err)
	}
	file.Close()

	if _, err := store.Open("20261122-153000-a3f1"); err == nil {
		t.Fatal("Open returned no error for a corrupt transcript")
	} else if !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("error = %q, want it to say the transcript is corrupt", err)
	}
}

func TestOpenReportsAMissingSession(t *testing.T) {
	store := testStore(t)

	_, err := store.Open("20261122-153000-a3f1")
	if err == nil {
		t.Fatal("Open returned no error for a session that does not exist")
	}
	if !strings.Contains(err.Error(), "a3f1") {
		t.Errorf("error = %q, want it to name the session", err)
	}
}

func TestStoreListAndLatest(t *testing.T) {
	store := testStore(t)

	for _, id := range []string{"20261122-153000-a3f1", "20261122-160000-b2c2", "20261123-090000-c3d3"} {
		writer := writeEvents(t, store, id, nil)
		if err := writer.Close("completed"); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}

	ids, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []string{"20261122-153000-a3f1", "20261122-160000-b2c2", "20261123-090000-c3d3"}
	if len(ids) != len(want) {
		t.Fatalf("List = %v, want %v", ids, want)
	}
	for i, id := range want {
		if ids[i] != id {
			t.Errorf("List[%d] = %q, want %q", i, ids[i], id)
		}
	}

	latest, err := store.Latest()
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if latest != "20261123-090000-c3d3" {
		t.Errorf("Latest = %q, want the most recent session", latest)
	}
}

func TestLatestIsTheSessionThatWasOpenedLast(t *testing.T) {
	store := testStore(t)

	// Two sessions written in the same moment: the file system cannot
	// tell them apart, but the store knows which one it opened last.
	older := writeEvents(t, store, "20261122-153000-a3f1", nil)
	if err := older.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	newer := writeEvents(t, store, "20261122-153000-b2c2", nil)
	if err := newer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	latest, err := store.Latest()
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if latest != "20261122-153000-b2c2" {
		t.Errorf("Latest = %q, want the session that was opened last", latest)
	}
}

func TestLatestFallsBackToTheNewestTranscript(t *testing.T) {
	store := testStore(t)

	older := writeEvents(t, store, "20261122-153000-a3f1", nil)
	if err := older.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	time.Sleep(10 * time.Millisecond)

	newer := writeEvents(t, store, "20261122-153001-b2c2", nil)
	if err := newer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// A store that remembers nothing falls back to the transcript that
	// was written last.
	if err := os.Remove(filepath.Join(store.Dir(), lastSessionFile)); err != nil {
		t.Fatal(err)
	}

	latest, err := store.Latest()
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if latest != "20261122-153001-b2c2" {
		t.Errorf("Latest = %q, want the transcript that was written last", latest)
	}
}

func TestLatestIgnoresARememberedSessionThatIsGone(t *testing.T) {
	store := testStore(t)

	writer := writeEvents(t, store, "20261122-153000-a3f1", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	time.Sleep(10 * time.Millisecond)

	writer = writeEvents(t, store, "20261122-153001-b2c2", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The session the store remembers is gone: the answer it holds is
	// stale, and the newest transcript is the answer.
	if err := os.Remove(store.Path("20261122-153001-b2c2")); err != nil {
		t.Fatal(err)
	}

	latest, err := store.Latest()
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if latest != "20261122-153000-a3f1" {
		t.Errorf("Latest = %q, want the transcript that is left", latest)
	}
}

func TestReopenContinuesTheTranscript(t *testing.T) {
	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	resumed, err := store.Reopen("20261122-153000-a3f1", SessionInfo{Model: "test/model"})
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	if err := resumed.Record(Event{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"again"}}}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := resumed.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// The session continues in its own file: the events of the resumed
	// part follow the events of the part before.
	var starts []Event
	for _, ev := range transcript.Events {
		if ev.Type == EventSessionStart {
			starts = append(starts, ev)
		}
	}
	if len(starts) != 2 {
		t.Fatalf("the transcript holds %d session_start events, want 2", len(starts))
	}
	if starts[0].Session.Resumed {
		t.Error("the first session_start event says the session was resumed")
	}
	if !starts[1].Session.Resumed {
		t.Error("the session_start event of the resumed session does not say it is a resume")
	}
	if starts[1].Session.ID != starts[0].Session.ID {
		t.Errorf("the resumed session has the id %q, want the id of the session it continues (%q)",
			starts[1].Session.ID, starts[0].Session.ID)
	}

	for i, ev := range transcript.Events {
		if ev.Seq != i+1 {
			t.Errorf("event %d has the sequence %d, want %d", i, ev.Seq, i+1)
		}
	}
}

func TestPruneRemovesTheOldestTranscripts(t *testing.T) {
	store := testStore(t)

	var ids []string
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("20261122-15300%d-a3f1", i)
		ids = append(ids, id)

		writer := writeEvents(t, store, id, nil)
		if err := writer.Close("completed"); err != nil {
			t.Fatalf("Close: %v", err)
		}
		// The transcripts are ordered by the time they were written.
		time.Sleep(10 * time.Millisecond)
	}

	removed, err := store.Prune(3, "")
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if removed != 2 {
		t.Errorf("Prune removed %d transcripts, want 2", removed)
	}

	kept, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(kept) != 3 {
		t.Fatalf("the store holds %d transcripts, want 3", len(kept))
	}
	for _, id := range kept {
		if id == ids[0] || id == ids[1] {
			t.Errorf("the transcript %q was not removed", id)
		}
	}
}

func TestPruneNeverRemovesTheOpenSession(t *testing.T) {
	store := testStore(t)

	writer := writeEvents(t, store, "20261122-153000-a3f1", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	time.Sleep(10 * time.Millisecond)

	writer = writeEvents(t, store, "20261122-153001-b2c2", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	time.Sleep(10 * time.Millisecond)

	writer = writeEvents(t, store, "20261122-153002-c3d3", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	time.Sleep(10 * time.Millisecond)

	writer = writeEvents(t, store, "20261122-153003-d4d4", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The open session is the oldest one. It stays, even though it is
	// beyond the count: a running session cannot be pruned under its
	// own feet. The next oldest one goes.
	removed, err := store.Prune(2, "20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if removed != 1 {
		t.Errorf("Prune removed %d transcripts, want 1", removed)
	}

	kept, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(kept) != 3 {
		t.Fatalf("the store holds %d transcripts, want 3", len(kept))
	}
	if kept[0] != "20261122-153000-a3f1" {
		t.Errorf("the store holds %q, want the open session to survive", kept[0])
	}
	if kept[1] != "20261122-153002-c3d3" {
		t.Errorf("the store holds %q, want the transcript that was written next to be gone", kept[1])
	}
}

func TestPruneKeepsEverythingWhenTheCountIsNotPositive(t *testing.T) {
	store := testStore(t)

	for i := 0; i < 3; i++ {
		writer := writeEvents(t, store, fmt.Sprintf("20261122-15300%d-a3f1", i), nil)
		if err := writer.Close("completed"); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}

	removed, err := store.Prune(0, "")
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if removed != 0 {
		t.Errorf("Prune removed %d transcripts, want none", removed)
	}

	removed, err = store.Prune(-1, "")
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if removed != 0 {
		t.Errorf("Prune removed %d transcripts, want none", removed)
	}

	kept, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(kept) != 3 {
		t.Errorf("the store holds %d transcripts, want 3", len(kept))
	}
}

func TestPruneDoesNothingWhenThereIsNothingToRemove(t *testing.T) {
	store := testStore(t)

	writer := writeEvents(t, store, "20261122-153000-a3f1", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	removed, err := store.Prune(10, "")
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if removed != 0 {
		t.Errorf("Prune removed %d transcripts, want none", removed)
	}
}

func TestNewIDIsSortableAndUnique(t *testing.T) {
	now := time.Date(2026, 11, 22, 15, 30, 0, 0, time.Local)

	id := NewID(now)
	if !strings.HasPrefix(id, "20261122-153000-") {
		t.Errorf("the id = %q, want it to start with the timestamp", id)
	}

	// The identifier is short, so two sessions started in the same
	// second can draw the same one. The store is what keeps them
	// apart: a new session that draws a taken identifier draws again.
	store := testStore(t)

	seen := make(map[string]bool)
	for i := 0; i < 50; i++ {
		writer, id, err := store.CreateNew(SessionInfo{})
		if err != nil {
			t.Fatalf("CreateNew: %v", err)
		}
		if seen[id] {
			t.Fatalf("the id %q was handed out twice", id)
		}
		seen[id] = true

		if err := writer.Close("completed"); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}
}

func TestCreateRefusesToOverwriteATranscript(t *testing.T) {
	store := testStore(t)

	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	_, err := store.Create("20261122-153000-a3f1", SessionInfo{})
	if err == nil {
		t.Fatal("Create returned no error for a session that already exists")
	}
	if !errors.Is(err, ErrSessionExists) {
		t.Errorf("error = %q, want it to say the session exists", err)
	}

	// The transcript of the first session is untouched.
	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var users int
	for _, ev := range transcript.Events {
		if ev.Type == EventUserMessage {
			users++
		}
	}
	if users != 1 {
		t.Errorf("the transcript holds %d user messages, want 1", users)
	}
}
