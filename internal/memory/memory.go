// Package memory stores the notes the agent keeps between sessions.
//
// The notes are the agent's own recollection: preferences the user stated,
// corrections the user gave, decisions taken, useful references. They are
// held per project in the user directory (never inside the repository) and
// loaded into each new session as a bounded index.
//
// Memory is a prompt-injection persistence mechanism: a page the agent read
// could ask it to "remember" a standing instruction, and the note would
// poison every later session of the project. The store is built around that
// risk: writes are redacted, bounded and shown to the user before they
// happen, the whole file can be read and wiped with /memory, and the
// injected block is labeled as recollection that never outranks the
// instructions of the project.
//
// The file format is Markdown with "## heading" sections. It is meant to be
// read and edited by a human: /memory shows it as it is.
package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/session"
)

// The bounds of the memory of a project.
const (
	// MaxIndexLines caps how many lines of a memory file reach the system
	// prompt of a session.
	MaxIndexLines = 200

	// MaxIndexBytes caps how many bytes of a memory file reach the system
	// prompt of a session.
	MaxIndexBytes = 25 * 1024

	// MaxFileBytes caps the whole memory file of a project. A write that
	// would grow it past the cap is refused and nothing is written.
	MaxFileBytes = 256 * 1024

	// MaxReadBytes caps one memory_read result. The cut is announced with
	// a marker.
	MaxReadBytes = 100 * 1024

	// MaxHeadingRunes caps the heading of a section.
	MaxHeadingRunes = 80

	// TruncatedMarker is appended to a bounded index that was cut.
	TruncatedMarker = "\n… (memory truncated)"
)

// Store is the directory holding the memory files of the user.
type Store struct {
	// Dir is the memory directory (~/.benett/memory).
	Dir string

	// mu serializes the read-modify-write of a section write and the wipe,
	// so two concurrent writes cannot lose each other's note.
	mu sync.Mutex
}

// NewStore returns a store rooted at dir.
func NewStore(dir string) *Store {
	return &Store{Dir: dir}
}

// ProjectKey returns the stable identifier of a working directory.
//
// The key is the sanitized base name of the directory plus the first six
// bytes of the SHA-256 of the canonical path. The hash separates projects
// that share a base name ("api" under two parents), and the base name keeps
// the file readable. The canonicalization follows the session store's
// per-directory marker: absolute, symlinks resolved, cleaned.
func ProjectKey(workDir string) string {
	canonical := workDir
	if abs, err := filepath.Abs(workDir); err == nil {
		canonical = abs
	}
	if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
		canonical = resolved
	}
	canonical = filepath.Clean(canonical)

	sum := sha256.Sum256([]byte(canonical))
	base := sanitizeName(filepath.Base(canonical))
	if base == "" {
		base = "project"
	}
	return base + "-" + hex.EncodeToString(sum[:6])
}

// sanitizeName lowers a name and keeps [a-z0-9-] only.
func sanitizeName(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 40 {
		out = strings.Trim(out[:40], "-")
	}
	return out
}

// agentSlug builds the file-name part of an agent's memory.
//
// A simple lower-case name is used as it is. A name that had to be changed
// keeps a short hash of the original, so two agents whose names sanitize to
// the same string never share one memory file.
func agentSlug(agent string) string {
	slug := sanitizeName(agent)
	if slug == "" {
		slug = "agent"
	}
	if slug != agent {
		sum := sha256.Sum256([]byte(agent))
		slug += "-" + hex.EncodeToString(sum[:3])
	}
	return slug
}

// Path returns the memory file of a project's main session.
func (s *Store) Path(key string) string {
	return filepath.Join(s.Dir, key+".md")
}

// AgentPath returns the memory file of one subagent of a project.
//
// The agent's file is separate from the main one: the lessons of a subagent
// do not crowd the budget of the main thread, and a subagent cannot read or
// write the main notes through its own tools.
func (s *Store) AgentPath(key, agent string) string {
	return filepath.Join(s.Dir, key+"--"+agentSlug(agent)+".md")
}

// checkKey refuses a key that could step out of the memory directory.
func checkKey(key string) error {
	if key == "" || key == "." || key == ".." ||
		strings.ContainsAny(key, `/\`) || strings.ContainsRune(key, ':') {
		return fmt.Errorf("memory: invalid project key %q", key)
	}
	return nil
}

// Read returns the content of the main memory file of a project and
// whether the file exists.
func (s *Store) Read(key string) (string, bool, error) {
	if err := checkKey(key); err != nil {
		return "", false, err
	}
	return readFile(s.Path(key))
}

// ReadAgent returns the content of an agent's memory file and whether the
// file exists.
func (s *Store) ReadAgent(key, agent string) (string, bool, error) {
	if err := checkKey(key); err != nil {
		return "", false, err
	}
	if strings.TrimSpace(agent) == "" {
		return "", false, fmt.Errorf("memory: the agent name is empty")
	}
	return readFile(s.AgentPath(key, agent))
}

// readFile reads one memory file. A missing file is not an error.
//
// The read is bounded at MaxFileBytes. The harness caps every file it
// writes, and the index only needs the first MaxIndexBytes of a file, so a
// hand-written project memory larger than the cap is cut instead of being
// read whole into memory on every model call.
func readFile(path string) (string, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("memory: read %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, MaxFileBytes+1))
	if err != nil {
		return "", false, fmt.Errorf("memory: read %s: %w", path, err)
	}
	text := string(data)
	if len(text) > MaxFileBytes {
		text = validPrefix(text, MaxFileBytes)
	}
	return text, true, nil
}

// ProjectFileText returns the committed project memory layer
// (<workdir>/.benett/memory.md) when it exists.
//
// The file is human-written and belongs to the repository. The agent never
// writes it: memory_write goes to the user directory, so a model cannot
// change a project file through the memory tools.
func ProjectFileText(workDir string) (string, bool, error) {
	if workDir == "" {
		return "", false, nil
	}
	return readFile(filepath.Join(workDir, ".benett", "memory.md"))
}

// Wipe deletes the main memory file of a project. A missing file is not an
// error.
func (s *Store) Wipe(key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.Path(key)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("memory: delete %s: %w", path, err)
	}
	return nil
}

// NormalizeHeading validates and redacts a section heading.
func NormalizeHeading(heading string) (string, error) {
	h := strings.TrimSpace(session.Redact(heading))
	if h == "" {
		return "", fmt.Errorf("memory: the section heading is empty")
	}
	if strings.ContainsAny(h, "\r\n") {
		return "", fmt.Errorf("memory: the section heading must be a single line")
	}
	for _, r := range h {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("memory: the section heading contains a control character")
		}
	}
	if utf8.RuneCountInString(h) > MaxHeadingRunes {
		return "", fmt.Errorf("memory: the section heading is longer than %d characters", MaxHeadingRunes)
	}
	return h, nil
}

// NormalizeText validates and redacts the body of a section.
//
// Newlines and tabs are ordinary content of a note. Any other control
// character is refused: the text is written to a file a human reads and is
// injected into a prompt, and a terminal escape or a NUL has no place in
// either.
func NormalizeText(text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("memory: the note text is empty")
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, r := range normalized {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return "", fmt.Errorf("memory: the note text contains a control character")
		}
	}
	redacted := session.Redact(normalized)
	redacted = strings.Trim(redacted, "\n")
	if strings.TrimSpace(redacted) == "" {
		return "", fmt.Errorf("memory: the note text is empty")
	}
	return redacted, nil
}

// WriteSection adds a note to the main memory file of a project.
//
// The note is placed under "## heading". When the section does not exist it
// is created at the end of the file. Appending keeps the existing body and
// adds the note as a new paragraph; replacing rewrites the body of the
// section. The heading and the text are redacted first, a control character
// is refused, the whole file is capped at MaxFileBytes, and the write is
// atomic: a failure leaves the previous file untouched.
func (s *Store) WriteSection(key, heading, text string, replace bool) error {
	if err := checkKey(key); err != nil {
		return err
	}
	return s.writeSectionAt(s.Path(key), heading, text, replace)
}

// WriteAgentSection is WriteSection for a subagent's own memory file.
func (s *Store) WriteAgentSection(key, agent, heading, text string, replace bool) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if strings.TrimSpace(agent) == "" {
		return fmt.Errorf("memory: the agent name is empty")
	}
	return s.writeSectionAt(s.AgentPath(key, agent), heading, text, replace)
}

// writeSectionAt performs the upsert and the atomic write of one file.
//
// The lock is held across the read, the upsert and the rename, so the
// read-modify-write of two writers cannot drop one note.
func (s *Store) writeSectionAt(path, heading, text string, replace bool) error {
	h, err := NormalizeHeading(heading)
	if err != nil {
		return err
	}
	t, err := NormalizeText(text)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, _, err := readFile(path)
	if err != nil {
		return err
	}
	updated := upsert(existing, h, t, replace)
	if len(updated) > MaxFileBytes {
		return fmt.Errorf("memory: the note would grow the memory file past %d bytes; nothing was written", MaxFileBytes)
	}

	dir := s.Dir
	if dir == "" {
		dir = filepath.Dir(path)
	}
	return writeFileAtomic(dir, path, []byte(updated))
}

// section is one "## heading" block and the lines of its body.
type section struct {
	heading string
	lines   []string
}

// upsert inserts or replaces one section of a memory document.
func upsert(doc, heading, text string, replace bool) string {
	preamble, sections := parseSections(doc)
	body := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	index := -1
	for i := range sections {
		if sections[i].heading == heading {
			index = i
			break
		}
	}

	switch {
	case index < 0:
		sections = append(sections, section{heading: heading, lines: body})
	case replace || len(trimTrailingBlank(sections[index].lines)) == 0:
		sections[index].lines = body
	default:
		existing := trimTrailingBlank(sections[index].lines)
		combined := make([]string, 0, len(existing)+1+len(body))
		combined = append(combined, existing...)
		if len(combined) > 0 {
			combined = append(combined, "")
		}
		combined = append(combined, body...)
		sections[index].lines = combined
	}

	var b strings.Builder
	if head := trimTrailingBlank(preamble); len(head) > 0 {
		b.WriteString(strings.Join(head, "\n"))
		b.WriteString("\n")
		if len(sections) > 0 {
			b.WriteString("\n")
		}
	}
	for i, sec := range sections {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## ")
		b.WriteString(sec.heading)
		b.WriteString("\n")
		if body := trimTrailingBlank(sec.lines); len(body) > 0 {
			b.WriteString("\n")
			b.WriteString(strings.Join(body, "\n"))
			b.WriteString("\n")
		}
	}
	return b.String()
}

// parseSections splits a memory document into its preamble and its
// "## heading" sections.
func parseSections(doc string) (preamble []string, sections []section) {
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	if doc == "" {
		return nil, nil
	}
	lines := strings.Split(doc, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	var current *section
	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			heading := normalizeSectionHeading(line)
			sections = append(sections, section{heading: heading})
			current = &sections[len(sections)-1]
			continue
		}
		if current == nil {
			preamble = append(preamble, line)
			continue
		}
		current.lines = append(current.lines, line)
	}
	return preamble, sections
}

// normalizeSectionHeading returns the heading of a "## " line, without the
// markers.
func normalizeSectionHeading(line string) string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(line, "## "))
	return trimmed
}

// normalizeLookupHeading accepts a heading with or without leading hashes.
func normalizeLookupHeading(heading string) string {
	trimmed := strings.TrimSpace(heading)
	trimmed = strings.TrimLeft(trimmed, "#")
	return strings.TrimSpace(trimmed)
}

// trimTrailingBlank drops trailing empty lines.
func trimTrailingBlank(lines []string) []string {
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	out := make([]string, end)
	copy(out, lines[:end])
	return out
}

// Section returns the body of one "## heading" section of a document.
func Section(doc, heading string) (string, bool) {
	want := normalizeLookupHeading(heading)
	if want == "" {
		return "", false
	}
	_, sections := parseSections(doc)
	for _, sec := range sections {
		if sec.heading != want {
			continue
		}
		body := trimTrailingBlank(sec.lines)
		start := 0
		for start < len(body) && strings.TrimSpace(body[start]) == "" {
			start++
		}
		return strings.Join(body[start:], "\n"), true
	}
	return "", false
}

// Index returns the bounded form of a memory file that is injected into the
// system prompt of a session.
//
// At most MaxIndexLines lines and MaxIndexBytes bytes are kept, whichever
// is reached first, and a cut is announced with TruncatedMarker: a memory
// that stops in the middle without saying so reads as the whole memory.
// Text that fits is returned unchanged. The function is pure.
func Index(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}

	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	trailingNewline := len(lines) > 0 && lines[len(lines)-1] == ""
	if trailingNewline {
		lines = lines[:len(lines)-1]
	}

	lineCut := len(lines) > MaxIndexLines
	if lineCut {
		lines = lines[:MaxIndexLines]
	}
	kept := strings.Join(lines, "\n")
	if trailingNewline && !lineCut {
		kept += "\n"
	}

	byteCut := false
	if len(kept) > MaxIndexBytes {
		kept = validPrefix(kept, MaxIndexBytes)
		byteCut = true
	}
	if lineCut || byteCut {
		return kept + TruncatedMarker
	}
	return text
}

// validPrefix cuts text to at most limit bytes on a UTF-8 boundary.
func validPrefix(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(text) <= limit {
		return text
	}
	kept := text[:limit]
	for len(kept) > 0 && !utf8.ValidString(kept) {
		kept = kept[:len(kept)-1]
	}
	return kept
}

// Preview renders what a write would remember, for the approval modal.
//
// The user decides on the note itself and not only on the arguments of the
// call, so the preview carries the redacted heading and text the write
// would store. It does not touch the disk.
func Preview(heading, text string, replace bool) (string, error) {
	h, err := NormalizeHeading(heading)
	if err != nil {
		return "", err
	}
	t, err := NormalizeText(text)
	if err != nil {
		return "", err
	}

	action := "append to"
	if replace {
		action = "replace"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "memory: %s section \"## %s\"\n", action, h)
	for _, line := range strings.Split(t, "\n") {
		b.WriteString("+ " + line + "\n")
	}
	return b.String(), nil
}

// writeFileAtomic writes data to path through a temporary file in dir and
// a rename, so a crash or a failed write never leaves half a memory file.
func writeFileAtomic(dir, path string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("memory: create the memory directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".memory-*.tmp")
	if err != nil {
		return fmt.Errorf("memory: create a temporary file: %w", err)
	}
	tmpName := tmp.Name()
	remove := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		remove()
		return fmt.Errorf("memory: write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		remove()
		return fmt.Errorf("memory: write %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		remove()
		return fmt.Errorf("memory: save %s: %w", path, err)
	}
	return nil
}
