package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ApplyPatch applies a multi-file, multi-hunk patch with context matching.
//
// It is the preferred edit tool: one call can change several files, and the
// patch states the surrounding context so the tool can find the right place
// even when the line numbers have drifted.
//
// The patch format is the one Claude Code uses:
//
//	*** Begin Patch
//	*** Update File: internal/app/app.go
//	@@ func Run
//	-	return nil
//	+	return session
//	*** Add File: notes.md
//	+first line
//	*** Delete File: old.md
//	*** End Patch
type ApplyPatch struct{}

// NewApplyPatch returns the apply_patch tool.
func NewApplyPatch() *ApplyPatch {
	return &ApplyPatch{}
}

// Name implements tools.Tool.
func (a *ApplyPatch) Name() string { return "apply_patch" }

// Description implements tools.Tool.
func (a *ApplyPatch) Description() string {
	return "Apply a multi-file patch with context matching. The patch uses the " +
		"*** Begin Patch / *** Update File / *** Add File / *** Delete File format, " +
		"with @@ starting each hunk. Context lines start with a space, removed " +
		"lines with a minus, added lines with a plus. Prefer this tool for " +
		"changes that touch more than one place or more than one file."
}

// Schema implements tools.Tool.
func (a *ApplyPatch) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"patch": map[string]any{
				"type":        "string",
				"description": "The patch to apply, starting with *** Begin Patch and ending with *** End Patch.",
			},
		},
		"required": []string{"patch"},
	}
}

// Run implements tools.Tool.
func (a *ApplyPatch) Run(_ context.Context, args map[string]any) (string, error) {
	patch, ok := args["patch"].(string)
	if !ok {
		return "", fmt.Errorf("apply_patch: missing patch argument")
	}

	ops, err := parsePatch(patch)
	if err != nil {
		return "", err
	}

	var summary []string
	for _, op := range ops {
		switch op.kind {
		case opAdd:
			if err := writeAddedFile(op.path, op.lines); err != nil {
				return "", err
			}
			summary = append(summary, fmt.Sprintf("A %s", op.path))
		case opDelete:
			if err := os.Remove(op.path); err != nil {
				return "", fmt.Errorf("apply_patch: delete %s: %w", op.path, err)
			}
			summary = append(summary, fmt.Sprintf("D %s", op.path))
		case opUpdate:
			changed, err := updateFile(op.path, op.lines)
			if err != nil {
				return "", err
			}
			summary = append(summary, fmt.Sprintf("M %s (%d hunk%s)", op.path, changed, plural(changed)))
		}
	}

	if len(summary) == 0 {
		return "", fmt.Errorf("apply_patch: the patch contains no operations")
	}
	return strings.Join(summary, "\n"), nil
}

// plural returns "s" for a count other than one.
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// patch operation kinds.
const (
	opAdd    = "add"
	opDelete = "delete"
	opUpdate = "update"
)

// patchOp is one operation of a patch.
type patchOp struct {
	kind  string
	path  string
	lines []string
}

// parsePatch parses the patch text into operations.
func parsePatch(text string) ([]patchOp, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	start, end := -1, -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if start < 0 && trimmed == "*** Begin Patch" {
			start = i
			continue
		}
		if trimmed == "*** End Patch" {
			end = i
			break
		}
	}
	if start < 0 {
		return nil, fmt.Errorf("apply_patch: the patch must start with *** Begin Patch")
	}
	if end < 0 {
		return nil, fmt.Errorf("apply_patch: the patch must end with *** End Patch")
	}

	var ops []patchOp
	var current *patchOp

	for _, line := range lines[start+1 : end] {
		trimmed := strings.TrimSpace(line)

		switch {
		case strings.HasPrefix(trimmed, "*** Add File:"):
			ops = append(ops, patchOp{kind: opAdd, path: strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Add File:"))})
			current = &ops[len(ops)-1]

		case strings.HasPrefix(trimmed, "*** Delete File:"):
			ops = append(ops, patchOp{kind: opDelete, path: strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Delete File:"))})
			current = nil

		case strings.HasPrefix(trimmed, "*** Update File:"):
			ops = append(ops, patchOp{kind: opUpdate, path: strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Update File:"))})
			current = &ops[len(ops)-1]

		default:
			if current == nil {
				continue
			}
			current.lines = append(current.lines, line)
		}
	}

	if len(ops) == 0 {
		return nil, fmt.Errorf("apply_patch: the patch contains no file operations")
	}
	return ops, nil
}

// writeAddedFile writes the content of an added file.
func writeAddedFile(path string, lines []string) error {
	var content strings.Builder
	for _, line := range lines {
		content.WriteString(strings.TrimPrefix(line, "+"))
		content.WriteString("\n")
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("apply_patch: create directory for %s: %w", path, err)
	}
	if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
		return fmt.Errorf("apply_patch: write %s: %w", path, err)
	}
	return nil
}

// hunk is one change of a file.
type hunk struct {
	// hint is the text after "@@", used to locate the hunk when the
	// context does not match exactly.
	hint string
	// before is the file content the hunk expects.
	before []string
	// after is the content the hunk writes.
	after []string
	// raw is the hunk as it was written, with the markers of every line.
	// The preview renders it as it is.
	raw []string
}

// updateFile applies the hunks of an update operation and returns how many
// hunks were applied.
func updateFile(path string, lines []string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("apply_patch: read %s: %w", path, err)
	}

	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	fileLines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")

	hunks, err := parseHunks(lines)
	if err != nil {
		return 0, fmt.Errorf("apply_patch: %s: %w", path, err)
	}

	cursor := 0
	applied := 0

	for i, h := range hunks {
		index, ok := findHunk(fileLines, h, cursor)
		if !ok {
			return applied, fmt.Errorf("apply_patch: %s: hunk %d did not apply: the context was not found%s\n%s",
				path, i+1, hunkHint(h), hunkExpectation(h))
		}

		rest := append([]string{}, fileLines[index+len(h.before):]...)
		updated := make([]string, 0, len(fileLines))
		updated = append(updated, fileLines[:index]...)
		updated = append(updated, h.after...)
		updated = append(updated, rest...)
		fileLines = updated

		cursor = index + len(h.after)
		applied++
	}

	out := strings.Join(fileLines, "\n")
	if out != "" {
		out += "\n"
	}
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		return applied, fmt.Errorf("apply_patch: write %s: %w", path, err)
	}
	return applied, nil
}

// hunkHint describes the hint of a hunk for an error message.
func hunkHint(h hunk) string {
	if h.hint == "" {
		return ""
	}
	return " (hint: " + h.hint + ")"
}

// hunkExpectation renders the context a hunk was looking for.
//
// The model cannot fix a hunk it cannot see, so the error says what the
// hunk expected to find.
func hunkExpectation(h hunk) string {
	if len(h.before) == 0 {
		return ""
	}

	const shown = 5
	lines := h.before
	suffix := ""
	if len(lines) > shown {
		lines = lines[:shown]
		suffix = fmt.Sprintf("\n… [%d more expected lines]", len(h.before)-shown)
	}

	var b strings.Builder
	b.WriteString("the hunk expected:\n")
	for _, line := range lines {
		b.WriteString("  " + line + "\n")
	}
	b.WriteString(strings.TrimSuffix(suffix, "\n"))
	return b.String()
}

// parseHunks splits the body of an update operation into hunks.
func parseHunks(lines []string) ([]hunk, error) {
	var hunks []hunk
	var current *hunk

	for _, line := range lines {
		if strings.HasPrefix(line, "@@") {
			hunks = append(hunks, hunk{hint: strings.TrimSpace(strings.TrimPrefix(line, "@@"))})
			current = &hunks[len(hunks)-1]
			continue
		}

		if current == nil {
			// Content before the first hunk marker is ignored: it is
			// usually a stray line, not a change.
			continue
		}

		current.raw = append(current.raw, line)

		switch {
		case strings.HasPrefix(line, "-"):
			current.before = append(current.before, line[1:])
		case strings.HasPrefix(line, "+"):
			current.after = append(current.after, line[1:])
		case strings.HasPrefix(line, " "):
			text := line[1:]
			current.before = append(current.before, text)
			current.after = append(current.after, text)
		default:
			// A line without a marker is context. Models drop the
			// leading space on blank lines more often than anything
			// else.
			current.before = append(current.before, line)
			current.after = append(current.after, line)
		}
	}

	if len(hunks) == 0 {
		return nil, fmt.Errorf("the update has no @@ hunk")
	}
	return hunks, nil
}

// findHunk locates the hunk in the file.
//
// It looks for the exact context first, starting at the cursor so several
// hunks apply in order. When the exact context is not there, it retries
// with the surrounding whitespace ignored, because a hunk that differs
// only in indentation is the same hunk for the caller.
func findHunk(fileLines []string, h hunk, cursor int) (int, bool) {
	if len(h.before) == 0 {
		return cursor, true
	}

	if index, ok := matchExact(fileLines, h.before, cursor); ok {
		return index, true
	}
	if index, ok := matchExact(fileLines, h.before, 0); ok {
		return index, true
	}
	if index, ok := matchLoose(fileLines, h.before, cursor); ok {
		return index, true
	}
	return 0, false
}

// matchExact finds the first exact occurrence of the block at or after the
// cursor.
func matchExact(fileLines, block []string, cursor int) (int, bool) {
	for i := cursor; i+len(block) <= len(fileLines); i++ {
		if linesEqual(fileLines[i:i+len(block)], block) {
			return i, true
		}
	}
	return 0, false
}

// matchLoose finds the first occurrence of the block, ignoring the
// surrounding whitespace of every line.
func matchLoose(fileLines, block []string, cursor int) (int, bool) {
	for i := cursor; i+len(block) <= len(fileLines); i++ {
		if linesEqualLoose(fileLines[i:i+len(block)], block) {
			return i, true
		}
	}
	return 0, false
}

// linesEqual reports whether two blocks are identical.
func linesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// linesEqualLoose reports whether two blocks are identical once the
// surrounding whitespace of every line is ignored.
func linesEqualLoose(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.TrimSpace(a[i]) != strings.TrimSpace(b[i]) {
			return false
		}
	}
	return true
}
