package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// noopSink is an event sink that drops everything: it makes the loop take
// the streaming path of the provider against the test server.
type noopSink struct{}

func (noopSink) TextDelta(string)                                 {}
func (noopSink) ToolCallStarted(string, string)                   {}
func (noopSink) ToolCallDelta(string, string)                     {}
func (noopSink) ToolCallCompleted(string, string, map[string]any) {}
func (noopSink) ToolResult(string, string, string, bool)          {}
func (noopSink) TokenUsage(provider.Usage)                        {}

// sseText builds an Anthropic event stream that answers with text.
func sseText(text string) string {
	lines := []string{
		sseJSON(map[string]any{"type": "message_start", "message": map[string]any{"model": "stub-model", "usage": map[string]any{"input_tokens": 10}}}),
		sseJSON(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}}),
		sseJSON(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}}),
		sseJSON(map[string]any{"type": "content_block_stop", "index": 0}),
		sseJSON(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]any{"output_tokens": 3}}),
		sseJSON(map[string]any{"type": "message_stop"}),
	}
	return strings.Join(lines, "")
}

// sseTool builds an Anthropic event stream that calls one tool.
func sseTool(id, name string, input map[string]any) string {
	raw, err := json.Marshal(input)
	if err != nil {
		panic(err)
	}
	lines := []string{
		sseJSON(map[string]any{"type": "message_start", "message": map[string]any{"model": "stub-model", "usage": map[string]any{"input_tokens": 10}}}),
		sseJSON(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{}}}),
		sseJSON(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(raw)}}),
		sseJSON(map[string]any{"type": "content_block_stop", "index": 0}),
		sseJSON(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use"}, "usage": map[string]any{"output_tokens": 3}}),
		sseJSON(map[string]any{"type": "message_stop"}),
	}
	return strings.Join(lines, "")
}

// sseJSON wraps one SSE data event.
func sseJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return "data: " + string(data) + "\n\n"
}

// scriptedServer answers the requests of a session with a fixed queue of
// responses.
type scriptedServer struct {
	mu        sync.Mutex
	responses []string
	next      int
	server    *httptest.Server
}

// newScriptedServer starts a server with the responses in order.
func newScriptedServer(t *testing.T, responses ...string) *scriptedServer {
	t.Helper()
	s := &scriptedServer{responses: responses}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		body := sseText("done")
		if s.next < len(s.responses) {
			body = s.responses[s.next]
			s.next++
		}
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.server.Close)
	return s
}

// buildRewindSession builds a live session over a test provider. The
// provider lives in the user configuration, outside the checkout.
func buildRewindSession(t *testing.T, home, work string, srv *scriptedServer) *Session {
	t.Helper()
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":%q,"api_key_env":"MINIMAX_API_KEY"}}}`,
		srv.server.URL))
	writeProjectConfig(t, work, `{"model":"stub/model"}`)
	sess, err := Build(Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		PermissionMode: "bypass",
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	sess.Loop.SetSink(noopSink{})
	t.Cleanup(func() { _ = sess.Close("test") })
	return sess
}

// runTurn runs one prompt of the loop and fails the test on an error.
func runTurn(t *testing.T, sess *Session, prompt string) {
	t.Helper()
	if _, err := sess.Loop.Run(context.Background(), prompt); err != nil {
		t.Fatalf("Run %q: %v", prompt, err)
	}
}

// writeFileContent writes a file in the working directory.
func writeFileContent(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// readFileContent reads a file or fails the test.
func readFileContent(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// twoTurnServer scripts a session with two turns: turn 1 writes a.txt with
// "one", turn 2 edits it to "two".
func twoTurnServer(t *testing.T) *scriptedServer {
	t.Helper()
	return newScriptedServer(t,
		sseTool("call-1", "write_file", map[string]any{"path": "a.txt", "content": "one"}),
		sseText("wrote a.txt"),
		sseTool("call-2", "edit_file", map[string]any{"path": "a.txt", "old_string": "one", "new_string": "two"}),
		sseText("edited a.txt"),
	)
}

// TestLiveUndoRedoRoundTrip checks /undo and /redo on a live session.
func TestLiveUndoRedoRoundTrip(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	srv := twoTurnServer(t)
	sess := buildRewindSession(t, home, work, srv)

	runTurn(t, sess, "make a.txt")
	afterFirst := len(sess.Loop.Messages())
	runTurn(t, sess, "edit a.txt to two")
	afterSecond := len(sess.Loop.Messages())
	if got := readFileContent(t, filepath.Join(work, "a.txt")); got != "two" {
		t.Fatalf("a.txt after two turns = %q, want two", got)
	}
	if sess.Loop.UserTurns() != 2 {
		t.Fatalf("user turns = %d, want 2", sess.Loop.UserTurns())
	}

	// Undo the last turn: the file goes back to "one" and the loop loses
	// the second turn.
	res, err := sess.Undo()
	if err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if res.Prompt != "edit a.txt to two" {
		t.Errorf("undone prompt = %q, want the second prompt", res.Prompt)
	}
	if res.Scope != session.ScopeBoth {
		t.Errorf("scope = %q, want both", res.Scope)
	}
	if got := readFileContent(t, filepath.Join(work, "a.txt")); got != "one" {
		t.Errorf("a.txt after undo = %q, want one", got)
	}
	if got := len(sess.Loop.Messages()); got != afterFirst {
		t.Errorf("loop messages after undo = %d, want %d", got, afterFirst)
	}
	if sess.Loop.UserTurns() != 1 {
		t.Errorf("user turns after undo = %d, want 1", sess.Loop.UserTurns())
	}
	if usage := sess.Loop.UsageByModel()["stub/model"]; usage.InputTokens == 0 && usage.OutputTokens == 0 {
		t.Errorf("usage by model after undo = %+v, want the remaining turn attributed to stub/model", sess.Loop.UsageByModel())
	}

	// Redo brings the turn back.
	redone, err := sess.Redo()
	if err != nil {
		t.Fatalf("Redo: %v", err)
	}
	if redone.Prompt != "" {
		t.Errorf("redo prompt = %q, want empty", redone.Prompt)
	}
	if got := readFileContent(t, filepath.Join(work, "a.txt")); got != "two" {
		t.Errorf("a.txt after redo = %q, want two", got)
	}
	if got := len(sess.Loop.Messages()); got != afterSecond {
		t.Errorf("loop messages after redo = %d, want %d", got, afterSecond)
	}
	if sess.Loop.UserTurns() != 2 {
		t.Errorf("user turns after redo = %d, want 2", sess.Loop.UserTurns())
	}

	// A second redo has nothing to do.
	if _, err := sess.Redo(); err == nil {
		t.Error("a second redo returned no error")
	}

	// Undo again and run a new turn: the redo is stale and refused.
	if _, err := sess.Undo(); err != nil {
		t.Fatalf("second Undo: %v", err)
	}
	runTurn(t, sess, "another prompt")
	if _, err := sess.Redo(); err == nil || !strings.Contains(err.Error(), "nothing to redo") {
		t.Errorf("redo after a new turn = %v, want nothing to redo", err)
	}
}

// TestLiveRewindScopes checks the three scopes of RewindTo on a live
// session.
func TestLiveRewindScopes(t *testing.T) {
	tests := []struct {
		name           string
		index          int
		scope          string
		wantPrompt     string
		wantFile       string // "" means the file must not exist
		wantFileExists bool
		wantMessages   int
	}{
		{
			name:           "both to before prompt 2",
			index:          2,
			scope:          session.ScopeBoth,
			wantPrompt:     "edit a.txt to two",
			wantFile:       "one",
			wantFileExists: true,
			wantMessages:   4,
		},
		{
			name:           "both to before prompt 1",
			index:          1,
			scope:          session.ScopeBoth,
			wantPrompt:     "make a.txt",
			wantFileExists: false,
			wantMessages:   0,
		},
		{
			name:           "code only to before prompt 2",
			index:          2,
			scope:          session.ScopeCode,
			wantPrompt:     "edit a.txt to two",
			wantFile:       "one",
			wantFileExists: true,
			wantMessages:   8,
		},
		{
			name:           "conversation only to before prompt 2",
			index:          2,
			scope:          session.ScopeConversation,
			wantPrompt:     "edit a.txt to two",
			wantFile:       "two",
			wantFileExists: true,
			wantMessages:   4,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home, work := appTestEnv(t)
			t.Setenv("MINIMAX_API_KEY", "test-key")
			restoreWorkDir(t)

			srv := twoTurnServer(t)
			sess := buildRewindSession(t, home, work, srv)
			runTurn(t, sess, "make a.txt")
			runTurn(t, sess, "edit a.txt to two")
			if got := len(sess.Loop.Messages()); got != 8 {
				t.Fatalf("messages after two turns = %d, want 8", got)
			}

			res, err := sess.RewindTo(tt.index, tt.scope)
			if err != nil {
				t.Fatalf("RewindTo(%d, %s): %v", tt.index, tt.scope, err)
			}
			if res.Prompt != tt.wantPrompt {
				t.Errorf("prompt = %q, want %q", res.Prompt, tt.wantPrompt)
			}
			if res.Scope != tt.scope {
				t.Errorf("scope = %q, want %q", res.Scope, tt.scope)
			}
			path := filepath.Join(work, "a.txt")
			data, err := os.ReadFile(path)
			if tt.wantFileExists {
				if err != nil {
					t.Fatalf("a.txt missing: %v", err)
				}
				if string(data) != tt.wantFile {
					t.Errorf("a.txt = %q, want %q", data, tt.wantFile)
				}
			} else if !os.IsNotExist(err) {
				t.Errorf("a.txt exists although it did not before prompt 1: %v (%q)", err, data)
			}
			if got := len(sess.Loop.Messages()); got != tt.wantMessages {
				t.Errorf("messages = %d, want %d", got, tt.wantMessages)
			}
			if tt.scope != session.ScopeCode && sess.Loop.UserTurns() != tt.index-1 {
				t.Errorf("user turns = %d, want %d", sess.Loop.UserTurns(), tt.index-1)
			}
		})
	}
}

// TestLiveRewindRefusesABusySession checks that a rewind during a running
// turn is refused before it touches the files or the transcript.
func TestLiveRewindRefusesABusySession(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseText("done")))
	}))
	t.Cleanup(server.Close)

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":%q,"api_key_env":"MINIMAX_API_KEY"}}}`,
		server.URL))
	writeProjectConfig(t, work, `{"model":"stub/model"}`)
	sess, err := Build(Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		PermissionMode: "bypass",
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	sess.Loop.SetSink(noopSink{})
	t.Cleanup(func() { _ = sess.Close("test") })

	done := make(chan error, 1)
	go func() {
		_, runErr := sess.Loop.Run(context.Background(), "the task")
		done <- runErr
	}()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the turn never reached the provider")
	}

	_, err = sess.RewindTo(1, session.ScopeBoth)
	if err == nil || !strings.Contains(err.Error(), "session is busy") {
		t.Errorf("RewindTo while busy = %v, want a session is busy error", err)
	}

	close(release)
	if runErr := <-done; runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
}

// TestLiveRewindRejectsUnknownPrompt checks the bounds of the prompt index.
func TestLiveRewindRejectsUnknownPrompt(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	srv := twoTurnServer(t)
	sess := buildRewindSession(t, home, work, srv)
	runTurn(t, sess, "make a.txt")

	for _, index := range []int{0, 2, -1} {
		if _, err := sess.RewindTo(index, session.ScopeBoth); err == nil {
			t.Errorf("RewindTo(%d) returned no error", index)
		}
	}
	if _, err := sess.RewindTo(1, "sideways"); err == nil {
		t.Error("RewindTo accepted an unknown scope")
	}
	if _, err := sess.Undo(); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if _, err := sess.Undo(); err == nil {
		t.Error("Undo on an empty live conversation returned no error")
	}
}

// TestLiveRewindCapturesSubagentEdit checks that an edit of a subagent is
// snapshotted into the parent turn and undone with it.
func TestLiveRewindCapturesSubagentEdit(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	// An agent definition that may write files.
	agentPath := filepath.Join(work, ".benett", "agents", "editor.md")
	writeFileContent(t, filepath.Dir(agentPath), "editor.md",
		"---\nname: editor\ndescription: Writes files\ntools: [write_file]\n---\n\nWrite the file asked for.\n")

	srv := newScriptedServer(t,
		sseTool("call-1", "task", map[string]any{"agent": "editor", "prompt": "write x.txt"}),
		sseTool("call-2", "write_file", map[string]any{"path": "x.txt", "content": "from subagent"}),
		sseText("child done"),
		sseText("parent done"),
	)
	sess := buildRewindSession(t, home, work, srv)
	runTurn(t, sess, "delegate the write")

	xPath := filepath.Join(work, "x.txt")
	if got := readFileContent(t, xPath); got != "from subagent" {
		t.Fatalf("x.txt after the subagent = %q, want from subagent", got)
	}

	if _, err := sess.Undo(); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if _, err := os.Stat(xPath); !os.IsNotExist(err) {
		t.Errorf("x.txt exists after undoing the parent turn: %v", err)
	}
}

// deleteCheckpointBlob removes the blob of one file from a numbered turn
// checkpoint so the restore of that entry fails.
func deleteCheckpointBlob(t *testing.T, snaps, sessionID string, turn int, path string) {
	t.Helper()
	cpPath := filepath.Join(snaps, "sessions", sessionID, "cp-"+fmt.Sprint(turn)+".json")
	data, err := os.ReadFile(cpPath)
	if err != nil {
		t.Fatalf("read checkpoint: %v", err)
	}
	var stored session.Checkpoint
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("parse checkpoint: %v", err)
	}
	for _, entry := range stored.Files {
		if entry.Path != path {
			continue
		}
		if entry.Blob == "" {
			t.Fatalf("the checkpoint has no blob for %s", path)
		}
		if err := os.Remove(filepath.Join(snaps, "blobs", entry.Blob)); err != nil {
			t.Fatalf("remove blob: %v", err)
		}
		return
	}
	t.Fatalf("the checkpoint does not name %s", path)
}

// TestLiveRewindRollsBackFilesWhenRestoreFails checks that a live rewind
// whose restore fails partway puts the files back to their pre-rewind
// state and records no rewind event.
func TestLiveRewindRollsBackFilesWhenRestoreFails(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	srv := newScriptedServer(t,
		sseTool("call-1", "write_file", map[string]any{"path": "a.txt", "content": "one"}),
		sseTool("call-2", "write_file", map[string]any{"path": "b.txt", "content": "b1"}),
		sseText("wrote a.txt and b.txt"),
		sseTool("call-3", "edit_file", map[string]any{"path": "a.txt", "old_string": "one", "new_string": "two"}),
		sseTool("call-4", "edit_file", map[string]any{"path": "b.txt", "old_string": "b1", "new_string": "b2"}),
		sseText("edited a.txt and b.txt"),
	)
	sess := buildRewindSession(t, home, work, srv)
	runTurn(t, sess, "make a.txt and b.txt")
	runTurn(t, sess, "edit a.txt and b.txt")

	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	deleteCheckpointBlob(t, paths.SnapshotsDir(), sess.SessionID, 2, filepath.Join(work, "b.txt"))
	messagesBefore := len(sess.Loop.Messages())

	_, err = sess.RewindTo(2, session.ScopeBoth)
	if err == nil {
		t.Fatal("RewindTo returned no error although a blob is missing")
	}
	if !strings.Contains(err.Error(), "b.txt") {
		t.Errorf("the error = %q, want it to name b.txt", err)
	}
	if got := readFileContent(t, filepath.Join(work, "a.txt")); got != "two" {
		t.Errorf("a.txt after the failed rewind = %q, want two (rolled back)", got)
	}
	if got := readFileContent(t, filepath.Join(work, "b.txt")); got != "b2" {
		t.Errorf("b.txt after the failed rewind = %q, want b2 (rolled back)", got)
	}
	if got := len(sess.Loop.Messages()); got != messagesBefore {
		t.Errorf("messages after the failed rewind = %d, want %d (unchanged)", got, messagesBefore)
	}
	raw, err := sess.Store.Open(sess.SessionID)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, ev := range raw.Events {
		if ev.Type == session.EventRewind {
			t.Errorf("a failed rewind was recorded in the transcript: %+v", ev)
		}
	}
	if _, ok := session.CanRedo(raw.Events); ok {
		t.Error("a failed rewind left a redo available")
	}
}

// TestOfflineRewindRollsBackFilesWhenRestoreFails checks the same rollback
// on the offline rewind path.
func TestOfflineRewindRollsBackFilesWhenRestoreFails(t *testing.T) {
	home, work := appTestEnv(t)
	store := sessionsStore(t, home)
	id := "20261122-153000-a3f1"
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	snaps := paths.SnapshotsDir()

	writer, err := store.Create(id, session.SessionInfo{Model: "stub/model", WorkDir: work})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, ev := range []session.Event{
		{Type: session.EventUserMessage, Message: &session.MessageInfo{Blocks: []string{"make files"}}},
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{Blocks: []string{"made them"}}},
		{Type: session.EventUserMessage, Message: &session.MessageInfo{Blocks: []string{"change files"}}},
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{Blocks: []string{"changed them"}}},
	} {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	a := filepath.Join(work, "a.txt")
	b := filepath.Join(work, "b.txt")
	writeFileContent(t, work, "a.txt", "a-one")
	writeFileContent(t, work, "b.txt", "b-one")

	cp := session.NewCheckpointer(snaps, id, work)
	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{a, b}); err != nil {
		t.Fatalf("SnapshotPaths turn 1: %v", err)
	}
	cp.EndTurn()
	writeFileContent(t, work, "a.txt", "a-two")
	writeFileContent(t, work, "b.txt", "b-two")

	cp.BeginTurn(2)
	if err := cp.SnapshotPaths([]string{a, b}); err != nil {
		t.Fatalf("SnapshotPaths turn 2: %v", err)
	}
	cp.EndTurn()
	writeFileContent(t, work, "a.txt", "a-three")
	writeFileContent(t, work, "b.txt", "b-three")

	deleteCheckpointBlob(t, snaps, id, 2, b)

	before, err := store.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	beforeCount := len(before.Events)

	if _, err := cli.OfflineRewind(store, paths, id, 2, session.ScopeBoth); err == nil {
		t.Fatal("offlineRewind returned no error although a blob is missing")
	} else if !strings.Contains(err.Error(), b) {
		t.Errorf("the error = %q, want it to name %s", err, b)
	}
	if got := readFileContent(t, a); got != "a-three" {
		t.Errorf("a.txt after the failed rewind = %q, want a-three (rolled back)", got)
	}
	if got := readFileContent(t, b); got != "b-three" {
		t.Errorf("b.txt after the failed rewind = %q, want b-three (rolled back)", got)
	}

	after, err := store.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(after.Events) != beforeCount {
		t.Errorf("events after the failed rewind = %d, want %d (no rewind event)", len(after.Events), beforeCount)
	}
	if _, ok := session.CanRedo(after.Events); ok {
		t.Error("a failed rewind left a redo available")
	}
}

// seedOfflineRewindSession writes a closed two-turn transcript and the
// checkpoints of its two turns: turn 1 added a.txt ("one"), turn 2 changed
// it to "two".
func seedOfflineRewindSession(t *testing.T) (store *session.Store, snaps string, work, id string) {
	t.Helper()
	home, work := appTestEnv(t)
	store = sessionsStore(t, home)
	id = "20261122-153000-a3f1"
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	snaps = paths.SnapshotsDir()

	writer, err := store.Create(id, session.SessionInfo{Model: "stub/model", WorkDir: work})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, ev := range []session.Event{
		{Type: session.EventUserMessage, Message: &session.MessageInfo{Blocks: []string{"make a.txt"}}},
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{Blocks: []string{"made it"}}},
		{Type: session.EventUserMessage, Message: &session.MessageInfo{Blocks: []string{"change a.txt"}}},
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{Blocks: []string{"changed it"}}},
	} {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Turn 1 added a.txt: the checkpoint has existed=false.
	cp := session.NewCheckpointer(snaps, id, work)
	file := filepath.Join(work, "a.txt")
	cp.BeginTurn(1)
	if err := cp.SnapshotPaths([]string{file}); err != nil {
		t.Fatalf("SnapshotPaths turn 1: %v", err)
	}
	cp.EndTurn()
	writeFileContent(t, work, "a.txt", "one")

	// Turn 2 changed a.txt: the checkpoint has the content "one".
	cp.BeginTurn(2)
	if err := cp.SnapshotPaths([]string{file}); err != nil {
		t.Fatalf("SnapshotPaths turn 2: %v", err)
	}
	cp.EndTurn()
	writeFileContent(t, work, "a.txt", "two")

	return store, snaps, work, id
}

// TestOfflineSessionsUndoRedoRewind checks the CLI verbs on a closed
// session, including the live lock guard.
func TestOfflineSessionsUndoRedoRewind(t *testing.T) {
	_, _, work, id := seedOfflineRewindSession(t)
	// appTestEnv moved HOME in the helper; the caller's environment is
	// already set for RunSessions because it resolves paths the same way.
	file := filepath.Join(work, "a.txt")

	var out bytes.Buffer
	if err := cli.RunSessions(&out, work, []string{"undo", id}, cli.SessionsOptions{}); err != nil {
		t.Fatalf("sessions undo: %v", err)
	}
	if got := out.String(); got != "undid "+id+" to before prompt 2\n" {
		t.Errorf("undo output = %q, want the undid line", got)
	}
	if got := readFileContent(t, file); got != "one" {
		t.Errorf("a.txt after undo = %q, want one", got)
	}

	out.Reset()
	if err := cli.RunSessions(&out, work, []string{"redo", id}, cli.SessionsOptions{}); err != nil {
		t.Fatalf("sessions redo: %v", err)
	}
	if got := out.String(); got != "redid "+id+"\n" {
		t.Errorf("redo output = %q, want the redid line", got)
	}
	if got := readFileContent(t, file); got != "two" {
		t.Errorf("a.txt after redo = %q, want two", got)
	}

	// A code-only rewind to before prompt 1 removes a.txt and leaves the
	// conversation alone.
	out.Reset()
	if err := cli.RunSessions(&out, work, []string{"rewind", id, "1"}, cli.SessionsOptions{CodeOnly: true}); err != nil {
		t.Fatalf("sessions rewind --code-only: %v", err)
	}
	if got := out.String(); got != "rewound "+id+" to before prompt 1\n" {
		t.Errorf("rewind output = %q, want the rewound line", got)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("a.txt exists after rewinding to before prompt 1: %v", err)
	}

	// A conversation-only rewind to before prompt 2 restores the first
	// exchange and leaves the files as they are.
	writeFileContent(t, work, "a.txt", "manual")
	out.Reset()
	if err := cli.RunSessions(&out, work, []string{"rewind", id, "2"}, cli.SessionsOptions{ConversationOnly: true}); err != nil {
		t.Fatalf("sessions rewind --conversation-only: %v", err)
	}
	if got := readFileContent(t, file); got != "manual" {
		t.Errorf("a.txt after a conversation-only rewind = %q, want manual", got)
	}
	// The live prompts after the conversation-only rewind are the first one.
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	store := session.NewStore(paths.SessionsDir())
	points, err := store.ForkPoints(id)
	if err != nil {
		t.Fatalf("ForkPoints: %v", err)
	}
	if len(points) != 1 || points[0].Text != "make a.txt" {
		t.Errorf("fork points = %+v, want only the first live prompt", points)
	}

	t.Run("a locked session is refused", func(t *testing.T) {
		writer, err := store.Reopen(id, session.SessionInfo{WorkDir: work})
		if err != nil {
			t.Fatalf("Reopen: %v", err)
		}
		defer func() { _ = writer.Close("test") }()

		var buf bytes.Buffer
		err = cli.RunSessions(&buf, work, []string{"undo", id}, cli.SessionsOptions{})
		if err == nil || !strings.Contains(err.Error(), "live") {
			t.Errorf("undo of a live session = %v, want a live-session error", err)
		}
		err = cli.RunSessions(&buf, work, []string{"redo", id}, cli.SessionsOptions{})
		if err == nil || !strings.Contains(err.Error(), "live") {
			t.Errorf("redo of a live session = %v, want a live-session error", err)
		}
		err = cli.RunSessions(&buf, work, []string{"rewind", id, "1"}, cli.SessionsOptions{})
		if err == nil || !strings.Contains(err.Error(), "live") {
			t.Errorf("rewind of a live session = %v, want a live-session error", err)
		}
	})

	t.Run("usage errors", func(t *testing.T) {
		var buf bytes.Buffer
		cases := []struct {
			args []string
			opts cli.SessionsOptions
		}{
			{args: []string{"rewind", id}, opts: cli.SessionsOptions{}},
			{args: []string{"rewind", id, "zero"}, opts: cli.SessionsOptions{}},
			{args: []string{"rewind", id, "1", "extra"}, opts: cli.SessionsOptions{}},
			{args: []string{"undo"}, opts: cli.SessionsOptions{}},
			{args: []string{"redo", id, id}, opts: cli.SessionsOptions{}},
			{args: []string{"undo", id}, opts: cli.SessionsOptions{CodeOnly: true}},
			{args: []string{"undo", id}, opts: cli.SessionsOptions{ConversationOnly: true}},
			{args: []string{"rewind", id, "1"}, opts: cli.SessionsOptions{CodeOnly: true, ConversationOnly: true}},
		}
		for _, tc := range cases {
			err := cli.RunSessions(&buf, work, tc.args, tc.opts)
			if err == nil || !strings.Contains(err.Error(), "usage") {
				t.Errorf("cli.RunSessions(%v, %+v) = %v, want a usage error", tc.args, tc.opts, err)
			}
		}
	})

	t.Run("nothing to redo and no such prompt", func(t *testing.T) {
		var buf bytes.Buffer
		// The conversation-only rewind left a redo available: the first
		// redo succeeds and the second has nothing to redo.
		if err := cli.RunSessions(&buf, work, []string{"redo", id}, cli.SessionsOptions{}); err != nil {
			t.Fatalf("redo of the conversation-only rewind: %v", err)
		}
		if err := cli.RunSessions(&buf, work, []string{"redo", id}, cli.SessionsOptions{}); err == nil {
			t.Error("a second redo returned no error")
		}
		err := cli.RunSessions(&buf, work, []string{"rewind", id, "99"}, cli.SessionsOptions{})
		if err == nil || !strings.Contains(err.Error(), "no such prompt") {
			t.Errorf("rewind past the prompts = %v, want no such prompt", err)
		}
	})
}
