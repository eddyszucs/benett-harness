package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// testTranscript writes a transcript with one exchange in it and returns
// its identifier.
func testTranscript(t *testing.T, home string) string {
	t.Helper()

	store := session.NewStore(filepath.Join(home, config.DirName, "sessions"))
	writer, id, err := store.CreateNew(session.SessionInfo{Model: "minimax/MiniMax-M3.1-Flash"})
	if err != nil {
		t.Fatalf("CreateNew: %v", err)
	}

	events := []session.Event{
		{Type: session.EventUserMessage, Message: &session.MessageInfo{Blocks: []string{"the earlier task"}}},
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{
			Blocks: []string{"the earlier answer"},
			Usage:  &session.Usage{Input: 500, Output: 40},
		}},
	}
	for _, ev := range events {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	return id
}

func TestBuildResumesASession(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	id := testTranscript(t, home)

	sess, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
		Resume:  &id,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	if sess.SessionID != id {
		t.Errorf("the session id = %q, want %q", sess.SessionID, id)
	}

	messages := sess.Loop.Messages()
	if len(messages) != 2 {
		t.Fatalf("the loop holds %d messages, want the two of the transcript", len(messages))
	}
	if !strings.Contains(messages[0].Text(), "the earlier task") {
		t.Errorf("the first message = %q, want the restored task", messages[0].Text())
	}
	if !strings.Contains(messages[1].Text(), "the earlier answer") {
		t.Errorf("the second message = %q, want the restored answer", messages[1].Text())
	}

	// The session knows what it cost and how big its context was.
	usage := sess.Loop.Usage()
	if usage.InputTokens != 500 || usage.OutputTokens != 40 {
		t.Errorf("the usage = %+v, want the accounting of the transcript", usage)
	}
	if got := sess.Loop.ContextTokens(); got != 500 {
		t.Errorf("the context = %d tokens, want 500", got)
	}
}

func TestBuildResumesTheMostRecentSession(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	older := testTranscript(t, home)

	// A second session, started later, is the most recent one.
	store := session.NewStore(filepath.Join(home, config.DirName, "sessions"))
	writer, newer, err := store.CreateNew(session.SessionInfo{Model: "minimax/MiniMax-M3.1-Flash"})
	if err != nil {
		t.Fatalf("CreateNew: %v", err)
	}
	if err := writer.Record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: []string{"the newest task"}},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	empty := ""
	sess, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
		Resume:  &empty,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	if sess.SessionID != newer {
		t.Errorf("the session id = %q, want the most recent one (%q)", sess.SessionID, newer)
	}
	if sess.SessionID == older {
		t.Error("the most recent session is the older one")
	}

	messages := sess.Loop.Messages()
	if len(messages) != 1 {
		t.Fatalf("the loop holds %d messages, want 1", len(messages))
	}
	if !strings.Contains(messages[0].Text(), "the newest task") {
		t.Errorf("the message = %q, want the one of the most recent session", messages[0].Text())
	}
}

func TestBuildReportsAMissingSession(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	missing := "20261122-153000-a3f1"

	_, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
		Resume:  &missing,
	})
	if err == nil {
		t.Fatal("Build returned no error for a session that does not exist")
	}
	if !strings.Contains(err.Error(), missing) {
		t.Errorf("error = %q, want it to name the session", err)
	}
}

func TestBuildStartsANewSession(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	sess, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	if sess.SessionID == "" {
		t.Error("the session has no identifier")
	}
	if len(sess.Loop.Messages()) != 0 {
		t.Errorf("the loop holds %d messages, want none", len(sess.Loop.Messages()))
	}
}
