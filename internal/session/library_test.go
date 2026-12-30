package session

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// seedTranscript creates and closes a transcript with the events given and
// returns its writer.
func seedTranscript(t *testing.T, store *Store, id string, info SessionInfo, events []Event) {
	t.Helper()

	writer, err := store.Create(id, info)
	if err != nil {
		t.Fatalf("Create(%s): %v", id, err)
	}
	for _, ev := range events {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// setModTime gives a transcript a fixed modification time.
func setModTime(t *testing.T, store *Store, id string, when time.Time) {
	t.Helper()
	if err := os.Chtimes(store.Path(id), when, when); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
}

// TestListSummariesCacheServesRepeatedListings checks the scan
// cache: a second listing (the session picker's per-keystroke
// reload) answers from memory with the same summaries and query
// matches as a cold store, and a metadata write invalidates the
// entry.
func TestListSummariesCacheServesRepeatedListings(t *testing.T) {
	store := testStore(t)
	seedTranscript(t, store, "20261122-153000-a3f1",
		SessionInfo{Model: "m/one", WorkDir: "/work/one"},
		[]Event{
			{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"alpha wording here"}}},
			{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"answer"}}},
		})

	cold := NewStore(store.Dir())
	for _, query := range []string{"", "alpha", "ALPHA", "missing"} {
		want, err := cold.ListSummaries(ListOptions{Query: query, IncludeArchived: true})
		if err != nil {
			t.Fatalf("cold ListSummaries(%q): %v", query, err)
		}
		for attempt := 0; attempt < 2; attempt++ {
			got, err := store.ListSummaries(ListOptions{Query: query, IncludeArchived: true})
			if err != nil {
				t.Fatalf("cached ListSummaries(%q) attempt %d: %v", query, attempt, err)
			}
			if len(got) != len(want) {
				t.Fatalf("query %q attempt %d: %d summaries, want %d", query, attempt, len(got), len(want))
			}
			for i := range want {
				if got[i].ID != want[i].ID || got[i].Title != want[i].Title || got[i].Messages != want[i].Messages {
					t.Errorf("query %q attempt %d entry %d = %+v, want %+v", query, attempt, i, got[i], want[i])
				}
			}
		}
	}

	// A rename appends to the transcript: size and mtime move, the
	// cache entry is invalidated, and the new name is found.
	if err := store.Rename("20261122-153000-a3f1", "beta name"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	got, err := store.ListSummaries(ListOptions{Query: "beta", IncludeArchived: true})
	if err != nil {
		t.Fatalf("ListSummaries after rename: %v", err)
	}
	if len(got) != 1 || got[0].Name != "beta name" {
		t.Errorf("after rename, query beta = %+v, want the renamed session", got)
	}
}

// TestListSummariesCacheIncompleteEntryRescans checks the cap: a
// transcript whose search texts exceed maxCachedSearchBytes is
// cached as a summary only, and a query that matches past the cap
// still finds it by scanning fresh.
func TestListSummariesCacheIncompleteEntryRescans(t *testing.T) {
	store := testStore(t)
	big := strings.Repeat("a", maxCachedSearchBytes+4096) + "needle-at-end"
	seedTranscript(t, store, "20261122-153000-a3f1",
		SessionInfo{Model: "m/one", WorkDir: "/work/one"},
		[]Event{
			{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{big}}},
		})

	for attempt := 0; attempt < 2; attempt++ {
		got, err := store.ListSummaries(ListOptions{Query: "needle-at-end", IncludeArchived: true})
		if err != nil {
			t.Fatalf("ListSummaries attempt %d: %v", attempt, err)
		}
		if len(got) != 1 {
			t.Fatalf("attempt %d: query past the cache cap found %d sessions, want 1", attempt, len(got))
		}
	}
}

func TestListSummariesOrderAndFields(t *testing.T) {
	store := testStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)

	seedTranscript(t, store, "20261122-153000-a3f1",
		SessionInfo{Model: "old/model", WorkDir: "/work/one"},
		[]Event{
			{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"the first prompt"}}},
			{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"answer"}}},
		})
	seedTranscript(t, store, "20261122-160000-b2c2",
		SessionInfo{Model: "new/model", WorkDir: "/work/two"},
		[]Event{
			{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"second task", "ignored block"}}},
			{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"answer"}}},
			{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"third prompt"}}},
		})
	seedTranscript(t, store, "20261123-090000-c3d3",
		SessionInfo{Model: "last/model", WorkDir: "/work/three"},
		[]Event{
			{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"newest"}}},
		})

	setModTime(t, store, "20261122-153000-a3f1", base)
	setModTime(t, store, "20261122-160000-b2c2", base.Add(time.Minute))
	setModTime(t, store, "20261123-090000-c3d3", base.Add(2*time.Minute))

	summaries, err := store.ListSummaries(ListOptions{})
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(summaries) != 3 {
		t.Fatalf("ListSummaries returned %d summaries, want 3", len(summaries))
	}

	wantOrder := []string{"20261123-090000-c3d3", "20261122-160000-b2c2", "20261122-153000-a3f1"}
	for i, id := range wantOrder {
		if summaries[i].ID != id {
			t.Errorf("summary %d has id %q, want %q", i, summaries[i].ID, id)
		}
	}

	second := summaries[1]
	if second.Title != "second task" {
		t.Errorf("Title = %q, want the first block of the first user message", second.Title)
	}
	if second.Messages != 3 {
		t.Errorf("Messages = %d, want the three user and assistant messages", second.Messages)
	}
	if second.Model != "new/model" {
		t.Errorf("Model = %q, want new/model", second.Model)
	}
	if second.WorkDir != "/work/two" {
		t.Errorf("WorkDir = %q, want /work/two", second.WorkDir)
	}
	if !second.Updated.Equal(base.Add(time.Minute)) {
		t.Errorf("Updated = %v, want the transcript modification time", second.Updated)
	}
	if second.Name != "" || second.Archived || second.Pinned {
		t.Errorf("a fresh transcript carries name %q archived %v pinned %v, want none",
			second.Name, second.Archived, second.Pinned)
	}
}

func TestListSummariesSortsByModTimeAndBreaksTiesByID(t *testing.T) {
	store := testStore(t)
	when := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)

	for _, id := range []string{"20261122-153000-a3f1", "20261122-153001-b2c2"} {
		seedTranscript(t, store, id, SessionInfo{}, nil)
		setModTime(t, store, id, when)
	}

	summaries, err := store.ListSummaries(ListOptions{})
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("ListSummaries returned %d summaries, want 2", len(summaries))
	}
	if summaries[0].ID != "20261122-153001-b2c2" || summaries[1].ID != "20261122-153000-a3f1" {
		t.Errorf("order = %s, %s; want the larger id first on a tie", summaries[0].ID, summaries[1].ID)
	}
}

func TestSummaryTitleIsTruncatedAtEightyRunes(t *testing.T) {
	store := testStore(t)
	seedTranscript(t, store, "20261122-153000-a3f1", SessionInfo{}, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{strings.Repeat("a", 100)}}},
	})

	summary, err := store.GetSummary("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	runes := []rune(summary.Title)
	if len(runes) != 80 {
		t.Fatalf("the title has %d runes, want 80", len(runes))
	}
	if runes[79] != '…' {
		t.Errorf("the title ends with %q, want an ellipsis", runes[79])
	}
	if !strings.HasPrefix(summary.Title, strings.Repeat("a", 79)) {
		t.Errorf("the title = %q, want the first 79 runes kept", summary.Title)
	}
}

func TestMetadataNameLatestWinsAndClears(t *testing.T) {
	store := testStore(t)
	id := "20261122-153000-a3f1"
	seedTranscript(t, store, id, SessionInfo{}, nil)

	if err := store.Rename(id, "  first name  "); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := store.Rename(id, "second name"); err != nil {
		t.Fatalf("Rename: %v", err)
	}

	summary, err := store.GetSummary(id)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Name != "second name" {
		t.Errorf("Name = %q, want the latest name", summary.Name)
	}

	if err := store.Rename(id, "   "); err != nil {
		t.Fatalf("Rename to empty: %v", err)
	}
	summary, err = store.GetSummary(id)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Name != "" {
		t.Errorf("Name = %q, want cleared", summary.Name)
	}
}

func TestRenameTrimsAndValidates(t *testing.T) {
	store := testStore(t)
	id := "20261122-153000-a3f1"
	seedTranscript(t, store, id, SessionInfo{}, nil)

	if err := store.Rename(id, "  orders grid refactor  "); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	summary, err := store.GetSummary(id)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Name != "orders grid refactor" {
		t.Errorf("Name = %q, want the trimmed name", summary.Name)
	}

	if err := store.Rename(id, strings.Repeat("x", 201)); err == nil {
		t.Fatal("Rename accepted a name over 200 runes")
	}
	if err := store.Rename(id, "line\nbreak"); err == nil {
		t.Fatal("Rename accepted a newline")
	}
	if err := store.Rename(id, "tab\there"); err == nil {
		t.Fatal("Rename accepted a control character")
	}

	// The refused renames left the stored name alone.
	summary, err = store.GetSummary(id)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Name != "orders grid refactor" {
		t.Errorf("Name = %q after refused renames, want it unchanged", summary.Name)
	}
}

func TestArchivedIsExcludedUnlessAsked(t *testing.T) {
	store := testStore(t)
	visible := "20261122-153000-a3f1"
	hidden := "20261122-153001-b2c2"
	seedTranscript(t, store, visible, SessionInfo{}, nil)
	seedTranscript(t, store, hidden, SessionInfo{}, nil)
	if err := store.SetArchived(hidden, true); err != nil {
		t.Fatalf("SetArchived: %v", err)
	}

	summaries, err := store.ListSummaries(ListOptions{})
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(summaries) != 1 || summaries[0].ID != visible {
		t.Fatalf("ListSummaries = %+v, want only the visible session", summaries)
	}

	summaries, err = store.ListSummaries(ListOptions{IncludeArchived: true})
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("ListSummaries with archived returned %d, want 2", len(summaries))
	}
	var foundArchived bool
	for _, summary := range summaries {
		if summary.ID == hidden {
			foundArchived = summary.Archived
		}
	}
	if !foundArchived {
		t.Error("the archived session is not marked archived")
	}

	if err := store.SetArchived(hidden, false); err != nil {
		t.Fatalf("SetArchived(false): %v", err)
	}
	summaries, err = store.ListSummaries(ListOptions{})
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(summaries) != 2 {
		t.Errorf("ListSummaries after unarchive returned %d, want 2", len(summaries))
	}
}

func TestPinnedToggleLatestWins(t *testing.T) {
	store := testStore(t)
	id := "20261122-153000-a3f1"
	seedTranscript(t, store, id, SessionInfo{}, nil)

	if err := store.SetPinned(id, true); err != nil {
		t.Fatalf("SetPinned: %v", err)
	}
	summary, err := store.GetSummary(id)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if !summary.Pinned || summary.Archived || summary.Name != "" {
		t.Errorf("summary = %+v, want only pinned set", summary)
	}

	if err := store.SetPinned(id, false); err != nil {
		t.Fatalf("SetPinned(false): %v", err)
	}
	summary, err = store.GetSummary(id)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Pinned {
		t.Error("Pinned is still true after unpin")
	}
}

func TestListSummariesSearch(t *testing.T) {
	store := testStore(t)
	seedTranscript(t, store, "20261122-153000-a3f1", SessionInfo{}, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"debug the flaky test"}}},
	})
	seedTranscript(t, store, "20261122-153001-b2c2", SessionInfo{}, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"build the orders grid"}}},
	})
	seedTranscript(t, store, "20261122-153002-c3d3", SessionInfo{}, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"write the readme"}}},
	})
	if err := store.Rename("20261122-153002-c3d3", "Release Notes"); err != nil {
		t.Fatalf("Rename: %v", err)
	}

	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{name: "matches a prompt", query: "FLAKY", want: []string{"20261122-153000-a3f1"}},
		{name: "matches the title", query: "orders grid", want: []string{"20261122-153001-b2c2"}},
		{name: "matches the name", query: "release notes", want: []string{"20261122-153002-c3d3"}},
		{name: "empty query matches all", query: "", want: nil},
		{name: "a miss matches nothing", query: "no such words", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			summaries, err := store.ListSummaries(ListOptions{Query: tt.query})
			if err != nil {
				t.Fatalf("ListSummaries: %v", err)
			}
			if tt.want == nil && tt.query == "" {
				if len(summaries) != 3 {
					t.Fatalf("ListSummaries returned %d, want all 3", len(summaries))
				}
				return
			}
			if len(summaries) != len(tt.want) {
				t.Fatalf("ListSummaries(%q) returned %d summaries, want %d", tt.query, len(summaries), len(tt.want))
			}
			for i, id := range tt.want {
				if summaries[i].ID != id {
					t.Errorf("summary %d = %q, want %q", i, summaries[i].ID, id)
				}
			}
		})
	}
}

func TestSummaryToleratesACorruptTail(t *testing.T) {
	store := testStore(t)
	id := "20261122-153000-a3f1"
	seedTranscript(t, store, id, SessionInfo{Model: "test/model"}, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"the task"}}},
	})

	// A session that died mid-write leaves a partial line at the end.
	file, err := os.OpenFile(store.Path(id), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"type":"assistant_message","message":{"blo`); err != nil {
		t.Fatal(err)
	}
	file.Close()

	summary, err := store.GetSummary(id)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Title != "the task" {
		t.Errorf("Title = %q, want the task before the partial line", summary.Title)
	}
	if summary.Model != "test/model" {
		t.Errorf("Model = %q, want test/model", summary.Model)
	}
	if summary.Messages != 1 {
		t.Errorf("Messages = %d, want 1", summary.Messages)
	}
}

func TestListSummariesSkipsAnUnreadableTranscript(t *testing.T) {
	store := testStore(t)
	readable := "20261122-153000-a3f1"
	oversized := "20261122-153001-b2c2"
	seedTranscript(t, store, readable, SessionInfo{}, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
	})
	seedTranscript(t, store, oversized, SessionInfo{}, nil)

	// A transcript over the read limit cannot be scanned: the listing
	// skips it instead of failing, because one broken file must not hide
	// the rest of the library.
	if err := os.Truncate(store.Path(oversized), maxTranscriptBytes+1); err != nil {
		t.Fatal(err)
	}

	summaries, err := store.ListSummaries(ListOptions{})
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(summaries) != 1 || summaries[0].ID != readable {
		t.Fatalf("ListSummaries = %+v, want only the readable session", summaries)
	}

	if _, err := store.GetSummary(oversized); err == nil {
		t.Error("GetSummary returned no error for an unreadable transcript")
	}
}

func TestMetadataRefusedForALiveOrMissingSession(t *testing.T) {
	store := testStore(t)
	id := "20261122-153000-a3f1"
	seedTranscript(t, store, id, SessionInfo{}, nil)

	// A lock file says the session is live: its metadata cannot be
	// changed beside a running writer.
	lock := store.Path(id) + ".lock"
	if err := os.WriteFile(lock, []byte("1234\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ops := []struct {
		name string
		run  func() error
	}{
		{"rename", func() error { return store.Rename(id, "new name") }},
		{"archive", func() error { return store.SetArchived(id, true) }},
		{"pin", func() error { return store.SetPinned(id, true) }},
		{"delete", func() error { return store.Delete(id) }},
	}
	for _, op := range ops {
		t.Run("locked "+op.name, func(t *testing.T) {
			err := op.run()
			if err == nil {
				t.Fatalf("%s succeeded on a live session", op.name)
			}
			if !strings.Contains(err.Error(), "live") {
				t.Errorf("error = %q, want it to say the session is live", err)
			}
		})
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}

	missing := "20261122-153001-b2c2"
	for _, op := range []struct {
		name string
		run  func() error
	}{
		{"rename missing", func() error { return store.Rename(missing, "x") }},
		{"archive missing", func() error { return store.SetArchived(missing, true) }},
		{"pin missing", func() error { return store.SetPinned(missing, true) }},
		{"delete missing", func() error { return store.Delete(missing) }},
		{"rename invalid", func() error { return store.Rename("../evil", "x") }},
		{"delete invalid", func() error { return store.Delete("nested/session") }},
	} {
		t.Run(op.name, func(t *testing.T) {
			if err := op.run(); err == nil {
				t.Fatalf("%s succeeded", op.name)
			}
		})
	}
}

func TestDeleteRemovesTheTranscript(t *testing.T) {
	store := testStore(t)
	id := "20261122-153000-a3f1"
	seedTranscript(t, store, id, SessionInfo{}, nil)

	if err := store.Delete(id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(store.Path(id)); !os.IsNotExist(err) {
		t.Errorf("the transcript still exists after delete (err = %v)", err)
	}
	if err := store.Delete(id); err == nil {
		t.Error("Delete of a missing session returned no error")
	}
}

func TestMetadataKeepsTheSequenceContiguous(t *testing.T) {
	store := testStore(t)
	id := "20261122-153000-a3f1"
	seedTranscript(t, store, id, SessionInfo{Model: "test/model"}, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
	})

	if err := store.Rename(id, "named"); err != nil {
		t.Fatalf("Rename: %v", err)
	}

	// A resumed session continues from the metadata event.
	writer, err := store.Reopen(id, SessionInfo{Model: "test/model"})
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	if err := writer.Record(Event{
		Type:    EventUserMessage,
		Message: &MessageInfo{Blocks: []string{"again"}},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var metadata int
	for i, ev := range transcript.Events {
		if ev.Seq != i+1 {
			t.Errorf("event %d has the sequence %d, want %d", i, ev.Seq, i+1)
		}
		if ev.Type == EventSessionMetadata {
			metadata++
			if ev.Metadata == nil || ev.Metadata.Name == nil || *ev.Metadata.Name != "named" {
				t.Errorf("metadata event = %+v, want the name", ev.Metadata)
			}
		}
	}
	if metadata != 1 {
		t.Errorf("the transcript holds %d metadata events, want 1", metadata)
	}
}

func TestMetadataDoesNotChangeTheResumedConversation(t *testing.T) {
	store := testStore(t)
	id := "20261122-153000-a3f1"
	seedTranscript(t, store, id, SessionInfo{Model: "test/model"}, []Event{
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
	})

	before, err := store.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	wantMessages := before.Messages()
	wantUsage := before.Usage()

	if err := store.Rename(id, "orders grid refactor"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := store.SetArchived(id, true); err != nil {
		t.Fatalf("SetArchived: %v", err)
	}
	if err := store.SetPinned(id, true); err != nil {
		t.Fatalf("SetPinned: %v", err)
	}

	after, err := store.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := after.Messages(); !reflect.DeepEqual(got, wantMessages) {
		t.Errorf("Messages after metadata = %+v, want %+v", got, wantMessages)
	}
	if got := after.Usage(); got != wantUsage {
		t.Errorf("Usage after metadata = %+v, want %+v", got, wantUsage)
	}
	if after.LastSeq() != before.LastSeq()+3 {
		t.Errorf("LastSeq = %d, want %d", after.LastSeq(), before.LastSeq()+3)
	}
}

func TestPruneSparesArchivedAndPinnedSessions(t *testing.T) {
	ids := []string{
		"20261122-153000-a3f1",
		"20261122-153001-b2c2",
		"20261122-153002-c3d3",
		"20261122-153003-d4d4",
		"20261122-153004-e5e5",
	}
	base := time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC)

	tests := []struct {
		name string
		keep int
		// setup marks the sessions before pruning.
		setup   func(t *testing.T, store *Store)
		want    []string
		removed int
	}{
		{
			name:    "archived and pinned are exempt and take no slot",
			keep:    3,
			setup:   func(t *testing.T, store *Store) { lockStates(t, store, ids[0], false, true, ids[1], true, false) },
			want:    ids,
			removed: 0,
		},
		{
			name:    "the oldest unprotected session goes",
			keep:    2,
			setup:   func(t *testing.T, store *Store) { lockStates(t, store, ids[0], true, false, ids[1], false, true) },
			want:    []string{ids[0], ids[1], ids[3], ids[4]},
			removed: 1,
		},
		{
			name:    "a pinned session is never removed",
			keep:    1,
			setup:   func(t *testing.T, store *Store) { setPinned(t, store, ids[0], true) },
			want:    []string{ids[0], ids[4]},
			removed: 3,
		},
		{
			name:    "an archived session is never removed",
			keep:    1,
			setup:   func(t *testing.T, store *Store) { setArchived(t, store, ids[0], true) },
			want:    []string{ids[0], ids[4]},
			removed: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := testStore(t)
			for i, id := range ids {
				seedTranscript(t, store, id, SessionInfo{}, nil)
				setModTime(t, store, id, base.Add(time.Duration(i)*time.Second))
			}
			tt.setup(t, store)

			removed, err := store.Prune(tt.keep, "")
			if err != nil {
				t.Fatalf("Prune: %v", err)
			}
			if removed != tt.removed {
				t.Errorf("Prune removed %d transcripts, want %d", removed, tt.removed)
			}

			kept, err := store.List()
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if !reflect.DeepEqual(kept, tt.want) {
				t.Errorf("kept = %v, want %v", kept, tt.want)
			}
		})
	}
}

func lockStates(t *testing.T, store *Store, idA string, archived, pinned bool, idB string, archivedB, pinnedB bool) {
	t.Helper()
	setArchived(t, store, idA, archived)
	setPinned(t, store, idA, pinned)
	setArchived(t, store, idB, archivedB)
	setPinned(t, store, idB, pinnedB)
}

func setArchived(t *testing.T, store *Store, id string, archived bool) {
	t.Helper()
	if err := store.SetArchived(id, archived); err != nil {
		t.Fatalf("SetArchived(%s): %v", id, err)
	}
}

func setPinned(t *testing.T, store *Store, id string, pinned bool) {
	t.Helper()
	if err := store.SetPinned(id, pinned); err != nil {
		t.Fatalf("SetPinned(%s): %v", id, err)
	}
}

func TestFindByNameOrID(t *testing.T) {
	store := testStore(t)
	first := "20261122-153000-a3f1"
	second := "20261122-153001-b2c2"
	seedTranscript(t, store, first, SessionInfo{}, nil)
	seedTranscript(t, store, second, SessionInfo{}, nil)
	if err := store.Rename(first, "Orders Grid Refactor"); err != nil {
		t.Fatal(err)
	}

	t.Run("an id resolves to itself", func(t *testing.T) {
		got, err := store.FindByNameOrID(first)
		if err != nil {
			t.Fatalf("FindByNameOrID: %v", err)
		}
		if got != first {
			t.Errorf("resolved %q, want %q", got, first)
		}
	})

	t.Run("a name matches case-insensitively", func(t *testing.T) {
		got, err := store.FindByNameOrID("orders grid refactor")
		if err != nil {
			t.Fatalf("FindByNameOrID: %v", err)
		}
		if got != first {
			t.Errorf("resolved %q, want %q", got, first)
		}
	})

	t.Run("an archived session is still found", func(t *testing.T) {
		if err := store.SetArchived(first, true); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := store.SetArchived(first, false); err != nil {
				t.Fatal(err)
			}
		}()
		got, err := store.FindByNameOrID("ORDERS GRID REFACTOR")
		if err != nil {
			t.Fatalf("FindByNameOrID: %v", err)
		}
		if got != first {
			t.Errorf("resolved %q, want %q", got, first)
		}
	})

	t.Run("an unknown name is not found", func(t *testing.T) {
		_, err := store.FindByNameOrID("nothing like this")
		if err == nil {
			t.Fatal("FindByNameOrID returned no error for an unknown name")
		}
		if !strings.Contains(err.Error(), "no session named") {
			t.Errorf("error = %q, want it to say no session has that name", err)
		}
	})

	t.Run("two sessions with one name are ambiguous", func(t *testing.T) {
		if err := store.Rename(second, "orders grid refactor"); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := store.Rename(second, ""); err != nil {
				t.Fatal(err)
			}
		}()
		_, err := store.FindByNameOrID("orders grid refactor")
		if err == nil {
			t.Fatal("FindByNameOrID returned no error for an ambiguous name")
		}
		for _, want := range []string{"2 sessions", first, second} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q, want it to contain %q", err, want)
			}
		}
	})
}
