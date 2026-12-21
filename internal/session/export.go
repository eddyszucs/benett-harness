package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ExportFormat is the format tag of a session export.
//
// It is written into every export and checked on import: a JSON document
// that does not carry it is not a session export, whatever its shape.
const ExportFormat = "benett-session-export"

// exportVersion is the schema version of a session export this build
// writes and reads. A document of another version is refused loudly
// instead of being guessed at.
const exportVersion = 1

// maxImportBytes bounds the size of an imported export. It is the same
// limit as a transcript read: a document larger than this is refused
// before it is parsed.
const maxImportBytes = 64 << 20

// Export is a portable copy of a session: its metadata and its events,
// ready to be written as JSON or rendered as Markdown.
//
// The events are filtered and redacted when the export is built, so the
// document itself never holds a tool exchange that was left out and never
// holds a known credential shape.
type Export struct {
	// Format is the format tag, benett-session-export.
	Format string `json:"format"`

	// Version is the schema version of the export.
	Version int `json:"version"`

	// Source is the metadata of the exported session.
	Source ExportSource `json:"source"`

	// Events are the kept, redacted events of the session in order.
	Events []Event `json:"events"`
}

// ExportSource is the metadata a session export carries about its source.
type ExportSource struct {
	// ID is the identifier of the source session.
	ID string `json:"id"`

	// Name is the effective name of the source session, empty when it
	// has none.
	Name string `json:"name"`

	// Model is the model the source session talks to.
	Model string `json:"model"`

	// WorkDir is the base name of the working directory the source
	// session recorded, for display only. It is never a full local path
	// and is ignored on import: an export must not publish the layout of
	// the source machine, and an imported document is untrusted input.
	WorkDir string `json:"workdir"`

	// Version is the harness version the source session was written
	// with, carried from its first session_start event.
	Version string `json:"version,omitempty"`

	// ForkedFrom is the identifier of the session the source was forked
	// from, when it was a fork.
	ForkedFrom string `json:"forked_from,omitempty"`

	// ExportedAt is when the export was made, in UTC.
	ExportedAt time.Time `json:"exported_at"`
}

// ExportOptions configures Store.Export.
type ExportOptions struct {
	// IncludeTools keeps the tool calls and their results in the export.
	// When it is false only the conversation (user and assistant
	// messages), compactions and skill invocations are exported.
	IncludeTools bool
}

// Export builds a portable copy of a session.
//
// The transcript is read with the tolerance of a resume: a partial line
// at the end is dropped. The session_start, session_end and
// session_metadata events are left out of the events — the export carries
// the effective name in its source metadata instead — and so are the
// tool exchanges when IncludeTools is false. Every kept event is passed
// through the redaction again, and so are the source metadata strings:
// the export is the boundary where the session leaves the machine, and
// redaction is best-effort, not a guarantee that nothing secret remains.
func (s *Store) Export(id string, opts ExportOptions) (*Export, error) {
	if id == "" {
		return nil, fmt.Errorf("session: the id of the session to export is empty")
	}
	if !ValidID(id) {
		return nil, fmt.Errorf("session: invalid session id %q", id)
	}

	transcript, err := s.Open(id)
	if err != nil {
		return nil, err
	}

	exported := &Export{
		Format:  ExportFormat,
		Version: exportVersion,
		Source: ExportSource{
			ID:         id,
			ExportedAt: time.Now().UTC(),
		},
		Events: make([]Event, 0, len(transcript.Events)),
	}

	// The export carries the live conversation: the events hidden by a
	// rewind are left out, and so are the rewind events themselves — their
	// TargetSeq points at the numbering of the source transcript, which an
	// import renumbers. A transcript without a rewind exports exactly as
	// before.
	var info SessionInfo
	haveInfo := false
	for _, ev := range LiveEvents(transcript.Events) {
		if ev.Type == EventSessionMetadata && ev.Metadata != nil && ev.Metadata.Name != nil {
			exported.Source.Name = *ev.Metadata.Name
		}
		if !haveInfo && ev.Type == EventSessionStart && ev.Session != nil {
			if ev.Session.Model != "" || ev.Session.WorkDir != "" || ev.Session.Version != "" || ev.Session.ForkedFrom != "" {
				info = *ev.Session
				haveInfo = true
			}
		}

		switch ev.Type {
		case EventSessionStart, EventSessionEnd, EventSessionMetadata,
			EventRewind, EventRewindRedo:
			continue
		case EventToolCall, EventToolResult:
			if !opts.IncludeTools {
				continue
			}
		}

		kept := ev
		redactEvent(&kept)
		exported.Events = append(exported.Events, kept)
	}

	if haveInfo {
		exported.Source.Model = info.Model
		if info.WorkDir != "" {
			exported.Source.WorkDir = filepath.Base(filepath.Clean(info.WorkDir))
		}
		exported.Source.Version = info.Version
		exported.Source.ForkedFrom = info.ForkedFrom
	}

	exported.Source.Name = Redact(exported.Source.Name)
	exported.Source.Model = Redact(exported.Source.Model)
	exported.Source.WorkDir = Redact(exported.Source.WorkDir)
	exported.Source.Version = Redact(exported.Source.Version)
	exported.Source.ForkedFrom = Redact(exported.Source.ForkedFrom)

	return exported, nil
}

// JSON renders the export as indented JSON.
//
// The encoding is deterministic: the fields of a struct are written in
// declaration order and the keys of a map are sorted. The document ends
// with a newline.
func (e *Export) JSON() ([]byte, error) {
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("session: encode the export: %w", err)
	}
	return append(data, '\n'), nil
}

// Markdown renders the export as a readable document.
//
// The rendering is deterministic, and it assumes the export was built by
// Store.Export: the strings are redacted there and Markdown does no
// further redaction, so there is a single point where redaction happens.
// The output carries the honest note: the session was scrubbed for known
// credential patterns, best-effort, not guaranteed clean.
func (e *Export) Markdown() string {
	var b strings.Builder

	title := e.Source.Name
	if title == "" {
		title = "Session " + e.Source.ID
	}
	b.WriteString("# " + singleLineText(title) + "\n\n")

	b.WriteString("- Session: " + singleLineText(e.Source.ID) + "\n")
	if e.Source.Model != "" {
		b.WriteString("- Model: " + singleLineText(e.Source.Model) + "\n")
	}
	if e.Source.WorkDir != "" {
		b.WriteString("- Workdir: " + singleLineText(e.Source.WorkDir) + "\n")
	}
	if e.Source.ForkedFrom != "" {
		b.WriteString("- Forked from: " + singleLineText(e.Source.ForkedFrom) + "\n")
	}
	if !e.Source.ExportedAt.IsZero() {
		b.WriteString("- Exported: " + e.Source.ExportedAt.UTC().Format("2006-01-02") + "\n")
	}
	b.WriteString("\nScrubbed for known credential patterns (best-effort redaction).\n")

	for _, ev := range e.Events {
		switch ev.Type {
		case EventUserMessage:
			b.WriteString("\n## User\n\n")
			writeMarkdownBlocks(&b, ev.Message)
		case EventAssistantMessage:
			b.WriteString("\n## Assistant\n\n")
			writeMarkdownBlocks(&b, ev.Message)
		case EventToolCall:
			name := "tool"
			if ev.Tool != nil && ev.Tool.Name != "" {
				name = ev.Tool.Name
			}
			b.WriteString("\n### Tool call: " + singleLineText(name) + "\n\n")
			input := map[string]any{}
			if ev.Tool != nil && ev.Tool.Input != nil {
				input = ev.Tool.Input
			}
			args, err := json.MarshalIndent(input, "", "  ")
			if err != nil {
				args = []byte("{}")
			}
			writeMarkdownFence(&b, string(args), "json")
		case EventToolResult:
			name := "tool"
			if ev.Tool != nil && ev.Tool.Name != "" {
				name = ev.Tool.Name
			}
			header := "\n### Tool result: " + singleLineText(name)
			if ev.Tool != nil && ev.Tool.IsError {
				header += " (error)"
			}
			b.WriteString(header + "\n\n")
			output := ""
			if ev.Tool != nil {
				output = ev.Tool.Output
			}
			writeMarkdownFence(&b, output, "")
		case EventCompaction:
			b.WriteString("\n## Compaction\n\n")
			if ev.Compaction != nil {
				if ev.Compaction.Summary != "" {
					b.WriteString(ev.Compaction.Summary)
					if !strings.HasSuffix(ev.Compaction.Summary, "\n") {
						b.WriteString("\n")
					}
					b.WriteString("\n")
				}
				fmt.Fprintf(&b, "(%d messages replaced, %d kept)\n",
					ev.Compaction.Replaced, ev.Compaction.Kept)
			} else {
				b.WriteString("(0 messages replaced, 0 kept)\n")
			}
		case EventSkillInvocation:
			name := "skill"
			if ev.Skill != nil && ev.Skill.Name != "" {
				name = ev.Skill.Name
			}
			b.WriteString("\n*Skill invoked: " + singleLineText(name) + "*\n")
		case EventCommandInvocation:
			name := "command"
			if ev.Command != nil && ev.Command.Name != "" {
				name = ev.Command.Name
			}
			b.WriteString("\n*Command invoked: " + singleLineText(name) + "*\n")
		case EventPermissionReview:
			if ev.PermissionReview != nil {
				fmt.Fprintf(&b, "\n*Auto-review: %s %s (%s) — %s*\n",
					singleLineText(ev.PermissionReview.Outcome),
					singleLineText(ev.PermissionReview.Tool),
					singleLineText(ev.PermissionReview.Category),
					singleLineText(ev.PermissionReview.Reason))
			}
		case EventModelSwitch:
			if ev.ModelSwitch != nil {
				line := "\n*Model switch"
				if ev.ModelSwitch.Model != "" {
					line += ": " + singleLineText(ev.ModelSwitch.Model)
				}
				if ev.ModelSwitch.Effort != "" {
					line += " (effort " + singleLineText(ev.ModelSwitch.Effort) + ")"
				}
				b.WriteString(line + "*\n")
			}
		}
	}

	return b.String()
}

// writeMarkdownBlocks writes the blocks of a message, joined by blank
// lines.
func writeMarkdownBlocks(b *strings.Builder, message *MessageInfo) {
	if message == nil {
		return
	}
	b.WriteString(strings.Join(message.Blocks, "\n\n"))
	b.WriteString("\n")
}

// writeMarkdownFence writes content inside a code fence whose length is
// one longer than the longest run of backticks in the content (at least
// three), so the content can never close the fence early.
func writeMarkdownFence(b *strings.Builder, content, info string) {
	fence := markdownFence(content)
	b.WriteString(fence + info + "\n")
	b.WriteString(content)
	if !strings.HasSuffix(content, "\n") {
		b.WriteString("\n")
	}
	b.WriteString(fence + "\n")
}

// markdownFence returns the backtick run that safely encloses content.
func markdownFence(content string) string {
	longest := 0
	run := 0
	for _, r := range content {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	n := longest + 1
	if n < 3 {
		n = 3
	}
	return strings.Repeat("`", n)
}

// singleLineText folds a metadata text into one line, so a value cannot
// break the Markdown header it sits in.
func singleLineText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// Import writes an exported session into the store as a new session and
// returns the identifier of the new session.
//
// The document must carry the export format tag and version 1. Its events
// are renumbered from 2 behind the new session_start event, the session
// events of the document are skipped defensively, and every event is
// redacted again: an imported file is untrusted input. The working
// directory of the new session is workDir (the importer's directory); the
// workdir of the export is a display name and is ignored, so an untrusted
// document can never point the new session at a directory of this machine.
// The name of the source, when it has one, is applied to the new session as
// a metadata event, like a fork starting with the library entry it was
// exported with.
//
// The write is atomic in the same sense as a fork: a new identifier is
// drawn, the transcript is created and synced through the writer, and any
// failure removes the partial file and releases the lock. The remembered
// markers are updated the way Create updates them.
func (s *Store) Import(data []byte, workDir string) (string, error) {
	if len(data) > maxImportBytes {
		return "", fmt.Errorf("session: the export is larger than the %d-byte import limit", maxImportBytes)
	}

	var exported Export
	if err := json.Unmarshal(trimByteOrderMark(data), &exported); err != nil {
		return "", fmt.Errorf("session: the import is not valid JSON: %w", err)
	}
	if exported.Format != ExportFormat {
		return "", fmt.Errorf("session: not a benett session export (format %q)", exported.Format)
	}
	if exported.Version != exportVersion {
		return "", fmt.Errorf("session: unsupported session export version %d (this build reads version %d)",
			exported.Version, exportVersion)
	}

	resolvedWorkDir := strings.TrimSpace(workDir)

	copied := make([]Event, 0, len(exported.Events))
	for _, ev := range exported.Events {
		switch ev.Type {
		case EventSessionStart, EventSessionEnd, EventSessionMetadata,
			EventRewind, EventRewindRedo:
			continue
		}
		kept := ev
		redactEvent(&kept)
		copied = append(copied, kept)
	}

	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return "", fmt.Errorf("session: create the sessions directory: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < createAttempts; attempt++ {
		newID := NewID(time.Now())
		info := SessionInfo{
			ID:      newID,
			Model:   exported.Source.Model,
			WorkDir: resolvedWorkDir,
			Version: exported.Source.Version,
		}
		if err := s.writeTranscript(newID, info, copied); err != nil {
			if errors.Is(err, ErrSessionExists) {
				lastErr = err
				continue
			}
			return "", err
		}

		if err := s.Remember(newID); err != nil {
			_ = os.Remove(s.Path(newID))
			return "", err
		}
		if info.WorkDir != "" {
			if err := s.RememberFor(info.WorkDir, newID); err != nil {
				_ = os.Remove(s.Path(newID))
				return "", err
			}
		}
		if exported.Source.Name != "" {
			if err := s.Rename(newID, exported.Source.Name); err != nil {
				_ = os.Remove(s.Path(newID))
				return "", err
			}
		}
		return newID, nil
	}
	return "", fmt.Errorf("session: no free identifier for the import after %d attempts: %w", createAttempts, lastErr)
}

// trimByteOrderMark removes the byte order mark of a file.
//
// An editor on Windows writes one without asking, and the JSON parser
// refuses a file that starts with it. The mark says how the file is
// encoded, not what it holds, so it is skipped.
func trimByteOrderMark(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}
