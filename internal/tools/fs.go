// The built-in filesystem tools read_file, write_file and edit_file,
// plus the interface assertions for all six filesystem tools (ls in
// ls.go, glob in glob.go, grep in grep.go; shared file plumbing in
// fsfile.go).
//
// They depend on nothing but the standard library: the tools are the bottom
// layer of the harness, and the agent loop, the permission system and the TUI
// all sit above them.

package tools

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/atomicfile"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

var (
	_ Tool = (*ReadFile)(nil)
	_ Tool = (*WriteFile)(nil)
	_ Tool = (*EditFile)(nil)
	_ Tool = (*Ls)(nil)
	_ Tool = (*Glob)(nil)
	_ Tool = (*Grep)(nil)
)

// ReadFile returns the contents of a text file, numbered line by line.
type ReadFile struct {
	resolver *workspace.Resolver
	workDir  string
	reads    *ReadRegistry
}

// NewReadFile returns a read_file tool.
func NewReadFile(options ...Option) *ReadFile {
	opts := applyOptions(options)
	return &ReadFile{resolver: opts.resolver, workDir: opts.workDir, reads: opts.reads}
}

// Name returns the tool name the model calls.
func (t *ReadFile) Name() string { return "read_file" }

// Policy implements PolicyProvider.
func (t *ReadFile) Policy() ToolPolicy {
	return ToolPolicy{
		ReadOnly: true,
		ReadPath: true,
		Scope:    ToolScope{Kind: ScopePath, Args: []string{"path"}},
		Category: "other",
		Subagent: SubagentInherited,
	}
}

// Description tells the model what the tool does.
func (t *ReadFile) Description() string {
	return "Read a text file and return its lines, each prefixed with the 1-based line number and a tab. " +
		"Use offset and limit to page through a large file. CRLF line endings are normalized to LF. " +
		"A file longer than 2000 lines is truncated with a marker unless a limit is given."
}

// ConcurrencySafe reports that the tool may run in parallel with others: its
// only shared state is the read registry, which is guarded by a mutex.
func (t *ReadFile) ConcurrencySafe(map[string]any) bool { return true }

// Schema returns the JSON Schema of the arguments.
func (t *ReadFile) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Path of the file to read, absolute or relative to the working directory.",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "1-based line number to start from. Defaults to the first line.",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of lines to return. Defaults to the whole file.",
			},
		},
		"required": []string{"path"},
	}
}

// Run reads the file and returns the requested window of lines.
func (t *ReadFile) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "read_file"); err != nil {
		return "", err
	}
	path, err := requireString("read_file", args, "path")
	if err != nil {
		return "", err
	}
	displayPath := path
	path = resolveIn(t.workDir, path)
	offset, hasOffset, err := optionalInt("read_file", args, "offset")
	if err != nil {
		return "", err
	}
	limit, hasLimit, err := optionalInt("read_file", args, "limit")
	if err != nil {
		return "", err
	}
	if hasOffset && offset < 1 {
		return "", fmt.Errorf("read_file: %s: offset must be 1 or greater, got %d", displayPath, offset)
	}
	if hasLimit && limit < 0 {
		return "", fmt.Errorf("read_file: %s: limit must not be negative, got %d", displayPath, limit)
	}

	content, size, valid, truncatedFile, rawHash, err := readNormalizedLimit("read_file", path, maxReadBytes)
	if err != nil {
		return "", err
	}
	if truncatedFile && t.reads != nil {
		if hash, hashErr := hashFileStream(path); hashErr == nil {
			rawHash = hash
		} else {
			rawHash = ""
		}
	}
	lines := splitLines(content)
	total := len(lines)

	start := 0
	if hasOffset {
		if offset > total {
			return "", fmt.Errorf("read_file: %s: offset %d is beyond the end of the file (%d lines)", path, offset, total)
		}
		start = offset - 1
	}

	end := total
	omitted := 0
	switch {
	case hasLimit:
		if start+limit < end {
			end = start + limit
		}
	case end-start > maxReadLines:
		end = start + maxReadLines
		omitted = total - end
	}

	var b strings.Builder
	for i := start; i < end; i++ {
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteByte('\t')
		b.WriteString(lines[i])
		b.WriteByte('\n')
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "%s [truncated %d lines]\n", ellipsis, omitted)
	}
	if truncatedFile {
		fmt.Fprintf(&b, "%s [file truncated at %d bytes]\n", ellipsis, maxReadBytes)
	}
	if !valid {
		fmt.Fprintf(&b, "%s [not valid UTF-8, %d bytes]\n", ellipsis, size)
	}
	if t.reads != nil && rawHash != "" {
		t.reads.register(canonicalToolKey(t.resolver, path), rawHash)
	}
	return b.String(), nil
}

// readOldForDiff reads the old content of a write_file target for the diff
// the result carries back to the model. It is best effort: a missing file is
// the empty file the write produces, and a file that cannot be read reports
// false so the diff is left out.
func readOldForDiff(path string) (string, bool) {
	old, err := readForPreview(path)
	if err != nil {
		return "", false
	}
	return old, true
}

// WriteFile creates or overwrites a file with the given content.
type WriteFile struct {
	resolver          *workspace.Resolver
	workDir           string
	snapshot          func(paths []string) error
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
	reads             *ReadRegistry
}

// NewWriteFile returns a write_file tool.
func NewWriteFile(options ...Option) *WriteFile {
	opts := applyOptions(options)
	return &WriteFile{
		resolver:          opts.resolver,
		workDir:           opts.workDir,
		snapshot:          opts.snapshot,
		sensitivePath:     opts.sensitivePath,
		sensitiveRootPath: opts.sensitiveRootPath,
		reads:             opts.reads,
	}
}

// Name returns the tool name the model calls.
func (t *WriteFile) Name() string { return "write_file" }

// Policy implements PolicyProvider.
func (t *WriteFile) Policy() ToolPolicy {
	return ToolPolicy{
		Edit:     true,
		Scope:    ToolScope{Kind: ScopePath, Args: []string{"path"}},
		Subagent: SubagentInherited,
	}
}

// Description tells the model what the tool does.
func (t *WriteFile) Description() string {
	return "Write a text file, creating the parent directories if needed and overwriting any existing file. " +
		"CRLF line endings in the content are normalized to LF. The content replaces the whole file, it is not merged."
}

// Schema returns the JSON Schema of the arguments.
func (t *WriteFile) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Path of the file to write, absolute or relative to the working directory.",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "Full content of the file.",
			},
		},
		"required": []string{"path", "content"},
	}
}

// CheckReadBeforeWrite reports whether an existing target was read in this
// session and has not changed since. It never writes or snapshots.
func (t *WriteFile) CheckReadBeforeWrite(args map[string]any) error {
	return checkReadBeforeWrite("write_file", t.reads, t.resolver, t.workDir, args)
}

// Run writes the content to the path.
func (t *WriteFile) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "write_file"); err != nil {
		return "", err
	}
	path, err := requireString("write_file", args, "path")
	if err != nil {
		return "", err
	}
	content, err := requireString("write_file", args, "content", true)
	if err != nil {
		return "", err
	}
	displayPath := path
	if t.resolver != nil {
		path, err = t.resolver.ResolveForWrite(path)
		if err != nil {
			return "", fmt.Errorf("write_file: %s: %w", displayPath, err)
		}
	} else {
		path = resolveIn(t.workDir, path)
	}
	// The read-before-write precondition is checked again here as a defense
	// for direct callers; the loop gates normally refuse earlier.
	if err := checkReadTarget(t.reads, t.resolver, "write_file", displayPath, path); err != nil {
		return "", err
	}
	// Read the old content for the diff the result carries back to the
	// model. It is best effort: the diff is left out when it cannot be
	// read. A sensitive target is never read for the diff at all: the
	// summary alone is the result, so a write cannot hand back the old
	// contents the read tools are forbidden to return.
	var (
		oldContent  string
		oldReadable bool
	)
	if !isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, path) {
		oldContent, oldReadable = readOldForDiff(path)
	}
	// The snapshot is taken at the point of no return: the arguments were
	// validated, and the file is about to change. A hook that fails stops
	// the write.
	if err := snapshotFor(t.snapshot, path); err != nil {
		return "", fmt.Errorf("write_file: %s: snapshot: %w", displayPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("write_file: %s: create parent directory: %w", path, err)
	}
	data := []byte(normalizeNewlines(content))
	mode := fs.FileMode(0o644)
	if info, statErr := os.Stat(path); statErr == nil {
		mode = info.Mode().Perm()
	}
	if err := atomicfile.WriteFile(path, data, mode); err != nil {
		return "", fmt.Errorf("write_file: %s: %w", displayPath, err)
	}
	if t.reads != nil {
		t.reads.register(canonicalToolKey(t.resolver, path), sha256Hex(data))
	}
	summary := fmt.Sprintf("wrote %s (%d bytes)", displayPath, len(data))
	if !oldReadable {
		return summary, nil
	}
	return appendDiff(summary, diffPart{path: displayPath, oldText: oldContent, newText: string(data)}), nil
}

// EditFile replaces an exact string in a file.
type EditFile struct {
	resolver          *workspace.Resolver
	workDir           string
	snapshot          func(paths []string) error
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
	reads             *ReadRegistry
}

// NewEditFile returns an edit_file tool.
func NewEditFile(options ...Option) *EditFile {
	opts := applyOptions(options)
	return &EditFile{
		resolver:          opts.resolver,
		workDir:           opts.workDir,
		snapshot:          opts.snapshot,
		sensitivePath:     opts.sensitivePath,
		sensitiveRootPath: opts.sensitiveRootPath,
		reads:             opts.reads,
	}
}

// Name returns the tool name the model calls.
func (t *EditFile) Name() string { return "edit_file" }

// Policy implements PolicyProvider.
func (t *EditFile) Policy() ToolPolicy {
	return ToolPolicy{
		Edit:     true,
		Scope:    ToolScope{Kind: ScopePath, Args: []string{"path"}},
		Subagent: SubagentInherited,
	}
}

// Description tells the model what the tool does.
func (t *EditFile) Description() string {
	return "Replace an exact string in a file. old_string must occur exactly once unless replace_all is true; " +
		"an ambiguous match is reported instead of guessed. The rest of the file is preserved byte for byte."
}

// Schema returns the JSON Schema of the arguments.
func (t *EditFile) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Path of the file to edit, absolute or relative to the working directory.",
			},
			"old_string": map[string]any{
				"type":        "string",
				"description": "Exact text to replace. It must occur exactly once unless replace_all is true.",
			},
			"new_string": map[string]any{
				"type":        "string",
				"description": "Text that replaces old_string.",
			},
			"replace_all": map[string]any{
				"type":        "boolean",
				"description": "Replace every occurrence instead of requiring a unique match. Defaults to false.",
			},
		},
		"required": []string{"path", "old_string", "new_string"},
	}
}

// CheckReadBeforeWrite reports whether an existing target was read in this
// session and has not changed since. It never writes or snapshots.
func (t *EditFile) CheckReadBeforeWrite(args map[string]any) error {
	return checkReadBeforeWrite("edit_file", t.reads, t.resolver, t.workDir, args)
}

// Run applies the replacement to the file.
func (t *EditFile) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "edit_file"); err != nil {
		return "", err
	}
	path, err := requireString("edit_file", args, "path")
	if err != nil {
		return "", err
	}
	displayPath := path
	if t.resolver != nil {
		path, err = t.resolver.ResolveForWrite(path)
		if err != nil {
			return "", fmt.Errorf("edit_file: %s: %w", displayPath, err)
		}
	} else {
		path = resolveIn(t.workDir, path)
	}
	oldString, err := requireString("edit_file", args, "old_string", true)
	if err != nil {
		return "", err
	}
	newString, err := requireString("edit_file", args, "new_string", true)
	if err != nil {
		return "", err
	}
	replaceAll, _, err := optionalBool("edit_file", args, "replace_all")
	if err != nil {
		return "", err
	}
	if oldString == "" {
		return "", fmt.Errorf("edit_file: %s: old_string must not be empty", path)
	}
	// The read-before-write precondition is checked again here as a defense
	// for direct callers; the loop gates normally refuse earlier. It runs
	// before the raw read so an unread, changed, unreadable or non-regular
	// target is refused by the guard with its own error.
	if err := checkReadTarget(t.reads, t.resolver, "edit_file", displayPath, path); err != nil {
		return "", err
	}

	raw, truncatedFile, err := readRawFile(path, maxReadBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("edit_file: %s: no such file or directory", displayPath)
		}
		return "", fmt.Errorf("edit_file: %s: %w", displayPath, err)
	}
	if truncatedFile {
		return "", fmt.Errorf("edit_file: %s: the file is larger than the %d-byte edit limit", path, maxReadBytes)
	}
	updated, replacements, err := replaceInFile(string(raw), oldString, newString, replaceAll)
	if err != nil {
		return "", fmt.Errorf("edit_file: %s: %w", displayPath, err)
	}
	// The snapshot runs after the replacement was validated and before the
	// file is written: a hook that fails leaves the file untouched.
	if err := snapshotFor(t.snapshot, path); err != nil {
		return "", fmt.Errorf("edit_file: %s: snapshot: %w", displayPath, err)
	}
	mode := fs.FileMode(0o644)
	if info, statErr := os.Stat(path); statErr == nil {
		mode = info.Mode().Perm()
	}
	if err := atomicfile.WriteFile(path, []byte(updated), mode); err != nil {
		return "", fmt.Errorf("edit_file: %s: %w", displayPath, err)
	}
	if t.reads != nil {
		t.reads.register(canonicalToolKey(t.resolver, path), sha256Hex([]byte(updated)))
	}
	summary := fmt.Sprintf("edited %s (%d replacement%s)", displayPath, replacements, pluralSuffix(replacements))
	if isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, path) {
		// A sensitive target is never shown in a diff: the summary alone
		// is the result.
		return summary, nil
	}
	return appendDiff(summary, diffPart{path: displayPath, oldText: string(raw), newText: updated}), nil
}
