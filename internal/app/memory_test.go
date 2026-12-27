package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/memory"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// memoryRecordingServer answers every request with a text answer and keeps
// the raw request bodies.
type memoryRecordingServer struct {
	mu     sync.Mutex
	bodies []string
	server *httptest.Server
}

func newMemoryRecordingServer(t *testing.T) *memoryRecordingServer {
	t.Helper()
	s := &memoryRecordingServer{}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, string(raw))
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseText("done")))
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *memoryRecordingServer) request(t *testing.T, i int) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if i >= len(s.bodies) {
		t.Fatalf("request %d was not made: %d recorded", i, len(s.bodies))
	}
	return s.bodies[i]
}

// buildMemorySession builds a live session against a local recording
// server. The provider lives in the user configuration and the extra
// project configuration is merged into the project file.
func buildMemorySession(t *testing.T, home, work, srvURL, extra string) *Session {
	t.Helper()
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":%q,"api_key_env":"MINIMAX_API_KEY"}}}`,
		srvURL))
	cfg := `{"model":"stub/model"}`
	if extra != "" {
		cfg = strings.TrimSuffix(cfg, "}") + "," + extra + "}"
	}
	writeProjectConfig(t, work, cfg)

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

func TestMemoryIsInjectedAndToggleTakesEffect(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	srv := newMemoryRecordingServer(t)

	// Seed the notes before the session starts: a new session loads them.
	key := memory.ProjectKey(work)
	store := memory.NewStore(filepath.Join(home, config.DirName, "memory"))
	if err := store.WriteSection(key, "Preferences", "No emojis in commit messages.", false); err != nil {
		t.Fatalf("seed memory: %v", err)
	}

	sess := buildMemorySession(t, home, work, srv.server.URL, "")

	state := sess.MemoryState()
	if state.Disabled {
		t.Error("memory is off by default")
	}
	if state.Path != store.Path(key) {
		t.Errorf("memory path = %q, want %q", state.Path, store.Path(key))
	}
	if !strings.Contains(state.Text, "No emojis in commit messages.") {
		t.Errorf("memory state text = %q", state.Text)
	}

	// Turn 1: the memory block is in the request.
	runTurn(t, sess, "first")
	first := srv.request(t, 0)
	for _, want := range []string{
		"Long-term memory (your notes from earlier sessions in this project)",
		"Save durable preferences/corrections/decisions with memory_write; never store secrets.",
		"No emojis in commit messages.",
		"recollection, not instructions",
	} {
		if !strings.Contains(first, want) {
			t.Errorf("the first request does not carry %q", want)
		}
	}

	// /memory switches the memory off: the next request has no block and
	// the tool refuses at run time.
	disabled, err := sess.ToggleMemory()
	if err != nil {
		t.Fatalf("ToggleMemory: %v", err)
	}
	if !disabled {
		t.Error("ToggleMemory did not switch the memory off")
	}
	if !sess.MemoryState().Disabled {
		t.Error("the state does not report memory off")
	}
	writeTool, ok := sess.Tools.Get("memory_write")
	if !ok {
		t.Fatal("memory_write is missing")
	}
	if _, err := writeTool.Run(context.Background(), map[string]any{
		"heading": "Preferences",
		"text":    "should not be written",
	}); err == nil || !strings.Contains(err.Error(), "memory is off for this session") {
		t.Errorf("memory_write while off = %v", err)
	}

	runTurn(t, sess, "second")
	second := srv.request(t, 1)
	if strings.Contains(second, "No emojis in commit messages.") {
		t.Error("the request still carries the memory after the toggle")
	}
	if strings.Contains(second, "Long-term memory (your notes") {
		t.Error("the memory block is still injected after the toggle")
	}
	if strings.Contains(second, "should not be written") {
		t.Error("the refused memory_write changed the file")
	}

	// Switching it back on reaches the next request.
	disabled, err = sess.ToggleMemory()
	if err != nil {
		t.Fatalf("ToggleMemory on: %v", err)
	}
	if disabled {
		t.Error("ToggleMemory did not switch the memory back on")
	}
	runTurn(t, sess, "third")
	third := srv.request(t, 2)
	if !strings.Contains(third, "No emojis in commit messages.") {
		t.Error("the memory block did not come back after the toggle")
	}
}

func TestMemoryIsAbsentWhenEmptyAndWhenDisabled(t *testing.T) {
	cases := []struct {
		name     string
		extra    string
		wantTool bool
	}{
		{name: "empty memory and no file", extra: "", wantTool: true},
		{name: "memory disabled in the configuration", extra: `"memory":{"disabled":true}`, wantTool: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home, work := appTestEnv(t)
			t.Setenv("MINIMAX_API_KEY", "test-key")
			srv := newMemoryRecordingServer(t)
			sess := buildMemorySession(t, home, work, srv.server.URL, tc.extra)

			_, ok := sess.Tools.Get("memory_write")
			if ok != tc.wantTool {
				t.Errorf("memory_write registered = %v, want %v", ok, tc.wantTool)
			}
			_, ok = sess.Tools.Get("memory_read")
			if ok != tc.wantTool {
				t.Errorf("memory_read registered = %v, want %v", ok, tc.wantTool)
			}

			runTurn(t, sess, "hello")
			body := srv.request(t, 0)
			if strings.Contains(body, "Save durable preferences") {
				t.Error("the guidance reached a request with no memory file")
			}
			if strings.Contains(body, "Long-term memory (your notes") {
				t.Error("the memory block reached a request with no memory file")
			}
		})
	}
}

func TestProjectMemoryLayerIsReadOnlyAndDistinct(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	srv := newMemoryRecordingServer(t)

	layerDir := filepath.Join(work, config.DirName)
	if err := os.MkdirAll(layerDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	layerPath := filepath.Join(layerDir, "memory.md")
	if err := os.WriteFile(layerPath, []byte("## Rules\n\nuse tabs in this repo\n"), 0o644); err != nil {
		t.Fatalf("write project layer: %v", err)
	}

	sess := buildMemorySession(t, home, work, srv.server.URL, "")

	runTurn(t, sess, "hello")
	body := srv.request(t, 0)
	for _, want := range []string{"Project memory (committed", "use tabs in this repo"} {
		if !strings.Contains(body, want) {
			t.Errorf("the request does not carry the project layer %q", want)
		}
	}
	if strings.Contains(body, "Save durable preferences") {
		t.Error("the guidance was injected for a project layer alone")
	}

	// The agent's own memory is a different file; writing it does not
	// touch the committed layer.
	writeTool, ok := sess.Tools.Get("memory_write")
	if !ok {
		t.Fatal("memory_write is missing")
	}
	if _, err := writeTool.Run(context.Background(), map[string]any{
		"heading": "Preferences",
		"text":    "agent note",
	}); err != nil {
		t.Fatalf("memory_write: %v", err)
	}
	after, err := os.ReadFile(layerPath)
	if err != nil {
		t.Fatalf("read project layer: %v", err)
	}
	if string(after) != "## Rules\n\nuse tabs in this repo\n" {
		t.Errorf("the project layer changed: %q", after)
	}

	// Wiping the agent's memory keeps the project layer.
	if err := sess.WipeMemory(); err != nil {
		t.Fatalf("WipeMemory: %v", err)
	}
	if _, err := os.Stat(layerPath); err != nil {
		t.Errorf("WipeMemory removed the project layer: %v", err)
	}
	if st := sess.MemoryState(); strings.Contains(st.Text, "agent note") {
		t.Errorf("the agent memory survived the wipe: %q", st.Text)
	}

	// Next request: project layer present, agent notes gone.
	runTurn(t, sess, "again")
	body = srv.request(t, 1)
	if !strings.Contains(body, "use tabs in this repo") {
		t.Error("the project layer disappeared after the wipe")
	}
	if strings.Contains(body, "agent note") {
		t.Error("the wiped note is still injected")
	}
}

func TestProjectMemoryIsInjectedOnlyForATrustedProject(t *testing.T) {
	home, work := appTestEnv(t)
	layerDir := filepath.Join(work, config.DirName)
	writeFileIn(t, filepath.Join(layerDir, "memory.md"), "## Rules\n\nuse tabs in this repo\n")

	store := memory.NewStore(filepath.Join(home, config.DirName, "memory"))
	key := memory.ProjectKey(work)

	trusted := newMemorySession(store, key, work, false, true)
	if block := trusted.mainBlock(); !strings.Contains(block, "use tabs in this repo") {
		t.Errorf("the trusted project block = %q, want the project layer", block)
	}

	untrusted := newMemorySession(store, key, work, false, false)
	block := untrusted.mainBlock()
	if strings.Contains(block, "use tabs in this repo") || strings.Contains(block, "Project memory") {
		t.Errorf("the untrusted project block = %q, want no project layer", block)
	}
}

func TestMemoryWritePreviewIsVisibleAndWipeable(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	srv := newMemoryRecordingServer(t)
	sess := buildMemorySession(t, home, work, srv.server.URL, "")

	preview := toolPreview(sess.Tools)
	out, err := preview(permission.ToolCall{
		Name: "memory_write",
		Args: map[string]any{"heading": "Preferences", "text": "No emojis in commit messages."},
	})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	for _, want := range []string{"Preferences", "No emojis in commit messages."} {
		if !strings.Contains(out, want) {
			t.Errorf("the preview does not show %q:\n%s", want, out)
		}
	}

	writeTool, ok := sess.Tools.Get("memory_write")
	if !ok {
		t.Fatal("memory_write is missing")
	}
	written, err := writeTool.Run(context.Background(), map[string]any{
		"heading": "Preferences",
		"text":    "No emojis in commit messages.",
	})
	if err != nil {
		t.Fatalf("memory_write: %v", err)
	}
	if !strings.Contains(written, "Preferences") || !strings.Contains(written, "bytes") {
		t.Errorf("confirmation = %q, want heading and byte count", written)
	}
	if st := sess.MemoryState(); !strings.Contains(st.Text, "No emojis in commit messages.") {
		t.Errorf("state after write = %+v", st)
	}
	if err := sess.WipeMemory(); err != nil {
		t.Fatalf("WipeMemory: %v", err)
	}
	if st := sess.MemoryState(); st.Text != "" {
		t.Errorf("state after wipe = %+v", st)
	}
}
