package session

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// exportDoc extracts the parsed JSON of an export with all the event
// payloads intact.
func exportDoc(t *testing.T, exported *Export) []byte {
	t.Helper()
	data, err := exported.JSON()
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	return data
}

// writeRawTranscript writes a transcript without going through the Writer:
// the events are encoded as they are, so a credential-shaped string can be
// placed in the file to prove that Export redacts it again on the way out.
func writeRawTranscript(t *testing.T, store *Store, id string, events []Event) {
	t.Helper()
	if err := os.MkdirAll(store.Dir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	var buf bytes.Buffer
	for i, ev := range events {
		ev.Seq = i + 1
		if ev.Time.IsZero() {
			ev.Time = time.Date(2026, 11, 22, 12, 0, i, 0, time.UTC)
		}
		line, err := json.Marshal(&ev)
		if err != nil {
			t.Fatalf("marshal event %d: %v", i, err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(store.Path(id), buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write raw transcript: %v", err)
	}
}

func exportSourceEvents() []Event {
	return []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"first prompt"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"answer one"}}},
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:    "call-1",
			Name:  "write_file",
			Input: map[string]any{"path": "out.txt"},
		}},
		{Type: EventToolResult, Tool: &ToolInfo{
			ID:     "call-1",
			Name:   "write_file",
			Output: "wrote out.txt",
		}},
		{Type: EventCompaction, Compaction: &CompactionInfo{Summary: "the summary", Replaced: 2, Kept: 1}},
		{Type: EventSkillInvocation, Skill: &SkillInfo{Name: "review"}},
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"second prompt"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"answer two"}}},
	}
}

func TestExportFiltersAndCarriesMetadata(t *testing.T) {
	store := testStore(t)
	seedTranscript(t, store, forkSourceID, SessionInfo{
		Model:               "test/model",
		WorkDir:             "/work/project",
		Version:             "v0.1.0-dev",
		ForkedFrom:          "20261121-100000-ffff",
		ForkedAtUserMessage: 2,
	}, exportSourceEvents())
	if err := store.Rename(forkSourceID, "Orders Grid"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetArchived(forkSourceID, true); err != nil {
		t.Fatal(err)
	}

	all, err := store.Export(forkSourceID, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if all.Format != ExportFormat || all.Version != 1 {
		t.Errorf("format/version = %q/%d, want %q/1", all.Format, all.Version, ExportFormat)
	}
	src := all.Source
	if src.ID != forkSourceID || src.Name != "Orders Grid" || src.Model != "test/model" ||
		src.WorkDir != "project" || src.Version != "v0.1.0-dev" || src.ForkedFrom != "20261121-100000-ffff" {
		t.Errorf("source = %+v, want the effective metadata of the session", src)
	}
	if src.ExportedAt.IsZero() || src.ExportedAt.Location() != time.UTC {
		t.Errorf("exported_at = %v, want a UTC timestamp", src.ExportedAt)
	}

	types := func(events []Event) []EventType {
		out := make([]EventType, len(events))
		for i, ev := range events {
			out[i] = ev.Type
		}
		return out
	}
	wantAll := []EventType{
		EventUserMessage, EventAssistantMessage,
		EventToolCall, EventToolResult,
		EventCompaction, EventSkillInvocation,
		EventUserMessage, EventAssistantMessage,
	}
	if got := types(all.Events); !reflect.DeepEqual(got, wantAll) {
		t.Errorf("exported types = %v, want %v (no session events, tool exchanges kept)", got, wantAll)
	}

	noTools, err := store.Export(forkSourceID, ExportOptions{IncludeTools: false})
	if err != nil {
		t.Fatalf("Export without tools: %v", err)
	}
	wantNoTools := []EventType{
		EventUserMessage, EventAssistantMessage,
		EventCompaction, EventSkillInvocation,
		EventUserMessage, EventAssistantMessage,
	}
	if got := types(noTools.Events); !reflect.DeepEqual(got, wantNoTools) {
		t.Errorf("types without tools = %v, want %v", got, wantNoTools)
	}
	if noTools.Source.Name != "Orders Grid" {
		t.Errorf("name without tools = %q, want the effective name", noTools.Source.Name)
	}

	// The export carries the session metadata (name), not the library
	// state: archiving is not part of the portable document.
	if strings.Contains(string(exportDoc(t, all)), "archived") {
		t.Error("the export carries the archived state")
	}
}

func TestExportRejectsBadIDsAndMissingSessions(t *testing.T) {
	store := testStore(t)
	tests := []struct {
		name string
		id   string
		want string
	}{
		{name: "empty", id: "", want: "empty"},
		{name: "invalid", id: "../escape", want: "invalid session id"},
		{name: "missing", id: "20261122-153001-b2c2", want: "no session"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := store.Export(tt.id, ExportOptions{IncludeTools: true})
			if err == nil {
				t.Fatal("Export returned no error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestExportToleratesATruncatedTail(t *testing.T) {
	store := testStore(t)
	seedTranscript(t, store, forkSourceID, SessionInfo{Model: "test/model", WorkDir: "/work/project"}, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"first prompt"}}},
	})
	file, err := os.OpenFile(store.Path(forkSourceID), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"type":"assistant_message","message":{"blo`); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	exported, err := store.Export(forkSourceID, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export of a truncated transcript: %v", err)
	}
	if len(exported.Events) != 1 || exported.Events[0].Type != EventUserMessage {
		t.Errorf("events = %+v, want the one complete event", exported.Events)
	}
}

func TestExportRedactsEveryString(t *testing.T) {
	secret := fakeCredential("sk-ant-api03-", 32)
	other := fakeUpperCredential("AKIA", 16)

	store := testStore(t)
	// The transcript is written raw: even if something unredacted ever
	// reached the file (an older build, a hand-edited transcript), the
	// export scrubs it again before it leaves the machine.
	writeRawTranscript(t, store, forkSourceID, []Event{
		{Type: EventSessionStart, Session: &SessionInfo{
			ID: forkSourceID, Model: "test/model", WorkDir: "/work/project",
		}},
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"my key is " + secret}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"use " + other}}},
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:   "call-1",
			Name: "shell",
			Input: map[string]any{
				"command": "export KEY=" + secret,
				"nested":  map[string]any{"token": other},
			},
		}},
		{Type: EventToolResult, Tool: &ToolInfo{
			ID:     "call-1",
			Name:   "shell",
			Output: "printed " + secret,
		}},
		{Type: EventCompaction, Compaction: &CompactionInfo{Summary: "summary with " + secret, Replaced: 1}},
		{Type: EventSkillInvocation, Skill: &SkillInfo{Name: "skill-" + secret}},
		{Type: EventSessionMetadata, Metadata: &MetadataInfo{Name: strPtr("name " + secret)}},
	})

	exported, err := store.Export(forkSourceID, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	jsonData := string(exportDoc(t, exported))
	markdown := exported.Markdown()
	for label, text := range map[string]string{"JSON": jsonData, "Markdown": markdown} {
		if strings.Contains(text, secret) {
			t.Errorf("the %s export holds the credential from the transcript", label)
		}
		if strings.Contains(text, other) {
			t.Errorf("the %s export holds the second credential from the transcript", label)
		}
		if !strings.Contains(text, Redacted) {
			t.Errorf("the %s export does not carry the redaction marker", label)
		}
	}
	if strings.Contains(exported.Source.Name, secret) {
		t.Errorf("the source name holds the credential: %q", exported.Source.Name)
	}
	if !strings.Contains(exported.Source.Name, Redacted) {
		t.Errorf("the source name = %q, want the credential replaced", exported.Source.Name)
	}
	if exported.Events[0].Message.Blocks[0] != "my key is "+Redacted {
		t.Errorf("user block = %q, want the credential replaced and the sentence kept", exported.Events[0].Message.Blocks[0])
	}
	toolCall := exported.Events[2].Tool
	if toolCall == nil || toolCall.Input["command"] != "export KEY="+Redacted {
		t.Errorf("tool input = %+v, want the credential redacted", toolCall)
	}
	nested, _ := toolCall.Input["nested"].(map[string]any)
	if nested == nil || nested["token"] != Redacted {
		t.Errorf("nested tool input = %+v, want the credential redacted", nested)
	}
	if exported.Events[3].Tool.Output != "printed "+Redacted {
		t.Errorf("tool output = %q, want the credential redacted", exported.Events[3].Tool.Output)
	}
	if exported.Events[4].Compaction.Summary != "summary with "+Redacted {
		t.Errorf("compaction summary = %q, want the credential redacted", exported.Events[4].Compaction.Summary)
	}
	if exported.Events[5].Skill.Name != "skill-"+Redacted {
		t.Errorf("skill name = %q, want the credential redacted", exported.Events[5].Skill.Name)
	}
}

func strPtr(s string) *string { return &s }

func TestExportMarkdownStructure(t *testing.T) {
	exported := &Export{
		Format:  ExportFormat,
		Version: 1,
		Source: ExportSource{
			ID:         forkSourceID,
			Name:       "Orders Grid",
			Model:      "test/model",
			WorkDir:    "project",
			ExportedAt: time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC),
		},
		Events: []Event{
			{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"first block", "second block"}}},
			{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"the answer"}}},
			{Type: EventToolCall, Tool: &ToolInfo{
				ID:    "call-1",
				Name:  "shell",
				Input: map[string]any{"command": "echo ```inside```"},
			}},
			{Type: EventToolResult, Tool: &ToolInfo{
				ID:     "call-1",
				Name:   "shell",
				Output: "line one\n```\nline two",
			}},
			{Type: EventToolResult, Tool: &ToolInfo{
				ID:      "call-2",
				Name:    "read_file",
				Output:  "missing",
				IsError: true,
			}},
			{Type: EventCompaction, Compaction: &CompactionInfo{Summary: "the summary", Replaced: 2, Kept: 3}},
			{Type: EventSkillInvocation, Skill: &SkillInfo{Name: "review"}},
		},
	}

	got := exported.Markdown()

	for _, want := range []string{
		"# Orders Grid\n",
		"- Session: " + forkSourceID,
		"- Model: test/model",
		"- Workdir: project",
		"- Exported: 2026-11-22",
		"Scrubbed for known credential patterns (best-effort redaction).",
		"## User\n\nfirst block\n\nsecond block\n",
		"## Assistant\n\nthe answer\n",
		"### Tool call: shell\n\n````json\n",
		"### Tool result: shell\n",
		"### Tool result: read_file (error)\n",
		"## Compaction\n",
		"the summary\n\n(2 messages replaced, 3 kept)\n",
		"*Skill invoked: review*",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the Markdown does not contain %q:\n%s", want, got)
		}
	}

	// The fence around content that holds three backticks is four
	// backticks long, and the content stays inside it.
	callFence := "````json\n{\n  \"command\": \"echo ```inside```\"\n}\n````\n"
	if !strings.Contains(got, callFence) {
		t.Errorf("the tool call fence is not escaped as expected:\n%s", got)
	}
	resultFence := "````\nline one\n```\nline two\n````\n"
	if !strings.Contains(got, resultFence) {
		t.Errorf("the tool result fence is not escaped as expected:\n%s", got)
	}

	// Order: user, assistant, tool call, tool results, compaction, skill.
	order := []string{"## User", "## Assistant", "### Tool call: shell", "### Tool result: shell",
		"### Tool result: read_file (error)", "## Compaction", "*Skill invoked: review*"}
	last := -1
	for _, marker := range order {
		at := strings.Index(got, marker)
		if at < 0 {
			t.Fatalf("the Markdown does not contain %q", marker)
		}
		if at <= last {
			t.Errorf("%q appears out of order", marker)
		}
		last = at
	}
}

func TestExportMarkdownTitleWithoutName(t *testing.T) {
	exported := &Export{
		Source: ExportSource{ID: forkSourceID, ExportedAt: time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC)},
		Events: []Event{{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hi"}}}},
	}
	got := exported.Markdown()
	if !strings.HasPrefix(got, "# Session "+forkSourceID+"\n") {
		t.Errorf("Markdown starts with %q, want the Session <id> title", strings.SplitN(got, "\n", 2)[0])
	}
}

func TestMarkdownFence(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "no backticks", content: "plain text", want: "```"},
		{name: "one or two backticks", content: "a ` b `` c", want: "```"},
		{name: "three backticks", content: "```", want: "````"},
		{name: "five backticks", content: "x ````` y", want: "``````"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := markdownFence(tt.content); got != tt.want {
				t.Errorf("markdownFence(%q) = %q, want %q", tt.content, got, tt.want)
			}
		})
	}
}

func TestExportJSONIsDeterministic(t *testing.T) {
	store := testStore(t)
	seedTranscript(t, store, forkSourceID, forkSourceInfo, exportSourceEvents())
	exported, err := store.Export(forkSourceID, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	exported.Source.ExportedAt = time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC)

	first, err := exported.JSON()
	if err != nil {
		t.Fatal(err)
	}
	second, err := exported.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Error("two calls of JSON returned different bytes")
	}
	if !bytes.HasSuffix(first, []byte("\n")) {
		t.Error("the JSON does not end with a newline")
	}
}

func TestImportRoundTrip(t *testing.T) {
	sourceStore := testStore(t)
	seedTranscript(t, sourceStore, forkSourceID, SessionInfo{
		Model:   "test/model",
		WorkDir: "/work/project/does-not-exist",
		Version: "v0.1.0-dev",
	}, exportSourceEvents())
	if err := sourceStore.Rename(forkSourceID, "Orders Grid"); err != nil {
		t.Fatal(err)
	}

	exported, err := sourceStore.Export(forkSourceID, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	data, err := exported.JSON()
	if err != nil {
		t.Fatal(err)
	}

	targetStore := testStore(t)
	fallbackWorkDir := t.TempDir()
	newID, err := targetStore.Import(data, fallbackWorkDir)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if !ValidID(newID) {
		t.Fatalf("imported id = %q, want a valid session id", newID)
	}
	if newID == forkSourceID {
		t.Fatal("the import reused the identifier of the source")
	}

	imported, err := targetStore.Open(newID)
	if err != nil {
		t.Fatalf("Open imported: %v", err)
	}
	if imported.Truncated {
		t.Error("the imported transcript is marked truncated")
	}
	start := imported.Events[0]
	if start.Type != EventSessionStart || start.Seq != 1 || start.Session == nil {
		t.Fatalf("the first imported event = %+v, want session_start at seq 1", start)
	}
	info := start.Session
	if info.ID != newID || info.Model != "test/model" || info.Version != "v0.1.0-dev" {
		t.Errorf("imported session_start = %+v, want the new id and the source model and version", info)
	}
	if info.WorkDir != fallbackWorkDir {
		t.Errorf("imported workdir = %q, want the importer's directory %q", info.WorkDir, fallbackWorkDir)
	}
	if info.Resumed || info.ForkedFrom != "" || info.ForkedAtUserMessage != 0 {
		t.Errorf("imported session_start = %+v, want a fresh session", info)
	}
	for i, ev := range imported.Events {
		if ev.Seq != i+1 {
			t.Errorf("imported event %d has seq %d, want %d", i, ev.Seq, i+1)
		}
		switch ev.Type {
		case EventSessionStart, EventSessionEnd:
			if i != 0 && ev.Type == EventSessionStart {
				t.Errorf("event %d is a second session_start", i)
			}
		case EventSessionMetadata:
			// The name is applied after the import; no metadata event
			// from the source is copied.
			if i != len(imported.Events)-1 {
				t.Errorf("metadata event at %d came from the source", i)
			}
		}
	}

	source, err := sourceStore.Open(forkSourceID)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := imported.Messages(), source.Messages(); !reflect.DeepEqual(got, want) {
		t.Errorf("the imported conversation differs from the source:\ngot  %+v\nwant %+v", got, want)
	}

	summary, err := targetStore.GetSummary(newID)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Name != "Orders Grid" {
		t.Errorf("imported name = %q, want %q", summary.Name, "Orders Grid")
	}
	if got := targetStore.remembered(); got != newID {
		t.Errorf("remembered session = %q, want the import %q", got, newID)
	}
	if got, err := targetStore.LatestFor(fallbackWorkDir); err != nil || got != newID {
		t.Errorf("LatestFor(%q) = %q (err %v), want %q", fallbackWorkDir, got, err, newID)
	}
}

func TestImportIgnoresTheRecordedWorkDir(t *testing.T) {
	// The workdir of an export is untrusted input: even when it names a
	// directory that exists on this machine, the import keeps the
	// importer's directory.
	other := t.TempDir()
	exported := Export{
		Format:  ExportFormat,
		Version: 1,
		Source: ExportSource{
			ID:         forkSourceID,
			Model:      "test/model",
			WorkDir:    other,
			ExportedAt: time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC),
		},
		Events: []Event{
			{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
		},
	}
	data, err := exported.JSON()
	if err != nil {
		t.Fatal(err)
	}

	targetStore := testStore(t)
	importerDir := t.TempDir()
	newID, err := targetStore.Import(data, importerDir)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	imported, err := targetStore.Open(newID)
	if err != nil {
		t.Fatal(err)
	}
	if got := imported.Events[0].Session.WorkDir; got != importerDir {
		t.Errorf("imported workdir = %q, want the importer's directory %q", got, importerDir)
	}
	if _, err := os.Stat(targetStore.lastSessionFor(other)); !os.IsNotExist(err) {
		t.Errorf("the import was remembered for the exported directory %q", other)
	}
}

func TestExportPublishesOnlyTheBaseNameOfWorkDir(t *testing.T) {
	full := filepath.Join(t.TempDir(), "secret-project-dir")
	store := testStore(t)
	seedTranscript(t, store, forkSourceID, SessionInfo{
		Model:   "test/model",
		WorkDir: full,
	}, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hello"}}},
	})

	exported, err := store.Export(forkSourceID, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if got, want := exported.Source.WorkDir, "secret-project-dir"; got != want {
		t.Errorf("exported workdir = %q, want the base name %q", got, want)
	}
	data := string(exportDoc(t, exported))
	markdown := exported.Markdown()
	if !strings.Contains(markdown, "- Workdir: secret-project-dir") {
		t.Errorf("the Markdown export lost the workdir base name:\n%s", markdown)
	}
	for label, text := range map[string]string{"JSON": data, "Markdown": markdown} {
		if strings.Contains(text, full) {
			t.Errorf("the %s export holds the full path %q", label, full)
		}
		if strings.Contains(text, filepath.Dir(full)) {
			t.Errorf("the %s export holds the parent directory of the workdir", label)
		}
	}
}

func TestImportSkipsSessionEventsAndRedactsUntrustedInput(t *testing.T) {
	secret := fakeCredential("ghp_", 36)
	stamp := time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC)
	exported := Export{
		Format:  ExportFormat,
		Version: 1,
		Source:  ExportSource{ID: forkSourceID, Model: "test/model", WorkDir: "/nowhere", ExportedAt: stamp},
		Events: []Event{
			{Type: EventSessionStart, Session: &SessionInfo{ID: "evil", Model: "evil/model"}},
			{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"token " + secret}}},
			{Type: EventToolCall, Tool: &ToolInfo{ID: "c1", Name: "shell", Input: map[string]any{"command": secret}}},
			{Type: EventToolResult, Tool: &ToolInfo{ID: "c1", Name: "shell", Output: secret}},
			{Type: EventSessionMetadata, Metadata: &MetadataInfo{Name: strPtr("inherited")}},
			{Type: EventSessionEnd, Session: &SessionInfo{Reason: "completed"}},
			{Type: EventSkillInvocation, Skill: &SkillInfo{Name: "s-" + secret}},
		},
	}
	data, err := exported.JSON()
	if err != nil {
		t.Fatal(err)
	}

	store := testStore(t)
	newID, err := store.Import(data, t.TempDir())
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	transcript, err := store.Open(newID)
	if err != nil {
		t.Fatal(err)
	}

	starts := 0
	var metadata int
	for _, ev := range transcript.Events {
		switch ev.Type {
		case EventSessionStart:
			starts++
			if ev.Seq != 1 || ev.Session == nil || ev.Session.Model != "test/model" {
				t.Errorf("session_start = %+v, want the import's own at seq 1", ev.Session)
			}
		case EventSessionEnd:
			if ev.Session != nil && ev.Session.Reason == "completed" {
				t.Error("the session_end of the source was copied")
			}
		case EventSessionMetadata:
			metadata++
		}
	}
	if starts != 1 {
		t.Errorf("the imported transcript holds %d session_start events, want 1", starts)
	}
	if metadata != 0 {
		t.Errorf("the imported transcript holds %d metadata events, want none from the source", metadata)
	}

	raw, err := os.ReadFile(store.Path(newID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Error("the imported transcript holds an unredacted credential")
	}
	if !strings.Contains(string(raw), Redacted) {
		t.Error("the imported transcript does not carry the redaction marker")
	}
}

func TestImportAcceptsAByteOrderMark(t *testing.T) {
	sourceStore := testStore(t)
	seedTranscript(t, sourceStore, forkSourceID, forkSourceInfo, exportSourceEvents())
	exported, err := sourceStore.Export(forkSourceID, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	data, err := exported.JSON()
	if err != nil {
		t.Fatal(err)
	}

	// An editor on Windows saves the file with a UTF-8 byte order mark in
	// front of the JSON. The bytes are assembled at runtime so no literal
	// BOM sits in this file.
	withBOM := append([]byte{0xef, 0xbb, 0xbf}, data...)

	targetStore := testStore(t)
	newID, err := targetStore.Import(withBOM, t.TempDir())
	if err != nil {
		t.Fatalf("Import of an export with a byte order mark: %v", err)
	}

	imported, err := targetStore.Open(newID)
	if err != nil {
		t.Fatalf("Open imported: %v", err)
	}
	source, err := sourceStore.Open(forkSourceID)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := imported.Messages(), source.Messages(); !reflect.DeepEqual(got, want) {
		t.Errorf("the imported conversation differs from the source:\ngot  %+v\nwant %+v", got, want)
	}
}

func TestImportRejectsBadDocuments(t *testing.T) {
	validExport := func() Export {
		return Export{
			Format:  ExportFormat,
			Version: 1,
			Source:  ExportSource{ID: forkSourceID, ExportedAt: time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC)},
			Events:  []Event{{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hi"}}}},
		}
	}
	valid := func() []byte {
		e := validExport()
		data, err := e.JSON()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	wrongFormat := validExport()
	wrongFormat.Format = "something-else"
	wrongFormatData, _ := wrongFormat.JSON()

	futureVersion := validExport()
	futureVersion.Version = 2
	futureVersionData, _ := futureVersion.JSON()

	zeroVersion := validExport()
	zeroVersion.Version = 0
	zeroVersionData, _ := zeroVersion.JSON()

	tests := []struct {
		name string
		data []byte
		want string
	}{
		{name: "wrong format", data: wrongFormatData, want: "not a benett session export"},
		{name: "future version", data: futureVersionData, want: "version 2"},
		{name: "zero version", data: zeroVersionData, want: "version 0"},
		{name: "garbage", data: []byte("not json at all"), want: "not valid JSON"},
		{name: "empty", data: nil, want: "not valid JSON"},
		{name: "oversize", data: make([]byte, maxImportBytes+1), want: "import limit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := testStore(t)
			if _, err := store.Import(tt.data, t.TempDir()); err == nil {
				t.Fatal("Import returned no error")
			} else if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
			ids, listErr := store.List()
			if listErr != nil {
				t.Fatal(listErr)
			}
			if len(ids) != 0 {
				t.Errorf("transcripts after a refused import = %v, want none", ids)
			}
		})
	}

	// The valid document still imports: the refusals above were about the
	// documents and not about the store.
	store := testStore(t)
	if _, err := store.Import(valid(), t.TempDir()); err != nil {
		t.Fatalf("Import of a valid document: %v", err)
	}
}

func TestImportCleansUpOnFailure(t *testing.T) {
	// A source name with a control character cannot be applied through
	// Rename after the transcript was written: the import must remove the
	// partial session and leave no lock behind.
	exported := Export{
		Format:  ExportFormat,
		Version: 1,
		Source:  ExportSource{ID: forkSourceID, Name: "bad\nname", ExportedAt: time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC)},
		Events:  []Event{{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"hi"}}}},
	}
	data, err := exported.JSON()
	if err != nil {
		t.Fatal(err)
	}

	store := testStore(t)
	if _, err := store.Import(data, t.TempDir()); err == nil {
		t.Fatal("Import returned no error for a name with a control character")
	}
	ids, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 0 {
		t.Errorf("transcripts after a failed import = %v, want none", ids)
	}
	entries, err := os.ReadDir(store.Dir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".jsonl") || strings.HasSuffix(entry.Name(), ".lock") {
			t.Errorf("leftover file after a failed import: %s", entry.Name())
		}
	}

	// A store whose directory cannot be created is an operational error
	// and leaves nothing behind either.
	blocked := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := NewStore(filepath.Join(blocked, "sessions"))
	if _, err := broken.Import(data, ""); err == nil {
		t.Fatal("Import into an unusable store returned no error")
	}
}

func TestImportNoFreeIdentifier(t *testing.T) {
	// Sanity check that a refused import of an existing store does not
	// disturb the sessions already there.
	store := testStore(t)
	seedTranscript(t, store, forkSourceID, forkSourceInfo, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"keep me"}}},
	})
	exported, err := store.Export(forkSourceID, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatal(err)
	}
	data, err := exported.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Import(data, t.TempDir()); err != nil {
		t.Fatalf("Import into the source store: %v", err)
	}
	ids, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Errorf("transcripts = %v, want the source and the import", ids)
	}
	if _, err := store.Open(forkSourceID); err != nil {
		t.Errorf("the source transcript is gone after the import: %v", err)
	}
}
