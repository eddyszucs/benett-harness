package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/trust"
)

// seedSessionAt writes one closed transcript in a chosen working directory.
func seedSessionAt(t *testing.T, store *session.Store, id, prompt, workDir string, when time.Time) {
	t.Helper()

	writer, err := store.Create(id, session.SessionInfo{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: workDir})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := writer.Record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: []string{prompt}},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Record(session.Event{
		Type:    session.EventAssistantMessage,
		Message: &session.MessageInfo{Blocks: []string{"the answer"}},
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

// TestSessionOpenerAppliesTrustFromTheStore pins the trust decision of a
// picked session to the user store for the project of that session: the
// command line's --trust-project belongs to the directory named there and
// must not trust a project chosen from the list, nor prompt for it.
func TestSessionOpenerAppliesTrustFromTheStore(t *testing.T) {
	home, workA := appTestEnv(t)
	workB := t.TempDir()
	restoreWorkDir(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	store := sessionsStore(t, home)
	const id = "20261122-153000-a3f1"
	seedSessionAt(t, store, id, "first task", workB, time.Now())
	before, err := os.ReadFile(store.Path(id))
	if err != nil {
		t.Fatalf("read the transcript: %v", err)
	}
	endsBefore := strings.Count(string(before), string(session.EventSessionEnd))
	writeFileIn(t, filepath.Join(workB, config.DirName, "skills", "review", "SKILL.md"),
		"---\nname: review\ndescription: Review a diff\n---\n\nReview carefully.\n")

	pathsA, err := config.ResolvePaths(workA)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	trustStore := trust.NewStore(pathsA.UserDir)

	// The base options carry the explicit trust of the command line; it
	// applies to workA only.
	base := Options{
		Version:        "test",
		Model:          "minimax/MiniMax-M3.1-Flash",
		WorkDir:        workA,
		TrustProject:   true,
		TrustedProject: true,
	}

	opener := newSessionOpener(context.Background(), base, io.Discard, trustStore, workA)
	opened, err := opener.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if opened.ProjectTrust != "project untrusted" {
		t.Errorf("trust label = %q, want the project untrusted", opened.ProjectTrust)
	}
	if trustStore.IsTrusted(workB) {
		t.Error("opening the session trusted the project in the store")
	}
	for _, skill := range opened.Skills {
		// The embedded default review is always there; the project file
		// of the same name is told apart by its body and must not load.
		if skill.Name == "review" && strings.Contains(skill.Body, "Review carefully.") {
			t.Error("an untrusted project skill was loaded into the tab")
		}
	}
	if opened.Title != "first task" {
		t.Errorf("title = %q, want the title of the transcript", opened.Title)
	}
	if len(opened.History) != 2 {
		t.Errorf("history holds %d messages, want 2", len(opened.History))
	}
	if opened.Close == nil {
		t.Fatal("the opened session has no close function")
	}

	// The close function is idempotent and writes one session_end only.
	opened.Close()
	opened.Close()
	opener.closeAll()
	data, err := os.ReadFile(store.Path(id))
	if err != nil {
		t.Fatalf("read the transcript: %v", err)
	}
	if ends := strings.Count(string(data), string(session.EventSessionEnd)); ends != endsBefore+1 {
		t.Errorf("the transcript holds %d session_end events, want %d", ends, endsBefore+1)
	}

	// A project the user trusted before opens trusted.
	if err := trustStore.Trust(workB); err != nil {
		t.Fatalf("Trust: %v", err)
	}
	opener2 := newSessionOpener(context.Background(), base, io.Discard, trustStore, workA)
	trusted, err := opener2.Open(id)
	if err != nil {
		t.Fatalf("Open trusted: %v", err)
	}
	if trusted.ProjectTrust != "project trusted" {
		t.Errorf("trust label = %q, want the project trusted", trusted.ProjectTrust)
	}
	found := false
	for _, skill := range trusted.Skills {
		if skill.Name == "review" {
			found = true
		}
	}
	if !found {
		t.Error("the trusted project skill was not loaded into the tab")
	}
	trusted.Close()
	opener2.closeAll()
}
