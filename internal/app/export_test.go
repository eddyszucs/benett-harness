package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/session"
)

// seedExportSession writes a closed transcript with a tool exchange and a
// name, so the export verbs have something to export.
func seedExportSession(t *testing.T, store *session.Store, id, workDir string) {
	t.Helper()

	writer, err := store.Create(id, session.SessionInfo{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: workDir,
		Version: "v0.1.0-dev",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	events := []session.Event{
		{Type: session.EventUserMessage, Message: &session.MessageInfo{Blocks: []string{"create the file"}}},
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{Blocks: []string{"creating it"}}},
		{Type: session.EventToolCall, Tool: &session.ToolInfo{
			ID:    "call-1",
			Name:  "write_file",
			Input: map[string]any{"path": "out.txt"},
		}},
		{Type: session.EventToolResult, Tool: &session.ToolInfo{
			ID:     "call-1",
			Name:   "write_file",
			Output: "wrote out.txt",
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
	if err := store.Rename(id, "Orders Grid"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
}

func TestRunSessionsExportMarkdown(t *testing.T) {
	home, work := appTestEnv(t)
	store := sessionsStore(t, home)
	src := "20261122-153000-a3f1"
	seedExportSession(t, store, src, work)

	var out bytes.Buffer
	if err := RunSessions(&out, work, []string{"export", src}, SessionsOptions{}); err != nil {
		t.Fatalf("RunSessions export: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"# Orders Grid",
		"- Session: " + src,
		"Scrubbed for known credential patterns",
		"## User",
		"## Assistant",
		"### Tool call: write_file",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the Markdown export does not contain %q:\n%s", want, got)
		}
	}

	// The session resolves by name too.
	out.Reset()
	if err := RunSessions(&out, work, []string{"export", "orders grid"}, SessionsOptions{}); err != nil {
		t.Fatalf("RunSessions export by name: %v", err)
	}
	if !strings.Contains(out.String(), "# Orders Grid") {
		t.Errorf("the export by name does not carry the title:\n%s", out.String())
	}

	t.Run("no-tools leaves the tool exchanges out", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunSessions(&out, work, []string{"export", src}, SessionsOptions{NoTools: true}); err != nil {
			t.Fatalf("RunSessions export --no-tools: %v", err)
		}
		got := out.String()
		if strings.Contains(got, "write_file") || strings.Contains(got, "Tool call") || strings.Contains(got, "Tool result") {
			t.Errorf("the export without tools still names the tools:\n%s", got)
		}
		for _, want := range []string{"create the file", "creating it"} {
			if !strings.Contains(got, want) {
				t.Errorf("the export without tools lost the conversation %q:\n%s", want, got)
			}
		}
	})
}

func TestRunSessionsExportJSON(t *testing.T) {
	home, work := appTestEnv(t)
	store := sessionsStore(t, home)
	src := "20261122-153000-a3f1"
	seedExportSession(t, store, src, work)

	var out bytes.Buffer
	if err := RunSessions(&out, work, []string{"export", src}, SessionsOptions{JSON: true}); err != nil {
		t.Fatalf("RunSessions export json: %v", err)
	}
	var got session.Export
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("the JSON export does not parse: %v\n%s", err, out.String())
	}
	if got.Format != session.ExportFormat || got.Version != 1 {
		t.Errorf("format/version = %q/%d, want %q/1", got.Format, got.Version, session.ExportFormat)
	}
	if got.Source.ID != src || got.Source.Name != "Orders Grid" || got.Source.Model != "minimax/MiniMax-M3.1-Flash" {
		t.Errorf("source = %+v, want the metadata of the session", got.Source)
	}
	var toolCall bool
	for _, ev := range got.Events {
		if ev.Type == session.EventToolCall {
			toolCall = true
		}
	}
	if !toolCall {
		t.Error("the JSON export holds no tool call")
	}

	// --json with --no-tools leaves the tool events out of the document.
	out.Reset()
	if err := RunSessions(&out, work, []string{"export", src}, SessionsOptions{JSON: true, NoTools: true}); err != nil {
		t.Fatalf("RunSessions export json --no-tools: %v", err)
	}
	got = session.Export{}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("the JSON export does not parse: %v\n%s", err, out.String())
	}
	for _, ev := range got.Events {
		if ev.Type == session.EventToolCall || ev.Type == session.EventToolResult {
			t.Errorf("the JSON export without tools holds a %s event", ev.Type)
		}
	}
}

func TestRunSessionsExportOutWritesAFile(t *testing.T) {
	home, work := appTestEnv(t)
	store := sessionsStore(t, home)
	src := "20261122-153000-a3f1"
	seedExportSession(t, store, src, work)

	path := filepath.Join(t.TempDir(), "session.md")
	var out bytes.Buffer
	if err := RunSessions(&out, work, []string{"export", src}, SessionsOptions{Out: path}); err != nil {
		t.Fatalf("RunSessions export --out: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the export file: %v", err)
	}
	if !strings.HasPrefix(string(data), "# Orders Grid") {
		t.Errorf("the export file starts with %q, want the title", string(data[:min(40, len(data))]))
	}
	wantLine := "wrote " + path + " (" + strconv.Itoa(len(data)) + " bytes)\n"
	if out.String() != wantLine {
		t.Errorf("stdout = %q, want %q", out.String(), wantLine)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("export file mode = %v, want 0600", info.Mode().Perm())
		}
	}
}

func TestRunSessionsImportRoundTrip(t *testing.T) {
	home, work := appTestEnv(t)
	store := sessionsStore(t, home)
	src := "20261122-153000-a3f1"
	seedExportSession(t, store, src, work)

	path := filepath.Join(t.TempDir(), "session.json")
	var out bytes.Buffer
	if err := RunSessions(&out, work, []string{"export", src}, SessionsOptions{JSON: true, Out: path}); err != nil {
		t.Fatalf("RunSessions export: %v", err)
	}

	out.Reset()
	if err := RunSessions(&out, work, []string{"import", path}, SessionsOptions{}); err != nil {
		t.Fatalf("RunSessions import: %v", err)
	}
	line := out.String()
	if strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		t.Fatalf("import output = %q, want one line", line)
	}
	prefix := "imported " + path + " -> "
	if !strings.HasPrefix(line, prefix) {
		t.Fatalf("import output = %q, want %q<new-id>", line, prefix)
	}
	newID := strings.TrimSuffix(strings.TrimPrefix(line, prefix), "\n")
	if !session.ValidID(newID) || newID == src {
		t.Fatalf("imported id = %q, want a fresh valid id", newID)
	}

	// show finds the import and it carries the name and the conversation.
	out.Reset()
	if err := RunSessions(&out, work, []string{"show", newID}, SessionsOptions{JSON: true}); err != nil {
		t.Fatalf("RunSessions show imported: %v", err)
	}
	var summary session.Summary
	if err := json.Unmarshal(out.Bytes(), &summary); err != nil {
		t.Fatalf("show JSON does not parse: %v\n%s", err, out.String())
	}
	if summary.ID != newID || summary.Name != "Orders Grid" || summary.Messages != 2 {
		t.Errorf("imported summary = %+v, want the imported name and the two messages", summary)
	}

	// Missing or unreadable files are operational errors, not usage errors.
	err := RunSessions(&out, work, []string{"import", filepath.Join(t.TempDir(), "missing.json")}, SessionsOptions{})
	if err == nil {
		t.Fatal("import of a missing file returned no error")
	}
	if errors.Is(err, ErrSessionsUsage) {
		t.Errorf("error = %q, want an operational error", err)
	}

	// A file that is not an export is refused by the store.
	bad := filepath.Join(t.TempDir(), "bad.json")
	if writeErr := os.WriteFile(bad, []byte(`{"format":"other","version":1}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	err = RunSessions(&out, work, []string{"import", bad}, SessionsOptions{})
	if err == nil {
		t.Fatal("import of a foreign document returned no error")
	}
	if errors.Is(err, ErrSessionsUsage) {
		t.Errorf("error = %q, want an operational error", err)
	}
	if !strings.Contains(err.Error(), "not a benett session export") {
		t.Errorf("error = %q, want the format refusal", err)
	}
}

func TestRunSessionsExportImportUsageErrors(t *testing.T) {
	_, work := appTestEnv(t)

	cases := []struct {
		name string
		args []string
		opts SessionsOptions
	}{
		{name: "export without a target", args: []string{"export"}},
		{name: "export with two targets", args: []string{"export", "a", "b"}},
		{name: "import without a file", args: []string{"import"}},
		{name: "import with two files", args: []string{"import", "a", "b"}},
		{name: "--out with list", args: []string{"list"}, opts: SessionsOptions{Out: "out.md"}},
		{name: "--out with import", args: []string{"import", "file.json"}, opts: SessionsOptions{Out: "out.md"}},
		{name: "--no-tools with show", args: []string{"show", "x"}, opts: SessionsOptions{NoTools: true}},
		{name: "--no-tools with no verb", args: nil, opts: SessionsOptions{NoTools: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := RunSessions(&out, work, tc.args, tc.opts)
			if err == nil {
				t.Fatal("RunSessions returned no error")
			}
			if !errors.Is(err, ErrSessionsUsage) {
				t.Errorf("error = %q, want a usage error", err)
			}
		})
	}

	// An unknown target is an operational error, not a usage error.
	var out bytes.Buffer
	err := RunSessions(&out, work, []string{"export", "no such session"}, SessionsOptions{})
	if err == nil {
		t.Fatal("export of an unknown session returned no error")
	}
	if errors.Is(err, ErrSessionsUsage) {
		t.Errorf("error = %q, want an operational error for an unknown target", err)
	}
}
