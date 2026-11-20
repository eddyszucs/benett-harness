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

	// gitDirName is never traversed and never matched.
	gitDirName = ".git"

	// ellipsis prefixes the markers that announce a truncated result.
	ellipsis = "…"
)

// ReadFile returns the contents of a text file, numbered line by line.
type ReadFile struct{}

// NewReadFile returns a read_file tool.
func NewReadFile() *ReadFile { return &ReadFile{} }

// Name returns the tool name the model calls.
func (t *ReadFile) Name() string { return "read_file" }

// Description tells the model what the tool does.
func (t *ReadFile) Description() string {
	return "Read a text file and return its lines, each prefixed with the 1-based line number and a tab. " +
		"Use offset and limit to page through a large file. CRLF line endings are normalized to LF. " +
		"A file longer than 2000 lines is truncated with a marker unless a limit is given."
}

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
	offset, hasOffset, err := optionalInt("read_file", args, "offset")
	if err != nil {
		return "", err
	}
	limit, hasLimit, err := optionalInt("read_file", args, "limit")
	if err != nil {
		return "", err
	}
	if hasOffset && offset < 1 {
		return "", fmt.Errorf("read_file: %s: offset must be 1 or greater, got %d", path, offset)
	}
	if hasLimit && limit < 0 {
		return "", fmt.Errorf("read_file: %s: limit must not be negative, got %d", path, limit)
	}

	content, size, valid, err := readNormalized("read_file", path)
	if err != nil {
		return "", err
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
	if !valid {
		fmt.Fprintf(&b, "%s [not valid UTF-8, %d bytes]\n", ellipsis, size)
	}
	return b.String(), nil
}

// WriteFile creates or overwrites a file with the given content.
type WriteFile struct{}

// NewWriteFile returns a write_file tool.
func NewWriteFile() *WriteFile { return &WriteFile{} }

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
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("write_file: %s: create parent directory: %w", path, err)
	}
	data := []byte(normalizeNewlines(content))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("write_file: %s: %w", path, err)
	}
	return fmt.Sprintf("wrote %s (%d bytes)", path, len(data)), nil
}

// EditFile replaces an exact string in a file.
type EditFile struct{}

// NewEditFile returns an edit_file tool.
func NewEditFile() *EditFile { return &EditFile{} }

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

// Run applies the replacement to the file.
func (t *EditFile) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "edit_file"); err != nil {
		return "", err
	}
	path, err := requireString("edit_file", args, "path")
	if err != nil {
		return "", err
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

	content, _, _, err := readNormalized("edit_file", path)
	if err != nil {
		return "", err
	}
	occurrences := strings.Count(content, oldString)
	if occurrences == 0 {
		return "", fmt.Errorf("edit_file: %s: old_string not found in the file", path)
	}
	if occurrences > 1 && !replaceAll {
		return "", fmt.Errorf("edit_file: %s: old_string occurs %d times, use a longer unique match or set replace_all", path, occurrences)
	}

	var updated string
	replacements := 1
	if replaceAll {
		updated = strings.ReplaceAll(content, oldString, newString)
		replacements = occurrences
	} else {
		updated = strings.Replace(content, oldString, newString, 1)
	}
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		return "", fmt.Errorf("edit_file: %s: %w", path, err)
	}
	return fmt.Sprintf("edited %s (%d replacement%s)", path, replacements, pluralSuffix(replacements)), nil
}

// Ls lists the entries of a directory.
type Ls struct{}

// NewLs returns an ls tool.
func NewLs() *Ls { return &Ls{} }

// Name returns the tool name the model calls.
func (t *Ls) Name() string { return "ls" }

// Description tells the model what the tool does.
func (t *Ls) Description() string {
	return "List the entries of a directory as \"<mode> <size> <modtime> <name>\", one per line, " +
		"directories first and then files, each group sorted by name. " +
		"With recursive the whole tree is walked and the .git directory is skipped."
}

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
	recursive, _, err := optionalBool("ls", args, "recursive")
	if err != nil {
		return "", err
	}

	var b strings.Builder
	if recursive {
		if err := writeTree(&b, ctx, dir, ""); err != nil {
			return "", err
		}
		return b.String(), nil
	}
	entries, err := listEntries(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		b.WriteString(e.format(e.name))
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// Glob finds files by name pattern.
type Glob struct{}

// NewGlob returns a glob tool.
func NewGlob() *Glob { return &Glob{} }

// Name returns the tool name the model calls.
func (t *Glob) Name() string { return "glob" }

// Description tells the model what the tool does.
func (t *Glob) Description() string {
	return "Find files by pattern, e.g. \"**/*.go\" or \"app/code/**/OrderExporter.php\". " +
		"Patterns use forward slashes; \"**\" matches zero or more path segments. " +
		"The matching file paths are returned one per line, newest first. The .git directory is never matched."
}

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

	root, segments := globRoot(base, pattern)
	if len(segments) == 0 {
		return "", fmt.Errorf("glob: %q is not a usable pattern", pattern)
	}

	var matches []globMatch
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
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
	return b.String(), nil
}

// Grep searches file contents with a regular expression.
type Grep struct{}

// NewGrep returns a grep tool.
func NewGrep() *Grep { return &Grep{} }

// Name returns the tool name the model calls.
func (t *Grep) Name() string { return "grep" }

// Description tells the model what the tool does.
func (t *Grep) Description() string {
	return "Search file contents with a Go regular expression. In \"files\" mode every matching line is reported as " +
		"\"path:line\", in \"content\" mode as \"path:line:text\". " +
		"Binary files and the .git directory are skipped, and at most 100 matches are returned."
}

// Schema returns the JSON Schema of the arguments.
func (t *Grep) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "Go regular expression to search for.",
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
	root, err := optionalString("grep", args, "path", ".")
	if err != nil {
		return "", err
	}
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

	expression := pattern
	if ignoreCase {
		expression = "(?i)" + pattern
	}
	re, err := regexp.Compile(expression)
	if err != nil {
		return "", fmt.Errorf("grep: invalid pattern %q: %w", pattern, err)
	}

	var (
		b         strings.Builder
		matches   int
		truncated bool
	)
	// stopWalk ends the walk once the match cap is reached, without
	// reporting it as an error.
	stopWalk := errors.New("stop walk")
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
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
		if filter != "" {
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				return nil
			}
			if !matchesFilter(filter, d.Name(), rel) {
				return nil
			}
		}
		binary, binErr := isBinary(p)
		if binErr != nil {
			return binErr
		}
		if binary {
			return nil
		}

		file, openErr := os.Open(p)
		if openErr != nil {
			return openErr
		}
		defer func() { _ = file.Close() }()

		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		line := 0
		for scanner.Scan() {
			line++
			text := strings.TrimSuffix(scanner.Text(), "\r")
			if !re.MatchString(text) {
				continue
			}
			if matches == maxGrepMatches {
				truncated = true
				return stopWalk
			}
			matches++
			b.WriteString(p)
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(line))
			if mode == "content" {
				b.WriteByte(':')
				b.WriteString(text)
			}
			b.WriteByte('\n')
		}
		if scanErr := scanner.Err(); scanErr != nil {
			return fmt.Errorf("grep: %s: %w", p, scanErr)
		}
		return nil
	})
	if err != nil && !errors.Is(err, stopWalk) {
		return "", fmt.Errorf("grep: %s: %w", root, err)
	}
	if truncated {
		fmt.Fprintf(&b, "%s [truncated at %d matches]\n", ellipsis, maxGrepMatches)
	}
	return b.String(), nil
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
// group sorted by name.
func listEntries(dir string) ([]lsEntry, error) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("ls: %s: no such file or directory", dir)
		}
		return nil, fmt.Errorf("ls: %s: %w", dir, err)
	}
	var dirs, files []lsEntry
	for _, de := range dirEntries {
		info, infoErr := de.Info()
		if infoErr != nil {
			return nil, fmt.Errorf("ls: %s: %w", filepath.Join(dir, de.Name()), infoErr)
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
func writeTree(b *strings.Builder, ctx context.Context, dir, prefix string) error {
	entries, err := listEntries(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("ls: %s: %w", dir, err)
		}
		name := prefix + e.name
		if e.mode == "d" {
			if e.name == gitDirName {
				continue
			}
			b.WriteString(e.format(name))
			b.WriteByte('\n')
			if err := writeTree(b, ctx, filepath.Join(dir, e.name), name+string(filepath.Separator)); err != nil {
				return err
			}
			continue
		}
		b.WriteString(e.format(name))
		b.WriteByte('\n')
	}
	return nil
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

// readNormalized reads a file and normalizes its line endings to LF. It
// reports the byte length of the returned content and whether that content is
// valid UTF-8.
func readNormalized(tool, path string) (content string, size int, validUTF8 bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", 0, false, fmt.Errorf("%s: %s: no such file or directory", tool, path)
		}
		return "", 0, false, fmt.Errorf("%s: %s: %w", tool, path, err)
	}
	content = normalizeNewlines(string(data))
	return content, len(content), utf8.ValidString(content), nil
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
