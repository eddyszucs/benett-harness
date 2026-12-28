package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/atomicfile"
	"github.com/eddyszucs/benett-harness/internal/workspace"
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
type ApplyPatch struct {
	resolver          *workspace.Resolver
	workDir           string
	snapshot          func(paths []string) error
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
	reads             *ReadRegistry
}

// NewApplyPatch returns the apply_patch tool.
func NewApplyPatch(options ...Option) *ApplyPatch {
	opts := applyOptions(options)
	return &ApplyPatch{
		resolver:          opts.resolver,
		workDir:           opts.workDir,
		snapshot:          opts.snapshot,
		sensitivePath:     opts.sensitivePath,
		sensitiveRootPath: opts.sensitiveRootPath,
		reads:             opts.reads,
	}
}

// Name implements tools.Tool.
func (a *ApplyPatch) Name() string { return "apply_patch" }

// Policy implements PolicyProvider.
func (a *ApplyPatch) Policy() ToolPolicy {
	return ToolPolicy{
		Edit:     true,
		Scope:    ToolScope{Kind: ScopePath, Patch: true},
		Subagent: SubagentInherited,
	}
}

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

// patchMutation is one file change staged by apply_patch. Nothing is
// written until every operation has been validated.
type patchMutation struct {
	path     string
	display  string
	data     []byte
	original []byte
	mode     os.FileMode
	remove   bool
	existed  bool
	changed  int
	kind     string

	// sensitive marks a target whose diff is left out of the result: the
	// summary line names the file, but its content is never shown in a
	// diff.
	sensitive bool
}

// CheckReadBeforeWrite reports whether every Update and Delete target of the
// patch was read in this session and has not changed since. An Add target is
// a new file and is skipped. The first unread or changed target refuses the
// whole patch. It never writes or snapshots.
func (a *ApplyPatch) CheckReadBeforeWrite(args map[string]any) error {
	if a.reads == nil {
		return nil
	}
	patch, ok := args["patch"].(string)
	if !ok {
		return nil
	}
	ops, ok := parsePatchForCheck(patch)
	if !ok {
		return nil
	}
	for i := range ops {
		op := &ops[i]
		if op.kind == opAdd {
			continue
		}
		resolved, ok := resolveForCheck(a.resolver, a.workDir, op.path)
		if !ok {
			// An unresolvable target is rejected by Run; keep checking
			// the remaining targets so an unread file still refuses the
			// whole patch before any hook or prompt.
			continue
		}
		if err := checkReadTarget(a.reads, a.resolver, "apply_patch", op.path, resolved); err != nil {
			return err
		}
	}
	return nil
}

// parsePatchForCheck parses a patch for the precondition check. A malformed
// patch reports false and is left for Run to report with its own error.
func parsePatchForCheck(patch string) ([]patchOp, bool) {
	ops, err := parsePatch(patch)
	if err != nil {
		return nil, false
	}
	return ops, true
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

	mutations := make([]patchMutation, 0, len(ops))
	seen := map[string]bool{}
	var summary []string

	for i := range ops {
		op := &ops[i]
		displayPath := op.path
		if a.resolver != nil {
			target, err := a.resolver.ResolveForWrite(op.path)
			if err != nil {
				return "", fmt.Errorf("apply_patch: %s: %w", displayPath, err)
			}
			op.path = target
		} else {
			op.path = resolveIn(a.workDir, op.path)
		}
		if seen[op.path] {
			return "", fmt.Errorf("apply_patch: %s appears more than once", displayPath)
		}
		seen[op.path] = true

		// The read-before-write precondition is checked again here as a
		// defense for direct callers; the loop gates normally refuse
		// earlier. Add is a new file and needs no prior read.
		if op.kind != opAdd {
			if err := checkReadTarget(a.reads, a.resolver, "apply_patch", displayPath, op.path); err != nil {
				return "", err
			}
		}

		mutation := patchMutation{
			path:      op.path,
			display:   displayPath,
			kind:      op.kind,
			mode:      0o644,
			sensitive: isSensitiveRoot(a.sensitiveRootPath, a.sensitivePath, op.path),
		}
		if info, statErr := os.Stat(op.path); statErr == nil {
			mutation.existed = true
			mutation.mode = info.Mode().Perm()
		} else if !os.IsNotExist(statErr) {
			return "", fmt.Errorf("apply_patch: %s: %w", displayPath, statErr)
		}

		switch op.kind {
		case opAdd:
			if mutation.existed {
				return "", fmt.Errorf("apply_patch: add %s: the file already exists", displayPath)
			}
			mutation.data = addedContent(op.lines)
			summary = append(summary, fmt.Sprintf("A %s", displayPath))
		case opDelete:
			if !mutation.existed {
				return "", fmt.Errorf("apply_patch: delete %s: the file does not exist", displayPath)
			}
			data, truncated, readErr := readRawFile(op.path, maxReadBytes)
			if readErr != nil {
				return "", fmt.Errorf("apply_patch: read %s: %w", displayPath, readErr)
			}
			if truncated {
				return "", fmt.Errorf("apply_patch: %s: the file is larger than the %d-byte edit limit", displayPath, maxReadBytes)
			}
			mutation.original = data
			mutation.remove = true
			summary = append(summary, fmt.Sprintf("D %s", displayPath))
		case opUpdate:
			if !mutation.existed {
				return "", fmt.Errorf("apply_patch: read %s: no such file or directory", displayPath)
			}
			data, truncated, readErr := readRawFile(op.path, maxReadBytes)
			if readErr != nil {
				return "", fmt.Errorf("apply_patch: read %s: %w", displayPath, readErr)
			}
			if truncated {
				return "", fmt.Errorf("apply_patch: %s: the file is larger than the %d-byte edit limit", displayPath, maxReadBytes)
			}
			updated, changed, applyErr := applyPatchContent(displayPath, data, op.lines)
			if applyErr != nil {
				return "", applyErr
			}
			mutation.original = data
			mutation.data = updated
			mutation.changed = changed
			summary = append(summary, fmt.Sprintf("M %s (%d hunk%s)", displayPath, changed, plural(changed)))
		}
		mutations = append(mutations, mutation)
	}

	if len(mutations) == 0 {
		return "", fmt.Errorf("apply_patch: the patch contains no operations")
	}

	// Every operation was validated against the current files: the patch
	// is about to change them, so the session snapshots all of the targets
	// first. A hook that fails stops the patch before anything is written.
	paths := make([]string, 0, len(mutations))
	for _, mutation := range mutations {
		paths = append(paths, mutation.path)
	}
	if err := snapshotFor(a.snapshot, paths...); err != nil {
		return "", fmt.Errorf("apply_patch: snapshot: %w", err)
	}

	committed := make([]patchMutation, 0, len(mutations))
	for _, mutation := range mutations {
		if err := commitMutation(mutation); err != nil {
			rollbackErr := rollbackMutations(committed)
			if rollbackErr != nil {
				// The disk is in an unknown state: forget every target so
				// the next attempt reads the file again before changing it.
				if a.reads != nil {
					for _, target := range mutations {
						a.reads.forget(canonicalToolKey(a.resolver, target.path))
					}
				}
				return "", fmt.Errorf("%w; rollback failed: %w", err, rollbackErr)
			}
			return "", err
		}
		committed = append(committed, mutation)
	}

	// Every mutation succeeded: refresh what the registry knows about the
	// patch targets so a follow-up call sees the new raw bytes.
	if a.reads != nil {
		for _, mutation := range mutations {
			key := canonicalToolKey(a.resolver, mutation.path)
			if mutation.remove {
				a.reads.forget(key)
				continue
			}
			a.reads.register(key, sha256Hex(mutation.data))
		}
	}

	parts := make([]diffPart, 0, len(mutations))
	for _, mutation := range mutations {
		if mutation.sensitive {
			continue
		}
		parts = append(parts, diffPart{
			path:    mutation.display,
			oldText: string(mutation.original),
			newText: string(mutation.data),
		})
	}
	return appendDiff(strings.Join(summary, "\n"), parts...), nil
}

// commitMutation applies one staged change.
func commitMutation(mutation patchMutation) error {
	if mutation.remove {
		if err := os.Remove(mutation.path); err != nil {
			return fmt.Errorf("apply_patch: delete %s: %w", mutation.display, err)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(mutation.path), 0o755); err != nil {
		return fmt.Errorf("apply_patch: create directory for %s: %w", mutation.display, err)
	}
	if err := atomicfile.WriteFile(mutation.path, mutation.data, mutation.mode); err != nil {
		return fmt.Errorf("apply_patch: write %s: %w", mutation.display, err)
	}
	return nil
}

// rollbackMutations restores the changes committed before a failure.
func rollbackMutations(committed []patchMutation) error {
	var first error
	for i := len(committed) - 1; i >= 0; i-- {
		mutation := committed[i]
		if !mutation.existed {
			if err := os.Remove(mutation.path); err != nil && !os.IsNotExist(err) && first == nil {
				first = err
			}
			continue
		}
		if err := atomicfile.WriteFile(mutation.path, mutation.original, mutation.mode); err != nil && first == nil {
			first = err
		}
	}
	return first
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

// addedContent builds the content of an added file.
func addedContent(lines []string) []byte {
	var content strings.Builder
	for _, line := range lines {
		content.WriteString(strings.TrimPrefix(line, "+"))
		content.WriteString("\n")
	}
	return []byte(content.String())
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

// applyPatchContent applies the hunks of one update to the raw content and
// returns the new bytes without writing them.
func applyPatchContent(displayPath string, data []byte, lines []string) ([]byte, int, error) {
	content := string(data)
	eol, mixed := detectEOL(content)
	if mixed {
		return nil, 0, fmt.Errorf("apply_patch: %s: the file mixes CRLF and LF line endings; apply_patch refuses to rewrite it", displayPath)
	}
	hadFinalNewline := strings.HasSuffix(content, "\n")
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	fileLines := strings.Split(strings.TrimSuffix(normalized, "\n"), "\n")

	hunks, err := parseHunks(lines)
	if err != nil {
		return nil, 0, fmt.Errorf("apply_patch: %s: %w", displayPath, err)
	}

	cursor := 0
	applied := 0

	for i, h := range hunks {
		index, ok := findHunk(fileLines, h, cursor)
		if !ok {
			return nil, applied, fmt.Errorf("apply_patch: %s: hunk %d did not apply: the context was not found%s\n%s",
				displayPath, i+1, hunkHint(h), hunkExpectation(h))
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
	if hadFinalNewline && out != "" {
		out += "\n"
	}
	if eol == "\r\n" {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	return []byte(out), applied, nil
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
