package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// storeOverAFile returns a store whose directory is a file.
//
// Every operation that needs the directory fails then, and the store has to
// say so instead of writing somewhere else.
func storeOverAFile(t *testing.T) *Store {
	t.Helper()

	path := filepath.Join(t.TempDir(), "sessions")
	if err := os.WriteFile(path, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write the blocker: %v", err)
	}
	return NewStore(path)
}

// TestTheRotationOfTheTranscripts checks which transcripts survive a
// rotation.
//
// The oldest transcripts go first, and the session that is open is never
// one of them: a running session cannot be pruned under its own feet.
func TestTheRotationOfTheTranscripts(t *testing.T) {
	ids := []string{
		"20261122-153000-a3f1",
		"20261122-153001-b2c2",
		"20261122-153002-c3d3",
		"20261122-153003-d4d4",
		"20261122-153004-e5e5",
	}

	tests := []struct {
		name    string
		keep    int
		protect string
		want    []string
	}{
		{
			name: "the two oldest transcripts go",
			keep: 3,
			want: ids[2:],
		},
		{
			name: "every transcript but the newest goes",
			keep: 1,
			want: ids[4:],
		},
		{
			name: "nothing goes when they all fit",
			keep: 5,
			want: ids,
		},
		{
			name:    "the open session stays",
			keep:    2,
			protect: ids[0],
			want:    []string{ids[0], ids[3], ids[4]},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := testStore(t)

			for _, id := range ids {
				writer := writeEvents(t, store, id, nil)
				if err := writer.Close("completed"); err != nil {
					t.Fatalf("Close: %v", err)
				}
				// The transcripts are ordered by the time they were
				// written.
				time.Sleep(10 * time.Millisecond)
			}

			removed, err := store.Prune(tt.keep, tt.protect)
			if err != nil {
				t.Fatalf("Prune: %v", err)
			}
			if removed != len(ids)-len(tt.want) {
				t.Errorf("the rotation removed %d transcripts, want %d", removed, len(ids)-len(tt.want))
			}

			kept, err := store.List()
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if len(kept) != len(tt.want) {
				t.Fatalf("the store holds %v, want %v", kept, tt.want)
			}
			for i, id := range tt.want {
				if kept[i] != id {
					t.Errorf("the store holds %v, want %v", kept, tt.want)
				}
			}
		})
	}
}

// TestStoreReportsAFailureOfTheDirectory checks that a store that cannot
// create its directory says so, and names the directory it could not
// create.
func TestStoreReportsAFailureOfTheDirectory(t *testing.T) {
	store := storeOverAFile(t)

	_, err := store.Create("20261122-153000-a3f1", SessionInfo{})
	if err == nil {
		t.Fatal("Create returned no error for a store whose directory is a file")
	}
	if !strings.Contains(err.Error(), "sessions directory") {
		t.Errorf("error = %q, want it to name the sessions directory", err)
	}
}

// TestCreateReportsTheFailuresOfTheIdentifier checks the failures of a
// session that is created: an empty identifier and a transcript that cannot
// be written.
func TestCreateReportsTheFailuresOfTheIdentifier(t *testing.T) {
	tests := []struct {
		name    string
		id      string
		wantErr string
	}{
		{
			name:    "an empty identifier",
			id:      "",
			wantErr: "id of a new session is empty",
		},
		{
			// The identifier becomes the name of the transcript, so an
			// identifier with a separator in it asks for a file in a
			// directory that was never made.
			name:    "a transcript that cannot be written",
			id:      "nested/session",
			wantErr: "create the transcript",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := testStore(t)

			_, err := store.Create(tt.id, SessionInfo{})
			if err == nil {
				t.Fatalf("Create(%q) returned no error", tt.id)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to say %q", err, tt.wantErr)
			}
		})
	}
}

// TestRememberReportsAFailure checks that the file that remembers the
// session that was opened last reports a failure instead of losing it
// silently.
func TestRememberReportsAFailure(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, dir string)
		wantErr string
	}{
		{
			name: "the sessions directory cannot be created",
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, "sessions"), []byte("not a directory"), 0o600); err != nil {
					t.Fatalf("write the blocker: %v", err)
				}
			},
			wantErr: "sessions directory",
		},
		{
			name: "the file of the last session cannot be written",
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				// The file is a directory: the store cannot write the
				// identifier into it.
				if err := os.MkdirAll(filepath.Join(dir, "sessions", lastSessionFile), 0o755); err != nil {
					t.Fatalf("create the blocker: %v", err)
				}
			},
			wantErr: "remember the last session",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			tt.prepare(t, base)
			store := NewStore(filepath.Join(base, "sessions"))

			err := store.Remember("20261122-153000-a3f1")
			if err == nil {
				t.Fatal("Remember returned no error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to say %q", err, tt.wantErr)
			}
		})
	}
}

// TestLatestIgnoresAnEmptyRememberFile checks that a store whose file of
// the last session is empty falls back to the newest transcript.
//
// The file is written by the store and read by the store, so an empty one
// means a store that was interrupted while it was written.
func TestLatestIgnoresAnEmptyRememberFile(t *testing.T) {
	store := testStore(t)

	writer := writeEvents(t, store, "20261122-153000-a3f1", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir(), lastSessionFile), []byte("  \n"), 0o600); err != nil {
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

// TestCreateNewReportsAFailureThatIsNotATakenIdentifier checks that a new
// session reports a failure of the store instead of drawing an identifier
// again.
//
// An identifier is drawn again only when it is taken. Any other failure is
// a failure of the store, and drawing ten identifiers would hide it.
func TestCreateNewReportsAFailureThatIsNotATakenIdentifier(t *testing.T) {
	store := storeOverAFile(t)

	_, _, err := store.CreateNew(SessionInfo{})
	if err == nil {
		t.Fatal("CreateNew returned no error for a store whose directory is a file")
	}
	if !strings.Contains(err.Error(), "sessions directory") {
		t.Errorf("error = %q, want it to name the sessions directory", err)
	}
}

// TestReopenReportsTheFailuresOfTheSession checks the failures of a session
// that is continued.
func TestReopenReportsTheFailuresOfTheSession(t *testing.T) {
	tests := []struct {
		name    string
		id      string
		wantErr string
	}{
		{
			name:    "an empty identifier",
			id:      "",
			wantErr: "id of the session to resume is empty",
		},
		{
			name:    "a session that does not exist",
			id:      "20261122-153000-a3f1",
			wantErr: "no session",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := testStore(t)

			_, err := store.Reopen(tt.id, SessionInfo{})
			if err == nil {
				t.Fatalf("Reopen(%q) returned no error", tt.id)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to say %q", err, tt.wantErr)
			}
		})
	}
}

// TestOpenReportsTheFailuresOfTheIdentifier checks that an empty
// identifier is refused: it would name the transcript of the directory
// itself.
func TestOpenReportsTheFailuresOfTheIdentifier(t *testing.T) {
	store := testStore(t)

	_, err := store.Open("")
	if err == nil {
		t.Fatal("Open returned no error for an empty identifier")
	}
	if !strings.Contains(err.Error(), "id of the session to open is empty") {
		t.Errorf("error = %q, want it to say the identifier is empty", err)
	}
}

// TestOpenReportsATranscriptThatCannotBeRead checks that a transcript that
// cannot be read is an error and not an empty transcript.
//
// An empty transcript would look like a session that said nothing, and the
// model would be told that the conversation is empty.
func TestOpenReportsATranscriptThatCannotBeRead(t *testing.T) {
	store := testStore(t)

	// The transcript is a directory: it can be opened and it cannot be
	// read.
	if err := os.MkdirAll(store.Path("20261122-153000-a3f1"), 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := store.Open("20261122-153000-a3f1")
	if err == nil {
		t.Fatal("Open returned no error for a transcript that cannot be read")
	}
	if !strings.Contains(err.Error(), "read the transcript") {
		t.Errorf("error = %q, want it to say the transcript cannot be read", err)
	}
}

// unreadableDir returns a path that no file system can list.
//
// A NUL byte in a path is refused by every system, and the refusal is not
// a missing file: the store has to report it as a failure and not as an
// empty list of sessions.
func unreadableDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "not\x00a-directory")
}

// TestListReportsAFailure checks that a store that cannot list its
// sessions says so.
func TestListReportsAFailure(t *testing.T) {
	store := NewStore(unreadableDir(t))

	_, err := store.List()
	if err == nil {
		t.Fatal("List returned no error for a store whose directory is a file")
	}
	if !strings.Contains(err.Error(), "list the sessions") {
		t.Errorf("error = %q, want it to say the sessions cannot be listed", err)
	}
}

// TestListSkipsWhatIsNotATranscript checks that only the transcripts are
// listed.
//
// The directory holds the file of the last session and the transcripts, and
// only the transcripts are sessions.
func TestListSkipsWhatIsNotATranscript(t *testing.T) {
	store := testStore(t)

	writer := writeEvents(t, store, "20261122-153000-a3f1", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir(), "notes.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(store.Dir(), "archive"), 0o755); err != nil {
		t.Fatal(err)
	}

	ids, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(ids) != 1 || ids[0] != "20261122-153000-a3f1" {
		t.Errorf("List = %v, want the one transcript", ids)
	}
}

// TestListOfAStoreWithoutSessions checks that a store that was never used
// lists nothing and does not fail.
//
// The directory of a first run does not exist yet, and that is not an
// error.
func TestListOfAStoreWithoutSessions(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sessions"))

	ids, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(ids) != 0 {
		t.Errorf("List = %v, want nothing", ids)
	}
}

// TestPruneReportsAFailure checks that a store that cannot list its
// sessions says so instead of claiming that it removed nothing.
func TestPruneReportsAFailure(t *testing.T) {
	store := NewStore(unreadableDir(t))

	_, err := store.Prune(1, "")
	if err == nil {
		t.Fatal("Prune returned no error for a store whose directory is a file")
	}
	if !strings.Contains(err.Error(), "list the sessions") {
		t.Errorf("error = %q, want it to say the sessions cannot be listed", err)
	}
}

// TestPruneOfAStoreWithoutSessions checks that pruning a store that was
// never used is not a failure.
func TestPruneOfAStoreWithoutSessions(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sessions"))

	removed, err := store.Prune(1, "")
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if removed != 0 {
		t.Errorf("Prune removed %d transcripts, want none", removed)
	}
}

// TestLatestReportsThatThereIsNoSession checks that a store with nothing to
// resume says so, and names the directory it looked in.
func TestLatestReportsThatThereIsNoSession(t *testing.T) {
	store := testStore(t)

	_, err := store.Latest()
	if err == nil {
		t.Fatal("Latest returned no error for a store without a session")
	}
	if !strings.Contains(err.Error(), "no session to resume") {
		t.Errorf("error = %q, want it to say there is no session to resume", err)
	}
}

// TestLatestReportsAFailure checks that a store that cannot list its
// sessions says so.
func TestLatestReportsAFailure(t *testing.T) {
	store := NewStore(unreadableDir(t))

	_, err := store.Latest()
	if err == nil {
		t.Fatal("Latest returned no error for a store whose directory is a file")
	}
	if !strings.Contains(err.Error(), "list the sessions") {
		t.Errorf("error = %q, want it to say the sessions cannot be listed", err)
	}
}

// TestTheWriterRefusesAnEventAfterItIsClosed checks that a closed
// transcript takes no more events.
//
// The session is over: an event that arrives afterwards is a bug of the
// caller, and it is reported instead of being written into a file nobody
// reads any more.
func TestTheWriterRefusesAnEventAfterItIsClosed(t *testing.T) {
	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", nil)
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err := writer.Record(Event{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"late"}}})
	if err == nil {
		t.Fatal("Record returned no error on a closed transcript")
	}
	if !strings.Contains(err.Error(), "transcript is closed") {
		t.Errorf("error = %q, want it to say the transcript is closed", err)
	}
}

// TestClosingTwiceIsNotAFailure checks that a session that is closed twice
// is closed once.
//
// The shutdown of the harness and the end of a session may both close the
// transcript, and the second close is not an error.
func TestClosingTwiceIsNotAFailure(t *testing.T) {
	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", nil)

	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("the second Close returned an error: %v", err)
	}

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	var ends int
	for _, ev := range transcript.Events {
		if ev.Type == EventSessionEnd {
			ends++
		}
	}
	if ends != 1 {
		t.Errorf("the transcript holds %d session_end events, want 1", ends)
	}
}

// TestOpenSkipsTheEmptyLinesOfATranscript checks that an empty line does
// not make a transcript corrupt.
//
// A writer that was interrupted between two events can leave an empty line
// behind, and an empty line is not an event.
func TestOpenSkipsTheEmptyLinesOfATranscript(t *testing.T) {
	store := testStore(t)
	writer := writeEvents(t, store, "20261122-153000-a3f1", []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
	})
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	file, err := os.OpenFile(store.Path("20261122-153000-a3f1"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("\n   \n"); err != nil {
		t.Fatal(err)
	}
	file.Close()

	transcript, err := store.Open("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(transcript.Events) != 3 {
		t.Errorf("the transcript holds %d events, want 3", len(transcript.Events))
	}
}
