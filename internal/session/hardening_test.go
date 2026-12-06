package session

import (
	"strings"
	"testing"
)

func TestSessionIDIsAFileNameNotAPath(t *testing.T) {
	store := testStore(t)
	for _, id := range []string{"../secret", "nested/session", "session", ""} {
		if _, err := store.Open(id); err == nil {
			t.Errorf("Open(%q) accepted an invalid id", id)
		}
		if _, err := store.Create(id, SessionInfo{}); err == nil {
			t.Errorf("Create(%q) accepted an invalid id", id)
		}
	}
}

func TestLatestForPrefersTheWorkdir(t *testing.T) {
	store := testStore(t)
	first := "20261122-153000-a3f1"
	second := "20261122-153001-b2c2"
	workOne := t.TempDir()
	workTwo := t.TempDir()
	for _, entry := range []struct {
		id string
		wd string
	}{
		{first, workOne},
		{second, workTwo},
	} {
		writer, err := store.Create(entry.id, SessionInfo{WorkDir: entry.wd})
		if err != nil {
			t.Fatalf("Create(%s): %v", entry.id, err)
		}
		if err := writer.Close("completed"); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.LatestFor(workOne)
	if err != nil {
		t.Fatalf("LatestFor: %v", err)
	}
	if got != first {
		t.Errorf("LatestFor(workOne) = %q, want %q", got, first)
	}
	got, err = store.LatestFor(workTwo)
	if err != nil {
		t.Fatalf("LatestFor(two): %v", err)
	}
	if got != second {
		t.Errorf("LatestFor(workTwo) = %q, want %q", got, second)
	}
}

func TestLockPreventsTwoWriters(t *testing.T) {
	store := testStore(t)
	id := "20261122-153000-a3f1"
	writer, err := store.Create(id, SessionInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Reopen(id, SessionInfo{}); err == nil {
		t.Fatal("a second writer opened the same transcript")
	} else if !strings.Contains(err.Error(), "another process") {
		t.Errorf("error = %q, want it to name the lock", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatal(err)
	}
	writer, err = store.Reopen(id, SessionInfo{})
	if err != nil {
		t.Fatalf("Reopen after Close: %v", err)
	}
	_ = writer.Close("completed")
}

func TestContextAfterACompactionIsUnknown(t *testing.T) {
	transcript := &Transcript{Events: []Event{
		{Type: EventAssistantMessage, Message: &MessageInfo{Usage: &Usage{Input: 100}}},
		{Type: EventCompaction, Compaction: &CompactionInfo{Summary: "summary", Replaced: 2, Kept: 1}},
	}}
	if got := transcript.ContextTokens(); got != 0 {
		t.Errorf("context after compaction = %d, want 0/unknown", got)
	}
	transcript.Events = append(transcript.Events, Event{
		Type: EventAssistantMessage, Message: &MessageInfo{Usage: &Usage{Input: 25}},
	})
	if got := transcript.ContextTokens(); got != 25 {
		t.Errorf("context after a new call = %d, want 25", got)
	}
}
