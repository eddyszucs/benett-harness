package tui

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// exportTUISource is the session the export tests save.
const exportTUISource = "20261122-153000-a3f1"

// exportTestSecret builds a credential-shaped string at runtime: the shape
// must never be a literal in the repository.
func exportTestSecret() string {
	return "sk-ant-api03-" + strings.Repeat("a", 32)
}

// seedExportTUISession writes a closed transcript with a user prompt, an
// answer, a tool call and its result. The transcript is written raw, so
// the credential-shaped string reaches the file: the export has to scrub
// it again on the way out.
func seedExportTUISession(t *testing.T, store *session.Store, id string) {
	t.Helper()

	secret := exportTestSecret()
	stamp := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	events := []session.Event{
		{Type: session.EventSessionStart, Session: &session.SessionInfo{
			ID: id, Model: "stub/model", WorkDir: "/work/project",
		}},
		{Type: session.EventUserMessage, Message: &session.MessageInfo{Blocks: []string{"list the files, key is " + secret}}},
		{Type: session.EventAssistantMessage, Message: &session.MessageInfo{Blocks: []string{"the answer"}}},
		{Type: session.EventToolCall, Tool: &session.ToolInfo{
			ID: "call-1", Name: "shell", Input: map[string]any{"command": "echo hi"},
		}},
		{Type: session.EventToolResult, Tool: &session.ToolInfo{
			ID: "call-1", Name: "shell", Output: "hi",
		}},
		{Type: session.EventSessionEnd, Session: &session.SessionInfo{Reason: "completed"}},
	}

	if err := os.MkdirAll(store.Dir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	var lines []string
	for i, ev := range events {
		ev.Seq = i + 1
		ev.Time = stamp.Add(time.Duration(i) * time.Second)
		line, err := json.Marshal(&ev)
		if err != nil {
			t.Fatalf("marshal event %d: %v", i, err)
		}
		lines = append(lines, string(line))
	}
	if err := os.WriteFile(store.Path(id), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
}

// openExportModal opens the export dialog through the prompt.
func openExportModal(t *testing.T, m *model, text string) tea.Cmd {
	t.Helper()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

// typeRunes types a literal string into the dialog.
func typeRunes(m *model, text string) {
	for _, r := range text {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func TestExportCommandOpensTheDialog(t *testing.T) {
	store := tuiSessionStore(t)
	seedExportTUISession(t, store, exportTUISource)

	m := newSessionsTestModel(t, store)
	cmd := openExportModal(t, m, "/export")

	if cmd != nil {
		t.Fatal("opening the export dialog returned a command")
	}
	if m.export == nil {
		t.Fatal("the export dialog did not open")
	}
	if m.running {
		t.Error("the export dialog raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt still holds %q after opening the export dialog", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/export" {
		t.Errorf("history = %v, want /export kept", m.input.history)
	}
	if len(m.conv.entries) != 0 {
		t.Fatalf("the conversation holds %d entries, want none", len(m.conv.entries))
	}
	if m.export.format != "md" || !m.export.includeTools || m.export.dest != exportClipboard {
		t.Errorf("defaults = format %q tools %v dest %v, want md, tools on and clipboard",
			m.export.format, m.export.includeTools, m.export.dest)
	}

	box := strings.Join(m.exportBox(80), "\n")
	for _, want := range []string{
		"Export session", exportTUISource,
		"format: Markdown (reading)", "tools: on", "to: clipboard",
		"scrubbed for known credential patterns",
		"[m] markdown", "[j] json", "[t] tools", "[f] file", "[c] clipboard",
		"[enter] export", "[esc] close",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the export dialog does not show %q:\n%s", want, box)
		}
	}
}

func TestExportDialogClipboardAndToggles(t *testing.T) {
	store := tuiSessionStore(t)
	seedExportTUISession(t, store, exportTUISource)

	t.Run("markdown with tools is copied to the clipboard", func(t *testing.T) {
		m := newSessionsTestModel(t, store)
		var copied string
		m.copyText = func(text string) error {
			copied = text
			return nil
		}
		openExportModal(t, m, "/export")
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		if m.export == nil {
			t.Fatal("the export dialog closed after a successful copy")
		}
		if !strings.HasPrefix(copied, "# Session "+exportTUISource) {
			t.Errorf("the copied text starts with %q, want the session title", copied[:min(60, len(copied))])
		}
		for _, want := range []string{
			"Scrubbed for known credential patterns",
			session.Redacted,
			"## User",
			"## Assistant",
			"### Tool call: shell",
			"### Tool result: shell",
		} {
			if !strings.Contains(copied, want) {
				t.Errorf("the copied Markdown does not contain %q:\n%s", want, copied)
			}
		}
		if strings.Contains(copied, exportTestSecret()) {
			t.Error("the copied Markdown holds the credential from the transcript")
		}
		if m.export.status != "copied to clipboard" || m.export.statusErr {
			t.Errorf("status = %q (err %v), want copied to clipboard", m.export.status, m.export.statusErr)
		}
		if box := strings.Join(m.exportBox(80), "\n"); !strings.Contains(box, "copied to clipboard") {
			t.Errorf("the dialog does not show the result:\n%s", box)
		}
	})

	t.Run("tools toggle leaves the tool exchanges out", func(t *testing.T) {
		m := newSessionsTestModel(t, store)
		var copied string
		m.copyText = func(text string) error {
			copied = text
			return nil
		}
		openExportModal(t, m, "/export")
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
		if m.export.includeTools {
			t.Fatal("t did not turn the tools off")
		}
		if box := strings.Join(m.exportBox(80), "\n"); !strings.Contains(box, "tools: off") {
			t.Errorf("the dialog does not show the tools off:\n%s", box)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		if strings.Contains(copied, "Tool call") || strings.Contains(copied, "shell") {
			t.Errorf("the export without tools names the tool:\n%s", copied)
		}
		for _, want := range []string{"## User", "## Assistant", "the answer"} {
			if !strings.Contains(copied, want) {
				t.Errorf("the export without tools lost %q:\n%s", want, copied)
			}
		}
	})

	t.Run("json format copies a parseable export", func(t *testing.T) {
		m := newSessionsTestModel(t, store)
		var copied string
		m.copyText = func(text string) error {
			copied = text
			return nil
		}
		openExportModal(t, m, "/export")
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
		if m.export.format != "json" {
			t.Fatalf("format = %q, want json", m.export.format)
		}
		if box := strings.Join(m.exportBox(80), "\n"); !strings.Contains(box, "format: JSON (tooling)") {
			t.Errorf("the dialog does not show the JSON format:\n%s", box)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		var exported session.Export
		if err := json.Unmarshal([]byte(copied), &exported); err != nil {
			t.Fatalf("the copied JSON does not parse: %v\n%s", err, copied)
		}
		if exported.Format != session.ExportFormat || exported.Version != 1 {
			t.Errorf("format/version = %q/%d, want %q/1", exported.Format, exported.Version, session.ExportFormat)
		}
		if exported.Source.ID != exportTUISource {
			t.Errorf("source id = %q, want %q", exported.Source.ID, exportTUISource)
		}
		var toolCall bool
		for _, ev := range exported.Events {
			if ev.Type == session.EventToolCall {
				toolCall = true
			}
		}
		if !toolCall {
			t.Error("the JSON export holds no tool call although tools are on")
		}
		if strings.Contains(copied, exportTestSecret()) {
			t.Error("the copied JSON holds the credential from the transcript")
		}
	})

	t.Run("a clipboard failure stays in the modal", func(t *testing.T) {
		m := newSessionsTestModel(t, store)
		m.copyText = func(string) error { return errors.New("clip is missing") }
		openExportModal(t, m, "/export")
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		if m.export == nil {
			t.Fatal("the export dialog closed on a copy failure")
		}
		if !m.export.statusErr || !strings.Contains(m.export.status, "copy failed") || !strings.Contains(m.export.status, "clip is missing") {
			t.Fatalf("status = %q (err %v), want the copy failure", m.export.status, m.export.statusErr)
		}
	})
}

func TestExportDialogFileMode(t *testing.T) {
	store := tuiSessionStore(t)
	seedExportTUISession(t, store, exportTUISource)

	m := newSessionsTestModel(t, store)
	workdir := t.TempDir()
	m.workDir = workdir
	var copied bool
	m.copyText = func(string) error {
		copied = true
		return nil
	}
	openExportModal(t, m, "/export")

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
	if m.export.dest != exportFile || !m.export.editingPath {
		t.Fatalf("after f: dest %v editing %v, want file mode with the path field active", m.export.dest, m.export.editingPath)
	}
	box := strings.Join(m.exportBox(80), "\n")
	for _, want := range []string{"to: file", "path: export-a3f1.md", "[enter] write", "[esc] back"} {
		if !strings.Contains(box, want) {
			t.Errorf("the file dialog does not show %q:\n%s", want, box)
		}
	}

	// Enter on an empty path refuses with a status and stays editing.
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.export.editingPath || !m.export.statusErr || !strings.Contains(m.export.status, "enter a path") {
		t.Fatalf("empty path: editing %v status %q (err %v), want a refusal in the path field",
			m.export.editingPath, m.export.status, m.export.statusErr)
	}

	// Letters edit the path; backspace removes a character.
	typeRunes(m, "out.md")
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if m.export.pathBuf != "out.m" {
		t.Fatalf("path buffer = %q, want out.m after a backspace", m.export.pathBuf)
	}
	typeRunes(m, "d")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.export.editingPath {
		t.Error("the path field stayed active after enter")
	}
	if copied {
		t.Error("the file mode copied to the clipboard")
	}
	path := filepath.Join(workdir, "out.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the export file was not written: %v", err)
	}
	if !strings.HasPrefix(string(data), "# Session "+exportTUISource) {
		t.Errorf("the exported file starts with %q, want the title", string(data[:min(60, len(data))]))
	}
	if !strings.Contains(string(data), "Scrubbed for known credential patterns") {
		t.Error("the exported file lacks the scrub note")
	}
	if strings.Contains(string(data), exportTestSecret()) {
		t.Error("the exported file holds the credential")
	}
	if want := "wrote " + path + " (" + strconv.Itoa(len(data)) + " bytes)"; m.export.status != want || m.export.statusErr {
		t.Errorf("status = %q (err %v), want %q", m.export.status, m.export.statusErr, want)
	}

	// Escape leaves the path field back to the choices, and a second
	// escape closes the dialog.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.export == nil || m.export.editingPath {
		t.Fatalf("escape while editing: modal %v editing %v, want the dialog open and the path field left",
			m.export != nil, m.export != nil && m.export.editingPath)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if m.export.dest != exportClipboard {
		t.Errorf("dest after c = %v, want clipboard", m.export.dest)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.export != nil {
		t.Fatal("escape did not close the export dialog")
	}
}

func TestExportCommandGuards(t *testing.T) {
	t.Run("a running request refuses the dialog", func(t *testing.T) {
		store := tuiSessionStore(t)
		seedExportTUISession(t, store, exportTUISource)

		m := newSessionsTestModel(t, store)
		m.running = true
		openExportModal(t, m, "/export")

		if m.export != nil {
			t.Fatal("the export dialog opened while a run is active")
		}
		if got := m.input.value(); got != "/export" {
			t.Errorf("the prompt = %q, want it left untouched", got)
		}
		if len(m.conv.entries) != 1 || !strings.Contains(m.conv.entries[0].text, "not opened") {
			t.Fatalf("the conversation entries = %#v, want a note that the dialog was not opened", m.conv.entries)
		}
	})

	t.Run("no store is noted", func(t *testing.T) {
		m := newTestModel(t)
		openExportModal(t, m, "/export")

		if m.export != nil {
			t.Fatal("the export dialog opened without a store")
		}
		if len(m.conv.entries) != 1 || m.conv.entries[0].kind != entryNote {
			t.Fatalf("the conversation entries = %#v, want one note", m.conv.entries)
		}
		if !strings.Contains(m.conv.entries[0].text, "no session store") {
			t.Errorf("the note = %q, want it to say the store is missing", m.conv.entries[0].text)
		}
	})

	t.Run("an active tab without a session is noted", func(t *testing.T) {
		store := tuiSessionStore(t)
		m := newTestModel(t)
		m.opts.Sessions = store
		openExportModal(t, m, "/export")

		if m.export != nil {
			t.Fatal("the export dialog opened without a session")
		}
		if len(m.conv.entries) != 1 || !strings.Contains(m.conv.entries[0].text, "no session") {
			t.Fatalf("the conversation entries = %#v, want a note that the tab has no session", m.conv.entries)
		}
	})

	t.Run("a store error stays in the modal", func(t *testing.T) {
		store := tuiSessionStore(t)
		seedExportTUISession(t, store, exportTUISource)
		m := newSessionsTestModel(t, store)
		m.copyText = func(string) error { return nil }
		openExportModal(t, m, "/export")

		if err := os.Remove(store.Path(exportTUISource)); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		if m.export == nil {
			t.Fatal("the export dialog closed on a store error")
		}
		if !m.export.statusErr || !strings.Contains(m.export.status, "export failed") {
			t.Fatalf("status = %q (err %v), want an export failure", m.export.status, m.export.statusErr)
		}
		if box := strings.Join(m.exportBox(80), "\n"); !strings.Contains(box, "export failed") {
			t.Errorf("the modal does not show the error:\n%s", box)
		}
	})
}

func TestExportHintHelpAndShadow(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/ex")})
	hint := m.skillHint(80)
	if len(hint) != 1 || !strings.Contains(hint[0], "/export") {
		t.Fatalf("hint = %v, want /export suggested", hint)
	}

	// A skill named export is shadowed by the builtin: the hint suggests
	// /export once.
	m = newTestModel(t)
	m.skills = []skills.Skill{{Name: "export", Description: "a skill the builtin shadows"}}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/export")})
	hint = m.skillHint(80)
	if len(hint) != 1 {
		t.Fatalf("hint = %v, want one line", hint)
	}
	if got := strings.Count(hint[0], "/export"); got != 1 {
		t.Errorf("hint = %q, want /export once, got %d", hint[0], got)
	}

	m = newTestModel(t)
	box := strings.Join(m.helpBox(160), "\n")
	if !strings.Contains(box, "/export") {
		t.Errorf("the help does not mention /export:\n%s", box)
	}
	if !strings.Contains(box, "scrubbed") {
		t.Errorf("the help does not say the export is scrubbed:\n%s", box)
	}
}

func TestExportDialogFitsTheTerminal(t *testing.T) {
	store := tuiSessionStore(t)
	seedExportTUISession(t, store, exportTUISource)

	for _, width := range []int{24, 40, 60, 80, 120} {
		for _, height := range []int{10, 24, 40} {
			for _, fileMode := range []bool{false, true} {
				m := newSessionsTestModel(t, store)
				m.Update(tea.WindowSizeMsg{Width: width, Height: height})
				openExportModal(t, m, "/export")
				if m.export == nil {
					t.Fatalf("width %d height %d: the export dialog did not open", width, height)
				}
				if fileMode {
					m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
				}
				for i, line := range m.exportBox(width) {
					if got := lipgloss.Width(line); got > width {
						t.Errorf("width %d height %d file %v: box line %d is %d columns wide: %q",
							width, height, fileMode, i, got, line)
					}
				}
				view := m.View()
				lines := strings.Split(view, "\n")
				if len(lines) > height {
					t.Errorf("width %d height %d file %v: the view is %d lines tall:\n%s",
						width, height, fileMode, len(lines), view)
				}
				for i, line := range lines {
					if got := lipgloss.Width(line); got > width {
						t.Errorf("width %d height %d file %v: line %d is %d columns wide: %q",
							width, height, fileMode, i, got, line)
					}
				}
			}
		}
	}
}
