// The built-in filesystem tools: read_file, write_file, edit_file, ls, glob
// and grep.
//
// They depend on nothing but the standard library: the tools are the bottom
// layer of the harness, and the agent loop, the permission system and the TUI
// all sit above them.

package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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

const (
	// maxReadLines is how many lines read_file returns when the caller
	// does not ask for a specific window.
	maxReadLines = 2000

	// maxGrepMatches caps how many matches grep returns to the model.
	maxGrepMatches = 100

	// maxReadBytes bounds one file read. It is deliberately larger than
	// the normal read window so paging remains useful, but small enough
	// that a pathological file cannot exhaust memory.
	maxReadBytes = 8 << 20

	// maxListEntries and maxGlobMatches bound a directory listing and a
	// glob. A tree with more entries is reported as truncated.
	maxListEntries = 2000
	maxGlobMatches = 5000

	// gitDirName is never traversed and never matched.
	gitDirName = ".git"

	// ellipsis prefixes the markers that announce a truncated result.
	ellipsis = "…"
)

// resolveIn resolves a path a tool works on against the working directory
// of the tool.
//
// A relative path is joined without a lexical Clean, so a ".." after a
// symbolic link or junction keeps the filesystem-order meaning the permission
// resolver reads. When the path needs resolver resolution and a resolver can
// be built, the path is pre-resolved through the shared workspace resolver
// instead: Win32 collapses ".." lexically before it follows a reparse point,
// and a walker root containing ".." would otherwise have its children
// re-cleaned lexically by filepath.Join. The resolver walks components
// literally (exact "." skipped, exact ".." popped); paths carrying Windows
// alias spellings (".. ", "...", trailing dots) are pre-resolved through it
// so the tool opens the same spelling the permission layer analyzed. A path
// without such
// components keeps its spelling, and resolution errors fall back to the raw
// joined spelling. An absolute path with no working directory builds the
// resolver from its volume root.
func resolveIn(workDir, path string) string {
	if path == "" {
		return path
	}
	if filepath.Separator == '\\' {
		path = strings.ReplaceAll(path, "/", `\`)
	}
	if needsResolverResolution(path) {
		base := workDir
		if base == "" && filepath.IsAbs(path) {
			base = volumeRootForPath(path)
		}
		if base != "" {
			if resolver, err := workspace.New(base, nil); err == nil {
				if resolved, err := resolver.Resolve(path); err == nil {
					return resolved
				}
			}
		}
	}
	if workDir == "" || filepath.IsAbs(path) {
		return path
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(workDir, sep) {
		return workDir + path
	}
	return workDir + sep + path
}

// needsResolverResolution reports whether path carries a component that the
// tools must resolve through the workspace resolver before the operating
// system or a walker sees it: a ".." (also when written with trailing
// spaces), and on Windows an all-dot/space component, a trailing dot or
// space on any component, an alternate data stream colon on the final
// component, or a drive-relative first component of a non-rooted path.
func needsResolverResolution(path string) bool {
	if filepath.Separator == '\\' {
		path = strings.ReplaceAll(path, "/", `\`)
	}
	rooted := strings.HasPrefix(path, string(filepath.Separator))
	parts := strings.Split(path, string(filepath.Separator))
	for i, part := range parts {
		if part == "" {
			continue
		}
		if strings.TrimRight(part, " ") == ".." {
			return true
		}
		if runtime.GOOS != "windows" {
			continue
		}
		if part != "." && strings.TrimRight(part, ". ") != part {
			return true
		}
		driveRelative := i == 0 && !rooted && len(part) > 2 && part[1] == ':'
		if driveRelative {
			c := part[0]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				return true
			}
		}
		if i == len(parts)-1 && strings.Contains(part, ":") {
			if i == 0 && !rooted && isDriveRelativePrefix(part) {
				continue
			}
			return true
		}
	}
	return false
}

// isDriveRelativePrefix reports whether part begins with a drive letter and
// a colon, such as "C:foo".
func isDriveRelativePrefix(part string) bool {
	if len(part) < 2 || part[1] != ':' {
		return false
	}
	c := part[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// volumeRootForPath returns the existing root a resolver can be built from
// for an absolute path with no working directory: the volume root on
// Windows, or "/" elsewhere.
func volumeRootForPath(path string) string {
	volume := filepath.VolumeName(path)
	if volume == "" {
		return string(filepath.Separator)
	}
	return volume + string(filepath.Separator)
}

// isSensitivePath reports whether a sensitive-path check refuses path. A nil
// check refuses nothing, so a tool built without one behaves as before.
func isSensitivePath(check func(string) bool, path string) bool {
	return check != nil && check(path)
}

// isSensitiveRoot reports whether a sensitive-path root check refuses path.
// The entry check is the fallback when no separate root check was given.
func isSensitiveRoot(root, walk func(string) bool, path string) bool {
	if root != nil {
		return root(path)
	}
	return isSensitivePath(walk, path)
}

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
	if t.reads == nil {
		return nil
	}
	path, ok := checkPathArg("write_file", args, "path")
	if !ok {
		return nil
	}
	resolved, ok := resolveForCheck(t.resolver, t.workDir, path)
	if !ok {
		return nil
	}
	return checkReadTarget(t.reads, t.resolver, "write_file", path, resolved)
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
	if err := atomicWriteFile(path, data, mode); err != nil {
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
	if t.reads == nil {
		return nil
	}
	path, ok := checkPathArg("edit_file", args, "path")
	if !ok {
		return nil
	}
	resolved, ok := resolveForCheck(t.resolver, t.workDir, path)
	if !ok {
		return nil
	}
	return checkReadTarget(t.reads, t.resolver, "edit_file", path, resolved)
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
	if err := atomicWriteFile(path, []byte(updated), mode); err != nil {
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

// Ls lists the entries of a directory.
type Ls struct {
	workDir           string
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
}

// NewLs returns an ls tool.
func NewLs(options ...Option) *Ls {
	opts := applyOptions(options)
	return &Ls{workDir: opts.workDir, sensitivePath: opts.sensitivePath, sensitiveRootPath: opts.sensitiveRootPath}
}

// Name returns the tool name the model calls.
func (t *Ls) Name() string { return "ls" }

// Description tells the model what the tool does.
func (t *Ls) Description() string {
	return "List the entries of a directory as \"<mode> <size> <modtime> <name>\", one per line, " +
		"directories first and then files, each group sorted by name. " +
		"With recursive the whole tree is walked and the .git directory is skipped."
}

// ConcurrencySafe reports that the tool may run in parallel with others: it
// holds only the immutable working directory and keeps no state between calls.
func (t *Ls) ConcurrencySafe(map[string]any) bool { return true }

// Schema returns the JSON Schema of the arguments.
func (t *Ls) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Directory to list. Defaults to the working directory.",
			},
			"recursive": map[string]any{
				"type":        "boolean",
				"description": "Walk the whole tree. Defaults to false.",
			},
		},
		"required": []string{},
	}
}

// Run lists the directory.
func (t *Ls) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "ls"); err != nil {
		return "", err
	}
	dir, err := optionalString("ls", args, "path", ".")
	if err != nil {
		return "", err
	}
	dir = resolveIn(t.workDir, dir)
	recursive, _, err := optionalBool("ls", args, "recursive")
	if err != nil {
		return "", err
	}
	if isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, dir) {
		return "", fmt.Errorf("ls: %s: sensitive path", dir)
	}

	var b strings.Builder
	if recursive {
		budget := maxListEntries
		if err := writeTree(&b, ctx, dir, "", &budget, t.sensitivePath); err != nil {
			return "", err
		}
		if budget == 0 {
			fmt.Fprintf(&b, "%s [listing truncated at %d entries]\n", ellipsis, maxListEntries)
		}
		return b.String(), nil
	}
	entries, err := listEntries(dir, t.sensitivePath)
	if err != nil {
		return "", err
	}
	truncated := len(entries) > maxListEntries
	if truncated {
		entries = entries[:maxListEntries]
	}
	for _, e := range entries {
		b.WriteString(e.format(e.name))
		b.WriteByte('\n')
	}
	if truncated {
		fmt.Fprintf(&b, "%s [listing truncated at %d entries]\n", ellipsis, maxListEntries)
	}
	return b.String(), nil
}

// Glob finds files by name pattern.
type Glob struct {
	workDir           string
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
}

// NewGlob returns a glob tool.
func NewGlob(options ...Option) *Glob {
	opts := applyOptions(options)
	return &Glob{workDir: opts.workDir, sensitivePath: opts.sensitivePath, sensitiveRootPath: opts.sensitiveRootPath}
}

// Name returns the tool name the model calls.
func (t *Glob) Name() string { return "glob" }

// Description tells the model what the tool does.
func (t *Glob) Description() string {
	return "Find files by pattern, e.g. \"**/*.go\" or \"app/code/**/OrderExporter.php\". " +
		"Patterns use forward slashes; \"**\" matches zero or more path segments. " +
		"The matching file paths are returned one per line, newest first. The .git directory is never matched."
}

// ConcurrencySafe reports that the tool may run in parallel with others: it
// holds only the immutable working directory and keeps no state between calls.
func (t *Glob) ConcurrencySafe(map[string]any) bool { return true }

// Schema returns the JSON Schema of the arguments.
func (t *Glob) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "Glob pattern, e.g. \"**/*.go\". \"**\" matches zero or more path segments.",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "Directory the pattern is relative to. Defaults to the working directory.",
			},
		},
		"required": []string{"pattern"},
	}
}

// Run walks the tree and returns the matching files.
func (t *Glob) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "glob"); err != nil {
		return "", err
	}
	pattern, err := requireString("glob", args, "pattern")
	if err != nil {
		return "", err
	}
	base, err := optionalString("glob", args, "path", ".")
	if err != nil {
		return "", err
	}
	base = resolveIn(t.workDir, base)

	root, segments := globRoot(base, pattern)
	if len(segments) == 0 {
		return "", fmt.Errorf("glob: %q is not a usable pattern", pattern)
	}
	if isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, root) {
		return "", fmt.Errorf("glob: %s: sensitive path", root)
	}
	if target, ok := staticGlobTarget(root, segments); ok && isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, target) {
		return "", fmt.Errorf("glob: %s: sensitive path", target)
	}

	var (
		matches   []globMatch
		truncated bool
	)
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if isSensitivePath(t.sensitivePath, p) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if len(matches) >= maxGlobMatches {
			truncated = true
			return fs.SkipAll
		}
		if d.IsDir() {
			if d.Name() == gitDirName {
				return fs.SkipDir
			}
			return nil
		}
		// A file whose relative path or metadata cannot be read is
		// skipped rather than failing the whole walk.
		rel, relErr := filepath.Rel(root, p)
		if relErr == nil && matchSegments(segments, splitPathSegments(rel)) {
			info, infoErr := d.Info()
			if infoErr == nil {
				matches = append(matches, globMatch{path: filepath.Join(root, rel), mod: info.ModTime()})
			}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("glob: %s: %w", pattern, err)
	}

	sort.Slice(matches, func(i, j int) bool {
		if !matches[i].mod.Equal(matches[j].mod) {
			return matches[i].mod.After(matches[j].mod)
		}
		return matches[i].path < matches[j].path
	})

	var b strings.Builder
	for _, m := range matches {
		b.WriteString(m.path)
		b.WriteByte('\n')
	}
	if truncated {
		fmt.Fprintf(&b, "%s [glob truncated at %d matches]\n", ellipsis, maxGlobMatches)
	}
	return b.String(), nil
}

// Grep searches file contents with a regular expression.
type Grep struct {
	workDir           string
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
}

// NewGrep returns a grep tool.
func NewGrep(options ...Option) *Grep {
	opts := applyOptions(options)
	return &Grep{workDir: opts.workDir, sensitivePath: opts.sensitivePath, sensitiveRootPath: opts.sensitiveRootPath}
}

// Name returns the tool name the model calls.
func (t *Grep) Name() string { return "grep" }

// Description tells the model what the tool does.
func (t *Grep) Description() string {
	return "Search file contents with a Go regular expression. In \"files\" mode every matching line is reported as " +
		"\"path:line\", in \"content\" mode as \"path:line:text\". " +
		"Use context to add the lines around a match, and patterns to search for several expressions at once. " +
		"Binary files and the .git directory are skipped, and at most 100 matches are returned; " +
		"offset and limit page through the rest."
}

// ConcurrencySafe reports that the tool may run in parallel with others: it
// holds only the immutable working directory and keeps no state between calls.
func (t *Grep) ConcurrencySafe(map[string]any) bool { return true }

// Schema returns the JSON Schema of the arguments.
func (t *Grep) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "Go regular expression to search for.",
			},
			"patterns": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "More expressions to search for. The result is the union of all of them.",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "Directory or file to search. Defaults to the working directory.",
			},
			"glob": map[string]any{
				"type":        "string",
				"description": "Glob filter applied to the file names, e.g. \"*.go\".",
			},
			"ignore_case": map[string]any{
				"type":        "boolean",
				"description": "Match case-insensitively. Defaults to false.",
			},
			"output_mode": map[string]any{
				"type":        "string",
				"description": "\"files\" (default) or \"content\".",
				"enum":        []string{"files", "content"},
			},
			"context": map[string]any{
				"type":        "integer",
				"description": "Number of lines to show around each match. Needs output_mode \"content\".",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "Number of matches to skip. Use it to page through the results.",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of matches to return. Defaults to 100.",
			},
		},
		"required": []string{"pattern"},
	}
}

// Run searches the tree and returns the matches.
func (t *Grep) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "grep"); err != nil {
		return "", err
	}
	pattern, err := requireString("grep", args, "pattern")
	if err != nil {
		return "", err
	}
	more, err := optionalStringSlice("grep", args, "patterns")
	if err != nil {
		return "", err
	}
	root, err := optionalString("grep", args, "path", ".")
	if err != nil {
		return "", err
	}
	root = resolveIn(t.workDir, root)
	filter, err := optionalString("grep", args, "glob", "")
	if err != nil {
		return "", err
	}
	ignoreCase, _, err := optionalBool("grep", args, "ignore_case")
	if err != nil {
		return "", err
	}
	mode, err := optionalString("grep", args, "output_mode", "files")
	if err != nil {
		return "", err
	}
	if mode != "files" && mode != "content" {
		return "", fmt.Errorf("grep: invalid output_mode %q, use \"files\" or \"content\"", mode)
	}
	contextLines, hasContext, err := optionalInt("grep", args, "context")
	if err != nil {
		return "", err
	}
	if hasContext && contextLines < 0 {
		return "", fmt.Errorf("grep: context must not be negative, got %d", contextLines)
	}
	if hasContext && contextLines > 0 && mode != "content" {
		return "", fmt.Errorf("grep: context needs output_mode %q", "content")
	}
	offset, hasOffset, err := optionalInt("grep", args, "offset")
	if err != nil {
		return "", err
	}
	if hasOffset && offset < 0 {
		return "", fmt.Errorf("grep: offset must not be negative, got %d", offset)
	}
	limit, hasLimit, err := optionalInt("grep", args, "limit")
	if err != nil {
		return "", err
	}
	if hasLimit && limit < 1 {
		return "", fmt.Errorf("grep: limit must be 1 or greater, got %d", limit)
	}
	if !hasLimit {
		limit = maxGrepMatches
	}

	re, err := compileGrepPattern(pattern, more, ignoreCase)
	if err != nil {
		return "", err
	}
	if isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, root) {
		return "", fmt.Errorf("grep: %s: sensitive path", root)
	}

	var (
		b         strings.Builder
		seen      int
		shown     int
		truncated bool
		skipped   int
	)
	// stopWalk ends the walk once the match window is full, without
	// reporting it as an error.
	stopWalk := errors.New("stop walk")
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if isSensitivePath(t.sensitivePath, p) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == gitDirName {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if filter != "" && !fileMatchesFilter(root, p, d.Name(), filter) {
			return nil
		}
		lines, ok := readSearchableFile(p)
		if !ok {
			// One unreadable or pathological file must not fail a search
			// of the rest of the tree.
			skipped++
			return nil
		}

		// lastEmitted keeps a line from being written twice, when the
		// context of two matches overlaps.
		lastEmitted := 0
		emit := func(lineNo int, text string, matched bool) {
			if lineNo <= lastEmitted {
				return
			}
			if mode == "files" {
				fmt.Fprintf(&b, "%s:%d\n", p, lineNo)
			} else {
				sep := "-"
				if matched {
					sep = ":"
				}
				fmt.Fprintf(&b, "%s%s%d%s%s\n", p, sep, lineNo, sep, text)
			}
			lastEmitted = lineNo
		}

		for i, text := range lines {
			if !re.MatchString(text) {
				continue
			}
			if seen < offset {
				seen++
				continue
			}
			if shown >= limit {
				truncated = true
				return stopWalk
			}
			seen++
			shown++

			if contextLines > 0 {
				from := i - contextLines
				if from < 0 {
					from = 0
				}
				for j := from; j < i; j++ {
					emit(j+1, lines[j], false)
				}
			}
			emit(i+1, text, true)
			if contextLines > 0 {
				for j := i + 1; j <= i+contextLines && j < len(lines); j++ {
					emit(j+1, lines[j], false)
				}
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, stopWalk) {
		return "", fmt.Errorf("grep: %s: %w", root, err)
	}
	if truncated {
		fmt.Fprintf(&b, "%s [%d matches shown, more follow: use offset=%d to see them]\n",
			ellipsis, shown, offset+shown)
	}
	if skipped > 0 {
		fmt.Fprintf(&b, "%s [%d files were skipped because they could not be searched]\n",
			ellipsis, skipped)
	}
	return b.String(), nil
}

// readSearchableFile reads a file for grep. Binary, unreadable and
// pathological files are reported as not searchable rather than failing the
// whole search.
func readSearchableFile(path string) ([]string, bool) {
	info, err := os.Stat(path)
	if err != nil || info.Size() > maxReadBytes {
		return nil, false
	}
	binary, err := isBinary(path)
	if err != nil || binary {
		return nil, false
	}
	lines, err := readLines(path)
	if err != nil {
		return nil, false
	}
	return lines, true
}

// fileMatchesFilter reports whether a file passes the name filter.
//
// A file whose relative path cannot be computed is skipped: one unreadable
// path must not fail the whole search.
func fileMatchesFilter(root, path, name, filter string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return matchesFilter(filter, name, rel)
}

// compileGrepPattern builds the expression of a search.
//
// The extra patterns are alternatives of the first one, so a search for
// several words is one expression and not a walk per word.
func compileGrepPattern(pattern string, more []string, ignoreCase bool) (*regexp.Regexp, error) {
	parts := make([]string, 0, len(more)+1)
	parts = append(parts, "(?:"+pattern+")")
	for _, extra := range more {
		if extra == "" {
			continue
		}
		parts = append(parts, "(?:"+extra+")")
	}

	expression := strings.Join(parts, "|")
	if ignoreCase {
		expression = "(?i)" + expression
	}

	re, err := regexp.Compile(expression)
	if err != nil {
		return nil, fmt.Errorf("grep: invalid pattern %q: %w", pattern, err)
	}
	return re, nil
}

// readLines reads a file into its lines, with the carriage returns removed.
func readLines(path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var lines []string
	for scanner.Scan() {
		lines = append(lines, strings.TrimSuffix(scanner.Text(), "\r"))
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}

// lsEntry is one line of an ls listing.
type lsEntry struct {
	mode string
	size int64
	mod  time.Time
	name string
}

// format renders the entry as "<mode> <size> <modtime> <name>".
func (e lsEntry) format(name string) string {
	return fmt.Sprintf("%s %d %s %s", e.mode, e.size, e.mod.Format(time.DateTime), name)
}

// globMatch is a file found by the glob tool.
type globMatch struct {
	path string
	mod  time.Time
}

// listEntries reads one directory, directories first and then files, each
// group sorted by name. A sensitive entry is left out: it is neither listed
// nor descended into by a recursive walk.
func listEntries(dir string, sensitive func(string) bool) ([]lsEntry, error) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("ls: %s: no such file or directory", dir)
		}
		return nil, fmt.Errorf("ls: %s: %w", dir, err)
	}
	var dirs, files []lsEntry
	for _, de := range dirEntries {
		full := filepath.Join(dir, de.Name())
		if isSensitivePath(sensitive, full) {
			continue
		}
		info, infoErr := de.Info()
		if infoErr != nil {
			return nil, fmt.Errorf("ls: %s: %w", full, infoErr)
		}
		if info.IsDir() {
			dirs = append(dirs, lsEntry{mode: "d", size: 0, mod: info.ModTime(), name: de.Name()})
			continue
		}
		files = append(files, lsEntry{mode: "-", size: info.Size(), mod: info.ModTime(), name: de.Name()})
	}
	return append(dirs, files...), nil
}

// writeTree lists a directory and, recursively, everything under it.
func writeTree(b *strings.Builder, ctx context.Context, dir, prefix string, budget *int, sensitive func(string) bool) error {
	if budget == nil || *budget <= 0 {
		return nil
	}
	entries, err := listEntries(dir, sensitive)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("ls: %s: %w", dir, err)
		}
		if *budget <= 0 {
			return nil
		}
		name := prefix + e.name
		if e.mode == "d" {
			if e.name == gitDirName {
				continue
			}
			*budget--
			b.WriteString(e.format(name))
			b.WriteByte('\n')
			if err := writeTree(b, ctx, filepath.Join(dir, e.name), name+string(filepath.Separator), budget, sensitive); err != nil {
				return err
			}
			continue
		}
		*budget--
		b.WriteString(e.format(name))
		b.WriteByte('\n')
	}
	return nil
}

// staticGlobTarget returns the one path a pattern names when it contains no
// wildcard segment. A pattern with a wildcard names many paths and has no
// static target.
func staticGlobTarget(root string, segments []string) (string, bool) {
	if len(segments) == 0 {
		return "", false
	}
	for _, segment := range segments {
		if strings.ContainsAny(segment, "*?[") {
			return "", false
		}
	}
	return filepath.Join(append([]string{root}, segments...)...), true
}

// globRoot splits a pattern into the directory to walk and the pattern
// segments to match relative to it.
func globRoot(base, pattern string) (string, []string) {
	if !filepath.IsAbs(pattern) {
		return base, splitPatternSegments(pattern)
	}
	volume := filepath.VolumeName(pattern)
	rest := strings.TrimLeft(strings.TrimPrefix(pattern, volume), `/\`)
	segments := splitPatternSegments(rest)
	root := volume + string(filepath.Separator)
	for i, segment := range segments {
		if strings.ContainsAny(segment, "*?[") {
			return filepath.Join(root, filepath.FromSlash(strings.Join(segments[:i], "/"))), segments[i:]
		}
	}
	if len(segments) == 0 {
		return root, nil
	}
	return filepath.Join(root, filepath.FromSlash(strings.Join(segments[:len(segments)-1], "/"))), segments[len(segments)-1:]
}

// matchSegments reports whether the path segments match the pattern segments.
// A "**" segment matches zero or more path segments.
func matchSegments(pattern, path []string) bool {
	if len(pattern) == 0 {
		return len(path) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(path); i++ {
			if matchSegments(pattern[1:], path[i:]) {
				return true
			}
		}
		return false
	}
	if len(path) == 0 {
		return false
	}
	ok, err := filepath.Match(pattern[0], path[0])
	if err != nil {
		return false
	}
	return ok && matchSegments(pattern[1:], path[1:])
}

// matchesFilter reports whether a file passes the grep glob filter. The
// filter is matched against the file name and against the path relative to the
// search root.
func matchesFilter(filter, name, rel string) bool {
	if ok, err := filepath.Match(filter, name); err == nil && ok {
		return true
	}
	return matchSegments(splitPatternSegments(filter), splitPathSegments(rel))
}

// splitPatternSegments splits a glob pattern into segments. Patterns always
// use forward slashes so one pattern works on every platform.
func splitPatternSegments(pattern string) []string {
	if pattern == "" {
		return nil
	}
	if runtime.GOOS == "windows" {
		pattern = strings.ReplaceAll(pattern, `\`, "/")
	}
	return strings.Split(pattern, "/")
}

// splitPathSegments splits a relative path into its segments.
func splitPathSegments(path string) []string {
	if path == "" || path == "." {
		return nil
	}
	return strings.Split(path, string(filepath.Separator))
}

// isBinary reports whether the file looks binary: a NUL byte in the first
// 8000 bytes is the same heuristic git uses.
func isBinary(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 8000)
	n, err := f.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return bytes.IndexByte(buf[:n], 0) >= 0, nil
}

// readRawFile reads at most max bytes of a regular file without changing its
// line endings. It reports whether the file was cut.
func readRawFile(path string, maxBytes int) ([]byte, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s is not a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxBytes {
		return data[:maxBytes], true, nil
	}
	return data, false, nil
}

// readNormalizedLimit reads at most max bytes of a regular file and
// normalizes its line endings to LF. It reports whether the file was cut,
// and returns the sha256 of the raw disk bytes when the whole file was read
// (empty when it was truncated and the full content must be stream-hashed).
//
// A special file is refused: a named pipe or a device can block forever or
// produce an endless stream, and a coding agent has no reason to read one.
func readNormalizedLimit(tool, path string, maxBytes int) (content string, size int, validUTF8, truncated bool, rawHash string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", 0, false, false, "", fmt.Errorf("%s: %s: no such file or directory", tool, path)
		}
		return "", 0, false, false, "", fmt.Errorf("%s: %s: %w", tool, path, err)
	}
	if !info.Mode().IsRegular() {
		return "", 0, false, false, "", fmt.Errorf("%s: %s: is not a regular file", tool, path)
	}

	file, err := os.Open(path)
	if err != nil {
		return "", 0, false, false, "", fmt.Errorf("%s: %s: %w", tool, path, err)
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil {
		return "", 0, false, false, "", fmt.Errorf("%s: %s: %w", tool, path, err)
	}
	if len(data) > maxBytes {
		data = data[:maxBytes]
		truncated = true
	} else {
		rawHash = sha256Hex(data)
	}
	content = normalizeNewlines(string(data))
	return content, len(content), utf8.ValidString(content), truncated, rawHash, nil
}

// normalizeNewlines converts CRLF line endings to LF.
func normalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// splitLines splits content into lines, dropping the empty element a
// trailing newline produces.
func splitLines(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// pluralSuffix returns "s" for a count other than one.
func pluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// detectEOL returns the line-ending convention of a text and reports
// whether the file mixes the two conventions. A patch refuses a mixed file
// rather than silently rewriting it.
func detectEOL(content string) (eol string, mixed bool) {
	crlf := strings.Count(content, "\r\n")
	lf := strings.Count(content, "\n") - crlf
	switch {
	case crlf == 0:
		return "\n", false
	case lf == 0:
		return "\r\n", false
	default:
		return "\n", true
	}
}

// replaceInFile replaces an exact string while preserving the file's line
// endings. The old string may be written with LF even when the file uses
// CRLF; the replacement is converted to the file's convention.
func replaceInFile(content, oldString, newString string, replaceAll bool) (string, int, error) {
	if oldString == "" {
		return "", 0, fmt.Errorf("old_string must not be empty")
	}

	candidates := []string{oldString}
	eol, mixed := detectEOL(content)
	if !mixed {
		if eol == "\r\n" && !strings.Contains(oldString, "\r\n") {
			candidates = append(candidates, strings.ReplaceAll(oldString, "\n", "\r\n"))
		}
		if eol == "\n" && strings.Contains(oldString, "\r\n") {
			candidates = append(candidates, strings.ReplaceAll(oldString, "\r\n", "\n"))
		}
	}

	match := ""
	count := 0
	for _, candidate := range candidates {
		if n := strings.Count(content, candidate); n > count {
			count = n
			match = candidate
		}
	}
	if count == 0 {
		return "", 0, fmt.Errorf("old_string not found in the file")
	}
	if count > 1 && !replaceAll {
		return "", 0, fmt.Errorf("old_string occurs %d times, use a longer unique match or set replace_all", count)
	}

	replacement := newString
	if !mixed {
		if strings.Contains(match, "\r\n") {
			replacement = strings.ReplaceAll(strings.ReplaceAll(replacement, "\r\n", "\n"), "\n", "\r\n")
		} else {
			replacement = strings.ReplaceAll(replacement, "\r\n", "\n")
		}
	}

	replacements := 1
	if replaceAll {
		replacements = count
		return strings.ReplaceAll(content, match, replacement), replacements, nil
	}
	return strings.Replace(content, match, replacement, 1), replacements, nil
}

// atomicWriteFile writes a file through a temporary file in the same
// directory, then renames it into place. The existing mode is preserved.
func atomicWriteFile(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".benett-write-*")
	if err != nil {
		return fmt.Errorf("create a temporary file: %w", err)
	}
	temp := file.Name()
	defer func() { _ = os.Remove(temp) }()

	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return fmt.Errorf("set the mode of the temporary file: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("write the temporary file: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("flush the temporary file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close the temporary file: %w", err)
	}
	if err := os.Rename(temp, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

// checkContext reports a canceled context before a tool does any work.
func checkContext(ctx context.Context, tool string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	return nil
}

// requireString returns a required string argument. An empty value is only
// rejected when the argument must carry a value.
func requireString(tool string, args map[string]any, key string, allowEmpty ...bool) (string, error) {
	value, ok := args[key]
	if !ok {
		return "", fmt.Errorf("%s: missing required argument %q", tool, key)
	}
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%s: %s: expected a string, got %T", tool, key, value)
	}
	if s == "" && !allowsEmpty(allowEmpty) {
		return "", fmt.Errorf("%s: %s: must not be empty", tool, key)
	}
	return s, nil
}

// optionalString returns an optional string argument, or the default.
func optionalString(tool string, args map[string]any, key, def string) (string, error) {
	value, ok := args[key]
	if !ok || value == nil {
		return def, nil
	}
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%s: %s: expected a string, got %T", tool, key, value)
	}
	if s == "" {
		return def, nil
	}
	return s, nil
}

// optionalStringSlice returns an optional list of strings. A missing
// argument yields an empty list.
func optionalStringSlice(tool string, args map[string]any, key string) ([]string, error) {
	value, ok := args[key]
	if !ok || value == nil {
		return nil, nil
	}

	switch list := value.(type) {
	case []string:
		return list, nil
	case []any:
		out := make([]string, 0, len(list))
		for i, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s: %s[%d]: expected a string, got %T", tool, key, i, item)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%s: %s: expected a list of strings, got %T", tool, key, value)
	}
}

// optionalInt returns an optional integer argument.
func optionalInt(tool string, args map[string]any, key string) (int, bool, error) {
	value, ok := args[key]
	if !ok || value == nil {
		return 0, false, nil
	}
	switch n := value.(type) {
	case int:
		return n, true, nil
	case int64:
		return int(n), true, nil
	case float64:
		if n != math.Trunc(n) {
			return 0, false, fmt.Errorf("%s: %s: expected an integer, got %v", tool, key, n)
		}
		return int(n), true, nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false, fmt.Errorf("%s: %s: expected an integer, got %q", tool, key, n.String())
		}
		return int(i), true, nil
	default:
		return 0, false, fmt.Errorf("%s: %s: expected an integer, got %T", tool, key, value)
	}
}

// optionalBool returns an optional boolean argument.
func optionalBool(tool string, args map[string]any, key string) (bool, bool, error) {
	value, ok := args[key]
	if !ok || value == nil {
		return false, false, nil
	}
	switch b := value.(type) {
	case bool:
		return b, true, nil
	case string:
		parsed, err := strconv.ParseBool(b)
		if err != nil {
			return false, false, fmt.Errorf("%s: %s: expected a boolean, got %q", tool, key, b)
		}
		return parsed, true, nil
	default:
		return false, false, fmt.Errorf("%s: %s: expected a boolean, got %T", tool, key, value)
	}
}

// allowsEmpty reports whether the caller tolerates an empty string.
func allowsEmpty(allowEmpty []bool) bool {
	return len(allowEmpty) > 0 && allowEmpty[0]
}
